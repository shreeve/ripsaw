package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shreeve/ripsaw"
)

var releasePattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func newer(current, next string) (bool, error) {
	if !releasePattern.MatchString(current) || !releasePattern.MatchString(next) {
		return false, errors.New("update requires a tagged installation and a stable release")
	}
	a, b := strings.Split(current[1:], "."), strings.Split(next[1:], ".")
	for i := range a {
		x, e1 := strconv.ParseUint(a[i], 10, 64)
		y, e2 := strconv.ParseUint(b[i], 10, 64)
		if e1 != nil || e2 != nil {
			return false, errors.New("invalid release number")
		}
		if y < x {
			return false, fmt.Errorf("refusing downgrade from %s to %s", current, next)
		}
		if y > x {
			return true, nil
		}
	}
	return false, nil
}

func executablePath() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func binaryHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Reuse the same platform selection, checksum, provenance and isolated
// executable checks as the public installer. Stage on the target filesystem.
func installLatest(exe string, app, cliOnly bool) (string, string, error) {
	dir := filepath.Dir(exe)
	old, err := os.Lstat(exe)
	if err != nil {
		return "", "", err
	}
	if !old.Mode().IsRegular() || old.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || old.Mode().Perm()&0022 != 0 {
		return "", "", errors.New("update requires a protected executable owned by this user")
	}
	tmp, err := os.MkdirTemp(dir, ".ripsaw-update-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp)
	current, target := releaseTag, ""
	if !cliOnly {
		var matches bool
		target, matches, err = desktopTarget(app)
		if err != nil {
			return "", "", err
		}
		// An older CLI may have updated only itself. Fetch the same
		// package again if the desktop still needs that release.
		if !matches {
			current = ""
		}
	}
	cmd := exec.Command("/bin/bash", "-c", ripsaw.Installer, "ripsaw-installer")
	cmd.Env = append(os.Environ(), "BIN="+tmp, "RIPSAW_UPDATE_CURRENT="+current,
		"RIPSAW_UPDATE_APP="+strconv.FormatBool(target != ""))
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("release verification failed: %w", err)
	}
	if current != "" && string(data) == "Current "+current+"\n" {
		if target != "" {
			fmt.Println("Ripsaw.app current:", current)
		}
		return releaseTag, buildVersion(), nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Verified ") || strings.HasPrefix(line, "SHA-256 only.") {
			fmt.Println(line)
		}
	}
	staged := filepath.Join(tmp, "ripsaw")
	check, err := os.MkdirTemp("/tmp", "rs-check-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(check)
	cmd = exec.Command(staged, "version")
	cmd.Env = append(os.Environ(), "RIPSAW_HOME="+check)
	version, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("testing release: %w", err)
	}
	lines := bytes.Split(bytes.TrimSpace(version), []byte("\n"))
	if len(lines) != 3 || string(lines[1]) != "Pool   not running" {
		return "", "", errors.New("unexpected release identity")
	}
	rev := strings.TrimPrefix(string(lines[0]), "Client ")
	tag := strings.TrimPrefix(string(lines[2]), "Release ")
	change, err := newer(releaseTag, tag)
	if err != nil {
		return "", "", err
	}
	if !change && rev != buildVersion() {
		return "", "", errors.New("release tag matches but commits differ")
	}
	if err = os.Chmod(staged, old.Mode().Perm()); err != nil {
		return "", "", err
	}
	now, err := os.Lstat(exe)
	if err != nil || !os.SameFile(old, now) {
		return "", "", errors.New("executable changed during update")
	}
	if target != "" {
		if err := installApp(filepath.Join(tmp, "Ripsaw.app"), target, tag, rev); err != nil {
			return "", "", err
		}
	}
	if !change {
		return tag, rev, nil
	}
	if err = os.Rename(staged, exe); err != nil {
		return "", "", err
	}
	fmt.Println("Installed", tag, "at", exe)
	return tag, rev, nil
}

// homebrewInstall reports an executable under a Homebrew Cellar, which
// brew owns: replacing it in place would leave brew's record wrong.
func homebrewInstall(exe string) bool {
	return strings.Contains(filepath.ToSlash(exe), "/Cellar/")
}

func update(app, cliOnly bool, drain time.Duration) error {
	if os.Getenv("RIPSAW_ACTIVE") == "1" {
		return errors.New("run update outside a Ripsaw task")
	}
	exe, err := executablePath()
	if err != nil {
		return err
	}
	if homebrewInstall(exe) {
		return fmt.Errorf("%s belongs to Homebrew. Update it with: brew upgrade ripsaw", exe)
	}
	if !releasePattern.MatchString(releaseTag) {
		return errors.New("use the release installer for a development build")
	}
	if filepath.Base(exe) != "ripsaw" {
		return errors.New("run the installed ripsaw executable")
	}
	// Lock the directory, so two copies cannot race across an inode replacement.
	dir, err := os.Open(filepath.Dir(exe))
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("cannot lock installation for update: %w", err)
	}
	fmt.Println("Checking the latest Ripsaw release…")
	tag, rev, err := installLatest(exe, app, cliOnly)
	if err != nil {
		return err
	}
	hash, err := binaryHash(exe)
	if err != nil {
		return err
	}
	path, err := endpoint()
	if err != nil {
		return err
	}
	c, err := connect(path, false)
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		fmt.Println("Current:", tag, "(no running pool)")
		return nil
	}
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if err = send(c, request{Op: "upgrade-v1", Path: exe, Release: tag, Revision: rev, Digest: hash}); err != nil {
		return err
	}
	var msg reply
	if err = json.NewDecoder(c).Decode(&msg); err != nil {
		return fmt.Errorf("could not confirm pool handoff, check ripsaw version: %w", err)
	}
	if msg.Error == "unknown operation" {
		return errors.New("this pool predates automatic updates. Follow the one-time idle handoff in the README")
	}
	if msg.Error != "" {
		return errors.New(msg.Error)
	}
	if msg.Pending {
		if drain > 0 {
			return drainUpdate(path, tag, rev, drain)
		}
		fmt.Printf("Pool update to %s pending. It will switch automatically when all runs finish.\n", tag)
		return nil
	}
	if msg.Reload {
		// The inherited listener queues this probe until the new server is ready.
		if err := verifyPool(path, tag, rev); err != nil {
			return err
		}
	}
	fmt.Println("Client and pool current:", tag)
	return nil
}

func verifyPool(path, tag, rev string) error {
	conn, err := connect(path, false)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(12 * time.Second))
	if err = send(conn, request{Op: "status"}); err != nil {
		return err
	}
	var probe reply
	if err = json.NewDecoder(conn).Decode(&probe); err != nil {
		return err
	}
	if v := probe.Status; v != nil && v.UpdateError != "" && v.PoolRelease != tag {
		return fmt.Errorf("the pool kept %s with all its work: %s", v.PoolRelease, v.UpdateError)
	}
	if probe.Status == nil || probe.Status.PoolVersion != rev || probe.Status.PoolRelease != tag {
		return errors.New("could not verify the new pool, check ripsaw version")
	}
	return nil
}
