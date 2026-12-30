package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The release workflow renders the Homebrew formula from the four archives.
func TestHomebrewFormula(t *testing.T) {
	dist := t.TempDir()
	platforms := []string{"osx-arm64", "osx-amd64", "linux-arm64", "linux-amd64"}
	sums := map[string]string{}
	for _, p := range platforms {
		data := []byte("archive " + p)
		if err := os.WriteFile(filepath.Join(dist, "ripsaw-v1.2.3-"+p+".tar.gz"), data, 0644); err != nil {
			t.Fatal(err)
		}
		sums[p] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	render := func() (string, error) {
		out, err := exec.Command("../../scripts/homebrew-formula.sh", "v1.2.3", dist).Output()
		return string(out), err
	}
	formula, err := render()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(formula, "@") || strings.Contains(formula, "Template") || !strings.Contains(formula, `license "MIT"`) {
		t.Fatalf("formula:\n%s", formula)
	}
	for _, p := range platforms {
		want := fmt.Sprintf("download/v1.2.3/ripsaw-v1.2.3-%s.tar.gz\"\n      sha256 \"%s\"", p, sums[p])
		if !strings.Contains(formula, want) {
			t.Errorf("%s: want %q", p, want)
		}
	}
	if ruby, err := exec.LookPath("ruby"); err == nil {
		check := filepath.Join(dist, "ripsaw.rb")
		os.WriteFile(check, []byte(formula), 0644)
		if out, err := exec.Command(ruby, "-c", check).CombinedOutput(); err != nil {
			t.Fatalf("ruby -c: %v %s", err, out)
		}
	}
	renderCask := func() (string, error) {
		out, err := exec.Command("../../scripts/homebrew-formula.sh", "v1.2.3", dist, "--cask").Output()
		return string(out), err
	}
	if _, err := renderCask(); err == nil {
		t.Fatal("rendered the cask without the app")
	}
	app := []byte("app")
	if err := os.WriteFile(filepath.Join(dist, "Ripsaw.dmg"), app, 0644); err != nil {
		t.Fatal(err)
	}
	cask, err := renderCask()
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("version \"1.2.3\"\n  sha256 \"%x\"", sha256.Sum256(app))
	if strings.Contains(cask, "@") || strings.Contains(cask, "Template") || !strings.Contains(cask, want) ||
		!strings.Contains(cask, `binary "#{appdir}/Ripsaw.app/Contents/Helpers/ripsaw"`) {
		t.Fatalf("cask:\n%s", cask)
	}
	os.Remove(filepath.Join(dist, "ripsaw-v1.2.3-linux-arm64.tar.gz"))
	if _, err := render(); err == nil {
		t.Fatal("rendered without every archive")
	}
}
