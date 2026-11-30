package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/gateway"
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

// TestGatewayServesItsCapacityAndRefusesTheNext starts the command with --capacity 1 over an upstream that holds the
// first request open. While it is held, a second request gets the gateway's 503 refusal and never reaches the upstream;
// once it is released, the first gets the upstream's answer.
func TestGatewayServesItsCapacityAndRefusesTheNext(t *testing.T) {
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

	type answer struct {
		status int
		body   string
	}
	first := make(chan answer, 1)
	go func() {
		status, body, err := postMessages(context.WithoutCancel(t.Context()), run.addr)
		if err != nil {
			body = err.Error()
		}
		first <- answer{status, body}
	}()
	<-arrived

	status, body := postGatewayMessages(t, run.addr)
	if status != http.StatusServiceUnavailable || !strings.Contains(body, "gateway: request capacity exhausted") {
		t.Errorf("second POST while the first is held = %d %q, want 503 capacity exhausted", status, body)
	}
	released.Do(func() { close(release) })
	if got := <-first; got.status != http.StatusOK || got.body != gatewayTestAnswer {
		t.Errorf("first POST = %d %q, want 200 with the upstream's answer", got.status, got.body)
	}
	select {
	case <-arrived:
		t.Error("the refused request reached the upstream")
	default:
	}
	if err := run.stop(); err != nil {
		t.Fatalf("orrery gateway stopped with %v, want nil", err)
	}
}

// postMessages posts the test's messages request to /v1/messages at addr, presenting the caller key, and returns the
// status and the body of the answer, or the error, so it may run off the test's goroutine.
func postMessages(ctx context.Context, addr string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/messages",
		strings.NewReader(gatewayTestMessages))
	if err != nil {
		return 0, "", fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Patchbay-Key", gatewayTestCallerKey)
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
