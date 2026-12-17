package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Sign a small stand-in locally. Never open the real viewer or /Applications.
func testBundle(t *testing.T, version, rev string) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), "Ripsaw.app")
	content := filepath.Join(app, "Contents")
	if err := os.MkdirAll(filepath.Join(content, "MacOS"), 0755); err != nil {
		t.Fatal(err)
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.shreeve.ripsaw</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleExecutable</key><string>Ripsaw</string>
<key>CFBundleShortVersionString</key><string>%s</string>
<key>RipsawCommit</key><string>%s</string>
</dict></plist>`, version, rev)
	if err := os.WriteFile(filepath.Join(content, "Info.plist"), []byte(plist), 0644); err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(content, "MacOS", "Ripsaw"), bin, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", "--identifier", "com.shreeve.ripsaw", app).CombinedOutput(); err != nil {
		t.Fatalf("sign: %v %s", err, out)
	}
	return app
}

func TestDesktopBundle(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "Ripsaw.app")
	old := testBundle(t, "0.1.3", "a")
	next := testBundle(t, "0.1.4", "b")
	if err := installApp(old, dest, "v0.1.3", "a"); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if installApp(next, dest, "v0.1.4", "wrong") == nil {
		t.Fatal("wrong commit")
	}
	if installApp(next, dest, "v0.1.5", "b") == nil {
		t.Fatal("wrong version")
	}
	if err := installApp(old, dest, "v0.1.3", "a"); err != nil {
		t.Fatal(err)
	}
	same, err := os.Stat(dest)
	if err != nil || !os.SameFile(before, same) {
		t.Fatal("unexpected replacement")
	}
	if err := installApp(next, dest, "v0.1.4", "b"); err != nil {
		t.Fatal(err)
	}
	if installApp(old, dest, "v0.1.3", "a") == nil {
		t.Fatal("downgrade")
	}
	if err := os.WriteFile(filepath.Join(next, "Contents", "Info.plist"), []byte("invalid"), 0644); err != nil {
		t.Fatal(err)
	}
	if installApp(next, dest, "v0.1.5", "c") == nil {
		t.Fatal("corrupt app")
	}
	info, err := inspectApp(dest)
	if err != nil || info.Revision != "b" || info.Version != "0.1.4" {
		t.Fatal(info, err)
	}
	link := filepath.Join(t.TempDir(), "Ripsaw.app")
	if err := os.Symlink(dest, link); err != nil {
		t.Fatal(err)
	}
	if installApp(old, link, "v0.1.3", "a") == nil {
		t.Fatal("replaced symlink")
	}
	if installApp(old, t.TempDir(), "v0.1.3", "a") == nil {
		t.Fatal("replaced unrelated directory")
	}
}

// Sparkle.framework carries relative links; they pass only inside their framework.
func TestDesktopBundleFrameworkLinks(t *testing.T) {
	app := testBundle(t, "0.2.6", "a")
	fw := filepath.Join(app, "Contents", "Frameworks", "Sparkle.framework")
	if err := os.MkdirAll(filepath.Join(fw, "Versions", "B"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fw, "Versions", "B", "Sparkle"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"Versions/Current": "B", "Sparkle": "Versions/Current/Sparkle"} {
		if err := os.Symlink(target, filepath.Join(fw, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := bundleFiles(app); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct{ at, target string }{
		{"Contents/Frameworks/Sparkle.framework/Escape", "../../../MacOS/Ripsaw"},
		{"Contents/Frameworks/Sparkle.framework/Absolute", "/usr/bin/true"},
		{"Contents/Frameworks/Loose", "Sparkle.framework/Sparkle"},
		{"Contents/MacOS/Link", "Ripsaw"},
	} {
		at := filepath.Join(app, bad.at)
		if err := os.Symlink(bad.target, at); err != nil {
			t.Fatal(err)
		}
		if bundleFiles(app) == nil {
			t.Fatalf("accepted %s -> %s", bad.at, bad.target)
		}
		os.Remove(at)
	}
}
