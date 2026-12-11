package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"testing"
)

// The note of the Android app's version must be about the app that is really in the binary, and that app must be the
// version the Android project says: otherwise phones are offered an update that is not one, or none at all. Running
// scripts/android-apk.sh keeps them together.
func TestTheAndroidAppsVersionNoteMatchesTheAppShipped(t *testing.T) {
	apk, err := staticFS.ReadFile("static/talaria.apk")
	if err != nil {
		t.Skip("no Android app in this build")
	}
	raw, err := staticFS.ReadFile("static/talaria.apk.json")
	if err != nil {
		t.Fatal("talaria.apk has no talaria.apk.json beside it: run scripts/android-apk.sh")
	}
	var v struct {
		Code   int    `json:"version_code"`
		Name   string `json:"version_name"`
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(apk)
	if v.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("talaria.apk.json is about another build than talaria.apk: run scripts/android-apk.sh")
	}
	gradle, err := os.ReadFile("../../android/app/build.gradle.kts")
	if err != nil {
		t.Skip("no Android project here")
	}
	m := regexp.MustCompile(`versionCode = (\d+)`).FindSubmatch(gradle)
	if m == nil {
		t.Fatal("no versionCode in build.gradle.kts")
	}
	if code, _ := strconv.Atoi(string(m[1])); code != v.Code {
		t.Fatalf("the app shipped is version %d but the Android project is at %d: run scripts/android-apk.sh", v.Code, code)
	}
}
