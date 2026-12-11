#!/bin/sh
# Builds the Android app and puts it in the web app, with the note of its version that tells installed apps an update
# is there. Run from the repository's root after changing android/app/build.gradle.kts's versionCode.
set -eu
cd "$(dirname "$0")/.."
: "${JAVA_HOME:=/opt/homebrew/opt/openjdk@17}"
export JAVA_HOME
(cd android && ./gradlew --offline -q :app:assembleDebug)
cp android/app/build/outputs/apk/debug/app-debug.apk internal/web/static/talaria.apk
code=$(sed -n 's/^ *versionCode = \([0-9]*\).*/\1/p' android/app/build.gradle.kts)
name=$(sed -n 's/^ *versionName = "\(.*\)".*/\1/p' android/app/build.gradle.kts)
sum=$(shasum -a 256 internal/web/static/talaria.apk | cut -d' ' -f1)
printf '{"version_code":%s,"version_name":"%s","sha256":"%s"}\n' "$code" "$name" "$sum" > internal/web/static/talaria.apk.json
echo "Talaria $name ($code) is in internal/web/static"
