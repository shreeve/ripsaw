package main

import "errors"

var errAffinity = errors.New("--on requires Linux CPU affinity")

func place(*request, string) error          { return errAffinity }
func execOn(string, string, []string) error { return errAffinity }
