#!/bin/sh
# Fetches the llama.cpp source the on-phone model is built from, at the version the app was tested with.
set -e
VERSION=v1.1.1
DIR="$(cd "$(dirname "$0")/.." && pwd)/third_party/llama.cpp"
if [ -d "$DIR/.git" ]; then
  echo "llama.cpp is already in $DIR"; exit 0
fi
git clone --depth 1 --branch "$VERSION" https://github.com/ggml-org/llama.cpp.git "$DIR"
