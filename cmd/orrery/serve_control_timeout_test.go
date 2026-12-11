package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/push"
)

// serveFlagArgs is the least `orrery serve` takes: a listen address and one login.
func serveFlagArgs(extra ...string) []string {
	return append([]string{"--listen", "127.0.0.1:0", "--allow-login", serveTestLogin}, extra...)
}

// TestServeControlTimeoutFlag checks the --control-timeout test seam of `orrery serve`: without it the bound is zero,
// which the server reads as its default, a duration replaces it, a negative one is a usage error, and the usage text
// does not list the seam.
func TestServeControlTimeoutFlag(t *testing.T) {
	t.Parallel()
	parsed, err := parseServeFlags(serveFlagArgs())
	if err != nil {
		t.Fatalf("parseServeFlags: %v", err)
	}
	if parsed.controlTimeout != 0 {
		t.Errorf("controlTimeout without the flag = %v, want 0, the server's default", parsed.controlTimeout)
	}

	parsed, err = parseServeFlags(serveFlagArgs("--control-timeout", "1h"))
	if err != nil {
		t.Fatalf("parseServeFlags(--control-timeout 1h): %v", err)
	}
	if parsed.controlTimeout != time.Hour {
		t.Errorf("controlTimeout for 1h = %v, want 1h", parsed.controlTimeout)
	}

	_, err = parseServeFlags(serveFlagArgs("--control-timeout", "-1s"))
	var usage usageError
	if !errors.As(err, &usage) || !strings.Contains(err.Error(), "--control-timeout must not be negative") {
		t.Errorf("parseServeFlags(--control-timeout -1s) error = %v, want the negative-value usage error", err)
	}
	if strings.Contains(usageText, "control-timeout") {
		t.Errorf("usage text lists the --control-timeout test seam:\n%s", usageText)
	}
}

// TestServeFlagsKeepTheirRefusalsAndDefaults checks that serve's command line reads as it did before the seam: the
// listen address, the logins in order, the default push host when none is named, and a usage error for a missing
// --listen, no --allow-login and an argument that is no flag.
func TestServeFlagsKeepTheirRefusalsAndDefaults(t *testing.T) {
	t.Parallel()
	parsed, err := parseServeFlags([]string{
		"--listen", "127.0.0.1:0", "--allow-login", "a@example.invalid", "--allow-login", "b@example.invalid",
		"--metrics-listen", "127.0.0.1:1", "--fleet-secret", "/secret",
	})
	if err != nil {
		t.Fatalf("parseServeFlags: %v", err)
	}
	if parsed.listen != "127.0.0.1:0" || parsed.metricsListen != "127.0.0.1:1" || parsed.fleetSecret != "/secret" {
		t.Errorf("parsed = %+v, want the listen, metrics and fleet secret given", parsed)
	}
	if !slices.Equal(parsed.logins, listFlag{"a@example.invalid", "b@example.invalid"}) {
		t.Errorf("logins = %v, want both in the order given", parsed.logins)
	}
	if !slices.Equal(parsed.pushHosts, listFlag{push.DefaultPushHost}) {
		t.Errorf("pushHosts with none named = %v, want the default %s", parsed.pushHosts, push.DefaultPushHost)
	}

	refused := []struct {
		args []string
		want string
	}{
		{[]string{"--allow-login", serveTestLogin}, "--listen is required"},
		{[]string{"--listen", "127.0.0.1:0"}, "at least one --allow-login is required"},
		{serveFlagArgs("extra"), `unexpected argument "extra"`},
	}
	for _, tc := range refused {
		_, err = parseServeFlags(tc.args)
		var usage usageError
		if !errors.As(err, &usage) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parseServeFlags(%v) error = %v, want a usage error holding %q", tc.args, err, tc.want)
		}
	}
}
