// The bridge between the app and llama.cpp. One loaded model is one Engine; the app asks for one reply at a time.
// Text crosses as UTF-8 bytes, never as JNI strings, whose "modified UTF-8" would break emoji and other characters
// outside the basic plane.
#include <jni.h>
#include <android/log.h>
#include <atomic>
#include <string>
#include <vector>
#include <unistd.h>

#include "chat.h"
#include "common.h"
#include "llama.h"
#include "sampling.h"

#define TAG "TalariaLlama"
#define LOGI(...) __android_log_print(ANDROID_LOG_INFO, TAG, __VA_ARGS__)
#define LOGE(...) __android_log_print(ANDROID_LOG_ERROR, TAG, __VA_ARGS__)

namespace {

constexpr int BATCH = 512;

struct Engine {
    llama_model *model = nullptr;
    llama_context *ctx = nullptr;
    common_chat_templates_ptr tmpls;
    std::vector<llama_token> cache;  // what is in the model's memory now, so a conversation that grows is not read again
    int n_ctx = 0;
    std::atomic<bool> stop{false};
};

void log_cb(ggml_log_level level, const char *text, void *) {
    // warnings and errors only: the levels above them are progress dots and continuations
    if (level == GGML_LOG_LEVEL_WARN || level == GGML_LOG_LEVEL_ERROR) __android_log_print(level == GGML_LOG_LEVEL_ERROR ? ANDROID_LOG_ERROR : ANDROID_LOG_WARN, TAG, "%s", text);
}

std::string bytes(JNIEnv *env, jbyteArray a) {
    if (!a) return {};
    jsize n = env->GetArrayLength(a);
    std::string s(n, '\0');
    env->GetByteArrayRegion(a, 0, n, reinterpret_cast<jbyte *>(s.data()));
    return s;
}

jbyteArray to_java(JNIEnv *env, const std::string &s) {
    jbyteArray a = env->NewByteArray((jsize) s.size());
    env->SetByteArrayRegion(a, 0, (jsize) s.size(), reinterpret_cast<const jbyte *>(s.data()));
    return a;
}

// How many bytes at the end of s belong to a character that has not been finished yet.
size_t unfinished_utf8(const std::string &s) {
    size_t n = s.size();
    for (size_t back = 1; back <= 4 && back <= n; back++) {
        unsigned char c = s[n - back];
        if ((c & 0xC0) == 0x80) continue;  // a continuation byte: keep looking for the lead
        size_t need = (c & 0x80) == 0 ? 1 : (c & 0xE0) == 0xC0 ? 2 : (c & 0xF0) == 0xE0 ? 3 : (c & 0xF8) == 0xF0 ? 4 : 1;
        return need > back ? back : 0;
    }
    return 0;
}

Engine *E(jlong h) { return reinterpret_cast<Engine *>(h); }

}  // namespace

extern "C" JNIEXPORT void JNICALL
Java_app_talaria_local_LlamaNative_init(JNIEnv *env, jclass, jstring libDir) {
    llama_log_set(log_cb, nullptr);
    const char *dir = env->GetStringUTFChars(libDir, nullptr);
    ggml_backend_load_all_from_path(dir);  // the CPU code built for each kind of Arm core; the best one for this phone is used
    env->ReleaseStringUTFChars(libDir, dir);
    llama_backend_init();
}

extern "C" JNIEXPORT jlong JNICALL
Java_app_talaria_local_LlamaNative_load(JNIEnv *env, jclass, jstring jpath, jint n_ctx, jint n_threads) {
    const char *path = env->GetStringUTFChars(jpath, nullptr);
    llama_model_params mp = llama_model_default_params();
    llama_model *model = llama_model_load_from_file(path, mp);
    env->ReleaseStringUTFChars(jpath, path);
    if (!model) return 0;

    int train = llama_model_n_ctx_train(model);
    llama_context_params cp = llama_context_default_params();
    cp.n_ctx = train > 0 && n_ctx > train ? train : n_ctx;
    cp.n_batch = BATCH;
    cp.n_ubatch = BATCH;
    cp.n_threads = n_threads;
    cp.n_threads_batch = n_threads;
    llama_context *ctx = llama_init_from_model(model, cp);
    if (!ctx) {
        llama_model_free(model);
        return 0;
    }
    auto *e = new Engine();
    e->model = model;
    e->ctx = ctx;
    e->n_ctx = (int) llama_n_ctx(ctx);
    e->tmpls = common_chat_templates_init(model, "");
    LOGI("loaded: context %d, %d threads", e->n_ctx, n_threads);
    return reinterpret_cast<jlong>(e);
}

extern "C" JNIEXPORT void JNICALL
Java_app_talaria_local_LlamaNative_free(JNIEnv *, jclass, jlong h) {
    Engine *e = E(h);
    if (!e) return;
    e->tmpls.reset();
    llama_free(e->ctx);
    llama_model_free(e->model);
    delete e;
}

extern "C" JNIEXPORT jint JNICALL
Java_app_talaria_local_LlamaNative_contextSize(JNIEnv *, jclass, jlong h) { return E(h)->n_ctx; }

extern "C" JNIEXPORT jstring JNICALL
Java_app_talaria_local_LlamaNative_describe(JNIEnv *env, jclass, jlong h) {
    char buf[128];
    llama_model_desc(E(h)->model, buf, sizeof buf);
    return env->NewStringUTF(buf);
}

