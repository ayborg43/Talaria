# The on-phone model: llama.cpp, built from android/third_party/llama.cpp (scripts/fetch-llama.sh puts it there),
# and a small bridge the app calls through JNI. Only arm64 phones are built for.
cmake_minimum_required(VERSION 3.22.1)
project("talaria_llama" LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED true)

set(LLAMA_SRC ${CMAKE_CURRENT_LIST_DIR}/../../../../third_party/llama.cpp)
if(NOT EXISTS ${LLAMA_SRC}/CMakeLists.txt)
    message(FATAL_ERROR "llama.cpp is missing: run android/scripts/fetch-llama.sh first")
endif()

set(GGML_SYSTEM_ARCH "ARM")
set(GGML_OPENMP OFF)        # ggml's own thread pool; no OpenMP runtime to ship
set(GGML_CPU_KLEIDIAI ON)   # Arm's faster kernels for the quantised models phones use
add_subdirectory(${LLAMA_SRC} build-llama)

add_library(talaria_llama SHARED talaria_llama.cpp)
target_include_directories(talaria_llama PRIVATE
        ${LLAMA_SRC}/common ${LLAMA_SRC}/include ${LLAMA_SRC}/ggml/include)
target_link_libraries(talaria_llama llama llama-common android log)
