package main

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"

	"github.com/shreeve/ripsaw/internal/meter"
)

// Keep the wire format numeric. Round only copies prepared for display.
func roundAt(x, scale float64) float64 {
	n := math.Round(x * scale)
	if n == 0 {
		return 0
	} // no negative zero
	return n / scale
}
func number(x float64) string {
	return strconv.FormatFloat(x, 'f', -1, 64)
}
func decimal(x float64) string { return number(roundAt(x, 100)) }

// Keep the sign of genuine debt and the one-token launch boundary visible.
// Noise narrower than one scheduler unit disappears first.
func balanceValue(x float64) float64 {
	x = roundAt(x, 1e6)
	y := roundAt(x, 100)
	if (x < 0 && y == 0) || (x < 1 && y == 1) {
		return x
	}
	return y
}
func roundedHost(host *meter.Host) *meter.Host {
	if host == nil {
		return nil
	}
	h := *host
	h.Busy = roundAt(h.Busy, 100)
	h.Idle = roundAt(float64(h.CPUs)-h.Busy, 100)
	if h.Runnable != nil {
		runnable := roundAt(*h.Runnable, 10)
		h.Runnable = &runnable
	}
	return &h
}

func (v snapshot) MarshalJSON() ([]byte, error) {
	type plain snapshot
	v.Balance = balanceValue(v.Balance)
	v.Host = roundedHost(v.Host)
	v.Tasks = slices.Clone(v.Tasks)
	for i := range v.Tasks {
		t := &v.Tasks[i]
		t.Seconds = roundAt(t.Seconds, 1000)
		t.CPU = roundAt(t.CPU, 100)
		if t.Demand != nil {
			d := *t.Demand
			d.Runnable = roundAt(d.Runnable, 100)
			d.Waiting = roundAt(d.Waiting, 100)
			t.Demand = &d
		}
	}
	return json.Marshal(plain(v))
}

// Near a decision boundary, keep a short honest label in human output.
// JSON and traces retain the precise numeric reading in those cases.
func balanceText(x float64) string {
	b := balanceValue(x)
	if b < 0 && roundAt(b, 100) == 0 {
		return "<0"
	}
	if b < 1 && roundAt(b, 100) == 1 {
		return "<1"
	}
	return number(b)
}