// format lays a conversation out the way the model was trained to read it, using the chat template in its file.
extern "C" JNIEXPORT jbyteArray JNICALL
Java_app_talaria_local_LlamaNative_format(JNIEnv *env, jclass, jlong h, jobjectArray roles, jobjectArray contents) {
    Engine *e = E(h);
    common_chat_templates_inputs in;
    jsize n = env->GetArrayLength(roles);
    for (jsize i = 0; i < n; i++) {
        auto r = (jbyteArray) env->GetObjectArrayElement(roles, i);
        auto c = (jbyteArray) env->GetObjectArrayElement(contents, i);
        common_chat_msg m;
        m.role = bytes(env, r);
        m.content = bytes(env, c);
        in.messages.push_back(m);
        env->DeleteLocalRef(r);
        env->DeleteLocalRef(c);
    }
    in.add_generation_prompt = true;
    in.enable_thinking = false;  // a small model's thinking costs the person minutes; ask for the answer
    for (bool jinja : {true, false}) {
        in.use_jinja = jinja;
        try {
            return to_java(env, common_chat_templates_apply(e->tmpls.get(), in).prompt.str());
        } catch (const std::exception &ex) {
            LOGE("template (%s): %s", jinja ? "jinja" : "built-in", ex.what());
        }
    }
    return nullptr;
}

extern "C" JNIEXPORT jint JNICALL
Java_app_talaria_local_LlamaNative_count(JNIEnv *env, jclass, jlong h, jbyteArray text) {
    return (jint) common_tokenize(E(h)->ctx, bytes(env, text), true, true).size();
}

extern "C" JNIEXPORT void JNICALL
Java_app_talaria_local_LlamaNative_stop(JNIEnv *, jclass, jlong h) { E(h)->stop = true; }

// generate writes the model's reply to prompt, handing each finished piece of text to sink.onPiece(byte[]), which
// returns false to stop. It returns {tokens read, tokens written, 1 if it stopped at the limit, error}: error 0 is
// none, 1 a failure in the model, 2 a prompt too long for the context.
extern "C" JNIEXPORT jintArray JNICALL
Java_app_talaria_local_LlamaNative_generate(JNIEnv *env, jclass, jlong h, jbyteArray jprompt, jint max_tokens, jfloat temp, jobject sink) {
    Engine *e = E(h);
    e->stop = false;
    jint out[4] = {0, 0, 0, 0};
    auto done = [&]() {
        jintArray a = env->NewIntArray(4);
        env->SetIntArrayRegion(a, 0, 4, out);
        return a;
    };
    jmethodID on_piece = env->GetMethodID(env->GetObjectClass(sink), "onPiece", "([B)Z");

    std::vector<llama_token> toks = common_tokenize(e->ctx, bytes(env, jprompt), true, true);
    out[0] = (jint) toks.size();
    if ((int) toks.size() + 4 >= e->n_ctx) {
        out[3] = 2;
        return done();
    }

    // Keep what the model has already read of this conversation; read only what is new.
    size_t keep = 0;
    while (keep < e->cache.size() && keep < toks.size() && e->cache[keep] == toks[keep]) keep++;
    if (keep == toks.size()) keep--;  // at least one token must be read again, to have something to answer from
    llama_memory_t mem = llama_get_memory(e->ctx);
    if (!llama_memory_seq_rm(mem, 0, (llama_pos) keep, -1)) {
        llama_memory_clear(mem, false);
        keep = 0;
    }
    e->cache.assign(toks.begin(), toks.begin() + (long) keep);

    common_batch batch(e->ctx);
    for (size_t i = keep; i < toks.size(); i += BATCH) {
        size_t end = std::min(toks.size(), i + BATCH);
        batch.clear();
        for (size_t j = i; j < end; j++) batch.add(toks[j], (llama_pos) j, 0, j == toks.size() - 1);
        if (llama_process(e->ctx, LLAMA_PROCESS_TYPE_DECODE, batch.get()) != 0) {
            llama_memory_clear(mem, false);
            e->cache.clear();
            out[3] = 1;
            return done();
        }
        e->cache.insert(e->cache.end(), toks.begin() + (long) i, toks.begin() + (long) end);
        if (e->stop) return done();
    }

    common_params_sampling sp;
    sp.temp = temp;
    common_sampler *smpl = common_sampler_init(e->model, sp);
    const llama_vocab *vocab = llama_model_get_vocab(e->model);
    std::string pending;
    int written = 0;
    for (; written < max_tokens; written++) {
        if (e->stop) break;
        if ((int) e->cache.size() + 1 >= e->n_ctx) {
            out[2] = 1;
            break;
        }
        llama_token id = common_sampler_sample(smpl, e->ctx, -1);
        common_sampler_accept(smpl, id, true);
        if (llama_vocab_is_eog(vocab, id)) break;

        pending += common_token_to_piece(e->ctx, id, false);
        size_t hold = unfinished_utf8(pending);
        if (pending.size() > hold) {
            std::string ready = pending.substr(0, pending.size() - hold);
            pending.erase(0, pending.size() - hold);
            jbyteArray piece = to_java(env, ready);
            jboolean more = env->CallBooleanMethod(sink, on_piece, piece);
            env->DeleteLocalRef(piece);
            if (env->ExceptionCheck() || !more) {
                env->ExceptionClear();
                e->stop = true;
            }
        }

        batch.clear();
        batch.add(id, (llama_pos) e->cache.size(), 0, true);
        if (llama_process(e->ctx, LLAMA_PROCESS_TYPE_DECODE, batch.get()) != 0) {
            out[3] = 1;
            break;
        }
        e->cache.push_back(id);
    }
    if (written >= max_tokens) out[2] = 1;
    out[1] = written;
    common_sampler_free(smpl);
    return done();
}
