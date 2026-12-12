// The bridge between the app and llama.cpp. One loaded model is one Engine; the app asks for one reply at a time:
// prepare() lays a conversation (and the tools the model may call) out in the model's own chat format, and generate()
// writes the reply, which result() returns parsed: its text and any tool calls. Text crosses as UTF-8 bytes, never as
// JNI strings, whose "modified UTF-8" would break emoji and other characters outside the basic plane.
#include <jni.h>
#include <android/log.h>
#include <atomic>
#include <memory>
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

    // the conversation prepare() laid out, waiting for generate()
    std::unique_ptr<common_chat_session> session;
    std::vector<llama_token> prompt;
    std::string result;  // the last reply, parsed, as JSON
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

// The prompt as tokens. What the conversation's people and tools wrote (a web page, a command's output) is read as
// plain text: a control token written inside it stays text, so it cannot end a turn or fake a tool call.
std::vector<llama_token> tokenize_prompt(Engine *e, const common_chat_prompt &p) {
    const llama_vocab *vocab = llama_model_get_vocab(e->model);
    std::vector<llama_token> out;
    for (const auto &part : p.parts) {
        auto t = common_tokenize(vocab, part.text, false, !part.is_input);
        out.insert(out.end(), t.begin(), t.end());
    }
    llama_token bos = llama_vocab_bos(vocab);
    if (llama_vocab_get_add_bos(vocab) && bos != LLAMA_TOKEN_NULL && (out.empty() || out[0] != bos)) out.insert(out.begin(), bos);
    return out;
}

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
    e->session.reset();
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

// prepare lays out a conversation (OpenAI-style messages as JSON: role, content, tool_calls, tool_call_id) with the
// tools the model may call (OpenAI-style tool list as JSON, or empty), in the model's own chat format. It returns how
// many tokens that came to, or -1 when the model's template could not take it.
extern "C" JNIEXPORT jint JNICALL
Java_app_talaria_local_LlamaNative_prepare(JNIEnv *env, jclass, jlong h, jbyteArray jmessages, jbyteArray jtools) {
    Engine *e = E(h);
    e->session.reset();
    e->prompt.clear();
    std::string tools_text = bytes(env, jtools);
    try {
        common_chat_templates_inputs in;
        in.messages = common_chat_msgs_parse_oaicompat(common_json::parse(bytes(env, jmessages)));
        if (!tools_text.empty()) {
            in.tools = common_chat_tools_parse_oaicompat(common_json::parse(tools_text));
            in.tool_choice = COMMON_CHAT_TOOL_CHOICE_AUTO;
            in.parallel_tool_calls = false;  // one call at a time: a small model does better, and each is shown to the person
        }
        in.add_generation_prompt = true;
        in.enable_thinking = false;  // a small model's thinking costs the person minutes; ask for the answer
        in.use_jinja = true;
        e->session = std::make_unique<common_chat_session>(e->tmpls.get(), llama_model_get_vocab(e->model), in);
        e->prompt = tokenize_prompt(e, e->session->prompt());
        return (jint) e->prompt.size();
    } catch (const std::exception &ex) {
        LOGE("prepare: %s", ex.what());
        e->session.reset();
        return -1;
    }
}

extern "C" JNIEXPORT void JNICALL
Java_app_talaria_local_LlamaNative_stop(JNIEnv *, jclass, jlong h) { E(h)->stop = true; }

// result is the last reply, parsed: {"content": ..., "tool_calls": [{"function": {"name", "arguments"}}]}.
extern "C" JNIEXPORT jbyteArray JNICALL
Java_app_talaria_local_LlamaNative_result(JNIEnv *env, jclass, jlong h) { return to_java(env, E(h)->result); }

// generate writes the reply to what prepare() laid out, handing each new piece of its visible text to
// sink.onPiece(byte[]), which returns false to stop. It returns {tokens read, tokens written, 1 if it stopped at the
// limit, error}: error 0 is none, 1 a failure in the model, 2 a prompt too long for the context, 3 nothing prepared.
extern "C" JNIEXPORT jintArray JNICALL
Java_app_talaria_local_LlamaNative_generate(JNIEnv *env, jclass, jlong h, jint max_tokens, jfloat temp, jobject sink) {
    Engine *e = E(h);
    e->stop = false;
    e->result = "{}";
    jint out[4] = {0, 0, 0, 0};
    auto done = [&]() {
        jintArray a = env->NewIntArray(4);
        env->SetIntArrayRegion(a, 0, 4, out);
        return a;
    };
    if (!e->session) {
        out[3] = 3;
        return done();
    }
    jmethodID on_piece = env->GetMethodID(env->GetObjectClass(sink), "onPiece", "([B)Z");
    const std::vector<llama_token> &toks = e->prompt;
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
    e->session->apply_sampling(sp);  // with tools: the grammar that keeps a tool call well formed, once one starts
    common_sampler *smpl = common_sampler_init(e->model, sp);
    if (!smpl) {
        out[3] = 1;
        return done();
    }
    const llama_vocab *vocab = llama_model_get_vocab(e->model);
    const auto &stops = e->session->additional_stops();
    std::string raw, pending_text, sent;  // all written; what waits for a character to finish; visible text sent so far
    common_chat_input pending;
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

        std::string piece = common_token_to_piece(e->ctx, id, true);  // control tokens too: they mark a tool call
        raw += piece;
        pending.append(piece, id);
        pending_text += piece;
        bool stopped = false;
        for (const auto &s : stops) {
            if (!s.empty() && raw.size() >= s.size() && raw.compare(raw.size() - s.size(), s.size(), s) == 0) stopped = true;
        }
        if (!stopped && unfinished_utf8(pending_text) == 0) {
            try {
                const common_chat_msg &msg = e->session->feed(pending);
                if (msg.content.size() > sent.size() && msg.content.compare(0, sent.size(), sent) == 0) {
                    jbyteArray a = to_java(env, msg.content.substr(sent.size()));
                    jboolean more = env->CallBooleanMethod(sink, on_piece, a);
                    env->DeleteLocalRef(a);
                    if (env->ExceptionCheck() || !more) {
                        env->ExceptionClear();
                        e->stop = true;
                    }
                    sent = msg.content;
                }
            } catch (const std::exception &ex) {
                LOGE("parse: %s", ex.what());
            }
            pending = common_chat_input();
            pending_text.clear();
        }

        batch.clear();
        batch.add(id, (llama_pos) e->cache.size(), 0, true);
        if (llama_process(e->ctx, LLAMA_PROCESS_TYPE_DECODE, batch.get()) != 0) {
            out[3] = 1;
            break;
        }
        e->cache.push_back(id);
        if (stopped) break;
    }
    if (written >= max_tokens) out[2] = 1;
    out[1] = written;
    common_sampler_free(smpl);

    common_json r = common_json::object();
    try {
        const common_chat_msg &msg = e->session->finish(pending);
        r = msg.to_json_oaicompat();
    } catch (const std::exception &ex) {
        LOGE("parse at the end: %s", ex.what());
        r["role"] = "assistant";
        r["content"] = raw;  // the model's words as written, so nothing is lost
    }
    e->result = r.dump_safe();
    e->session.reset();
    return done();
}
