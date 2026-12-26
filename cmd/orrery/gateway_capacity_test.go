package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// TestGatewayCapacityFlag checks that --capacity sets how many requests the gateway serves at once, that it defaults
// to gateway.DefaultCapacity, and that a value that is not a positive whole number is a usage error.
func TestGatewayCapacityFlag(t *testing.T) {
	t.Parallel()
	parsed, err := parseGatewayFlags([]string{"--capacity", "80"})
	if err != nil || parsed.capacity != 80 {
		t.Errorf("parseGatewayFlags(--capacity 80) = %+v, %v; want capacity 80", parsed, err)
	}
	parsed, err = parseGatewayFlags(nil)
	if err != nil || parsed.capacity != gateway.DefaultCapacity {
		t.Errorf("parseGatewayFlags(nil) = %+v, %v; want capacity %d", parsed, err, gateway.DefaultCapacity)
	}
	for _, value := range []string{"0", "-1", "many"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			_, err := parseGatewayFlags([]string{"--capacity", value})
			var usage usageError
			if !errors.As(err, &usage) {
				t.Errorf("parseGatewayFlags(--capacity %s) = %v; want a usage error", value, err)
			}
		})
	}
}

// TestGatewayWaitsAtCapacity exercises the command with a held upstream and a second POST.
func TestGatewayWaitsAtCapacity(t *testing.T) {
	t.Parallel()
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, gatewayTestAnswer)
	}))
	var released sync.Once
	t.Cleanup(func() {
		released.Do(func() { close(release) })
		upstream.Close()
	})
	getenv, _ := gatewayTestEnv(t, upstream.URL)
	run := startGatewayRun(t, getenv, "--capacity", "1")

	first := startGatewayPost(t, run.addr)
	<-arrived
	second := startGatewayPost(t, run.addr)
	released.Do(func() { close(release) })
	for _, result := range []<-chan gatewayAnswer{first, second} {
		if got := <-result; got.err != nil || got.status != http.StatusOK || got.body != gatewayTestAnswer {
			t.Errorf("POST = %+v, want 200 with the upstream's answer", got)
		}
	}
	if len(arrived) != 1 {
		t.Error("expected exactly one more upstream call")
	}
	if err := run.stop(); err != nil {
		t.Fatalf("orrery gateway stopped with %v, want nil", err)
	}
}

type gatewayAnswer struct {
	status int
	body   string
	err    error
}

// startGatewayPost waits for the server to start reading this POST, so the
// caller can hold a previous request open until this one reaches the gateway.
func startGatewayPost(t *testing.T, addr string) <-chan gatewayAnswer {
	t.Helper()
	reading := make(chan struct{})
	result := make(chan gatewayAnswer, 1)
	go func() {
		status, body, err := postMessages(t.Context(), addr, reading)
		result <- gatewayAnswer{status, body, err}
	}()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-reading:
		return result
	case got := <-result:
		t.Fatalf("POST ended before 100 Continue: %+v", got)
	case <-guard:
		t.Fatal("gateway did not read POST")
	}
	return nil
}

// postMessages posts the test's messages request to /v1/messages at addr, presenting the caller key, and returns the
// status and the body of the answer, or the error, so it may run off the test's goroutine.
func postMessages(ctx context.Context, addr string, reading chan<- struct{}) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/messages",
		strings.NewReader(gatewayTestMessages))
	if err != nil {
		return 0, "", fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Patchbay-Key", gatewayTestCallerKey)
	if reading != nil {
		req.Header.Set("Expect", "100-continue")
		trace := &httptrace.ClientTrace{Got100Continue: func() { close(reading) }}
		req = req.WithContext(httptrace.WithClientTrace(ctx, trace))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("post /v1/messages: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, "", fmt.Errorf("read answer: %w", err)
	}
	return resp.StatusCode, string(body), nil
}
