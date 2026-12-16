package main

import "errors"

func desktopTarget(requested bool) (string, bool, error) {
	if requested {
		return "", false, errors.New("--app requires macOS")
	}
	return "", true, nil
}

func installApp(src, dest, tag, rev string) error {
	return errors.New("Ripsaw.app requires macOS")
}
