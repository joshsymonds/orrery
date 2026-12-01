package main

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
)

// gateSliceOptions returns the options of a serve on a socket of the test's own, and the getenv that serve reads with.
func gateSliceOptions(t *testing.T) (options, func(string) string) {
	t.Helper()
	getenv, _, _ := flightWiringEnv(t)
	opts, err := parseFlags([]string{"--socket", filepath.Join(t.TempDir(), "orreryd.sock")}, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	return opts, getenv
}

// TestGateSliceWeightIsSetAsTheControllerStarts checks that serve sets the gate slice's weight as it starts, before it
// serves on: the weight is set once, and serve returns no error once it is cancelled.
func TestGateSliceWeightIsSetAsTheControllerStarts(t *testing.T) {
	opts, getenv := gateSliceOptions(t)
	set := make(chan struct{}, 1)
	opts.gateSliceWeight = func(context.Context) error {
		set <- struct{}{}
		return nil
	}

	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, opts, slog.New(slog.DiscardHandler), getenv) }()
	select {
	case <-set:
	case err := <-served:
		t.Fatalf("serve returned before it set the gate slice's weight: %v", err)
	}
	cancel()
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

// TestGateSliceWeightFailureIsLoggedAndServingGoes checks that a failed weight is logged, and that serve goes on past it
// and returns no error once it is cancelled.
func TestGateSliceWeightFailureIsLoggedAndServingGoes(t *testing.T) {
	opts, getenv := gateSliceOptions(t)
	boom := errors.New("no user bus")
	set := make(chan struct{}, 1)
	opts.gateSliceWeight = func(context.Context) error {
		set <- struct{}{}
		return boom
	}

	var logs flightWiringLog
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, opts, slog.New(slog.NewTextHandler(&logs, nil)), getenv) }()
	select {
	case <-set:
	case err := <-served:
		t.Fatalf("serve returned before it set the gate slice's weight: %v", err)
	}
	cancel()
	if err := <-served; err != nil {
		t.Fatalf("serve returned %v after the weight failed, want it to serve until cancelled", err)
	}
	got := logs.String()
	if !strings.Contains(got, "set gate slice weight, serving anyway") || !strings.Contains(got, boom.Error()) {
		t.Errorf("log %q does not record the failed gate slice weight", got)
	}
}
