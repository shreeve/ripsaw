package main

/*
#include <stdio.h>
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

type appInfo struct {
	ID         string `json:"CFBundleIdentifier"`
	Executable string `json:"CFBundleExecutable"`
	Version    string `json:"CFBundleShortVersionString"`
	Revision   string `json:"RipsawCommit"`
}

func desktopTarget(requested bool) (string, bool, error) {
	dir := os.Getenv("RIPSAW_APPLICATIONS_DIR")
	if dir == "" {
		dir = "/Applications"
	}
	if !filepath.IsAbs(dir) {
		return "", false, errors.New("RIPSAW_APPLICATIONS_DIR must be absolute")
	}
	dest := filepath.Join(dir, "Ripsaw.app")
	if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
		if requested {
			return dest, false, nil
		}
		return "", true, nil
	}
	info, err := inspectApp(dest)
	if err != nil {
		return "", false, fmt.Errorf("%w (use --cli-only to skip the app)", err)
	}
	return dest, "v"+info.Version == releaseTag && info.Revision == buildVersion(), nil
}

func inspectApp(path string) (appInfo, error) {
	var app appInfo
	st, err := os.Lstat(path)
	if err != nil {
		return app, err
	}
	if !st.IsDir() || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Mode().Perm()&0022 != 0 {
		return app, fmt.Errorf("expected a protected application owned by this user at %s", path)
	}
	if err := bundleFiles(path); err != nil {
		return app, err
	}
	raw, err := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", filepath.Join(path, "Contents", "Info.plist")).Output()
	if err != nil || json.Unmarshal(raw, &app) != nil || app.ID != "com.shreeve.ripsaw" || app.Executable != "Ripsaw" {
		return app, fmt.Errorf("unrecognized Ripsaw.app at %s", path)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--strict", "--deep", "--all-architectures", "-R=identifier \"com.shreeve.ripsaw\"", path).CombinedOutput(); err != nil {
		return app, fmt.Errorf("Ripsaw.app signature verification failed: %w (%s)", err, out)
	}
	return app, nil
}

// bundleFiles accepts regular files only, except the relative links inside
// an embedded framework (Sparkle's Versions/Current and its aliases).
func bundleFiles(path string) error {
	frameworks := filepath.Join(path, "Contents", "Frameworks")
	return filepath.WalkDir(path, func(p string, item os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if item.IsDir() || item.Type().IsRegular() || frameworkLink(frameworks, p, item) {
			return nil
		}
		return fmt.Errorf("unexpected file in Ripsaw.app: %s", p)
	})
}

// frameworkLink accepts a relative symlink in Contents/Frameworks/X.framework
// that resolves inside that same framework.
func frameworkLink(frameworks, p string, item os.DirEntry) bool {
	if item.Type()&os.ModeSymlink == 0 {
		return false
	}
	rel, err := filepath.Rel(frameworks, p)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	top := strings.SplitN(rel, string(filepath.Separator), 2)[0]
	if !strings.HasSuffix(top, ".framework") {
		return false
	}
	target, err := os.Readlink(p)
	if err != nil || target == "" || filepath.IsAbs(target) {
		return false
	}
	root := filepath.Join(frameworks, top)
	inside, err := filepath.Rel(root, filepath.Join(filepath.Dir(p), target))
	return err == nil && inside != "." && !strings.HasPrefix(inside, "..")
}

// Publish the whole bundle in one operation. An open viewer can keep
// running. No quit event, service stop or privilege escalation is needed.
func publishApp(stage, dest string, existing os.FileInfo) error {
	flags := C.uint(C.RENAME_EXCL)
	if existing != nil {
		st, err := os.Lstat(dest)
		if err != nil || !os.SameFile(existing, st) {
			return errors.New("Ripsaw.app changed during update")
		}
		flags = C.RENAME_SWAP
	}
	a, b := C.CString(stage), C.CString(dest)
	defer C.free(unsafe.Pointer(a))
	defer C.free(unsafe.Pointer(b))
	if rc, err := C.renamex_np(a, b, flags); rc != 0 {
		return fmt.Errorf("install %s: %w", dest, err)
	}
	return nil
}

func installApp(src, dest, tag, rev string) error {
	old, err := os.Lstat(dest)
	if err == nil {
		info, err := inspectApp(dest)
		if err != nil {
			return err
		}
		if info.Revision != "" {
			change, err := newer("v"+info.Version, tag)
			if err != nil {
				return fmt.Errorf("Ripsaw.app: %w", err)
			}
			if !change {
				if info.Revision != rev {
					return errors.New("Ripsaw.app release has a different revision")
				}
				fmt.Println("Ripsaw.app current:", tag)
				return nil
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(dest), ".ripsaw-app-")
	if err != nil {
		return fmt.Errorf("stage Ripsaw.app: %w", err)
	}
	defer os.RemoveAll(dir)
	stage := filepath.Join(dir, "Ripsaw.app")
	if out, err := exec.Command("/usr/bin/ditto", src, stage).CombinedOutput(); err != nil {
		return fmt.Errorf("copy Ripsaw.app: %w (%s)", err, out)
	}
	info, err := inspectApp(stage)
	if err != nil {
		return err
	}
	if "v"+info.Version != tag || info.Revision != rev {
		return errors.New("Ripsaw.app does not match the command release")
	}
	if err := publishApp(stage, dest, old); err != nil {
		return err
	}
	fmt.Println("Installed", tag, "at", dest)
	fmt.Println("If Ripsaw.app is open, quit and reopen it to use the new version.")
	return nil
}
