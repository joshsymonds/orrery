package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Synthetic values only. fleetSecretText is the fleet secret the --fleet-secret file of these tests holds, and
// fleetSecretAgentName is the hosts.toml agent that is listed, whose fake listener stands in for it.
const (
	fleetSecretText      = "synthetic-fleet-secret"
	fleetSecretAgentName = "fleet-agent"
)

// fleetSecretRequest is one request that a fake agent read, with the error that reading it or answering it failed with.
type fleetSecretRequest struct {
	req json.RawMessage
	err error
}

// fleetSecretReply is the failure that each fake agent answers with, so the controller's call fails at once.
type fleetSecretReply struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// fleetSecretAgent is a fake agent listener of these tests. It reads the request that each connection opens with, and
// sends it on requests. Each answers with a failure, so the controller's call fails at once.
type fleetSecretAgent struct {
	addr     string
	requests chan fleetSecretRequest
}

// startFleetSecretAgent starts a fake agent on a loopback port of its own, which runs until the test ends.
func startFleetSecretAgent(t *testing.T) fleetSecretAgent {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for the fake agent: %v", err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		if err := ln.Close(); err != nil {
			t.Errorf("close the fake agent: %v", err)
		}
	})
	agent := fleetSecretAgent{addr: ln.Addr().String(), requests: make(chan fleetSecretRequest, 8)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go agent.answer(conn, done)
		}
	}()
	return agent
}

// answer reads the request that conn opens with, sends it on the agent's requests, and answers it with a failure. A
// read or answer that fails is sent with the request, and so is a conn that fails to close.
func (a fleetSecretAgent) answer(conn net.Conn, done <-chan struct{}) {
	var got fleetSecretRequest
	got.err = json.NewDecoder(conn).Decode(&got.req)
	if got.err == nil {
		got.err = json.NewEncoder(conn).Encode(fleetSecretReply{Code: "failed", Message: "fleet secret test"})
	}
	got.err = errors.Join(got.err, conn.Close())
	select {
	case a.requests <- got:
	case <-done:
	}
}

// fleetSecretHostsFile returns a hosts file that lists the one agent of these tests, at addr.
func fleetSecretHostsFile(addr string) string {
	return "[[hosts]]\nname = \"" + fleetSecretAgentName + "\"\naddress = \"" + addr + "\"\n"
}

// fleetSecretFileWith writes data to a file of the test's own that only its owner can read, which --fleet-secret names,
// and returns the file's path.
func fleetSecretFileWith(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fleet-secret")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatalf("write the fleet secret file: %v", err)
	}
	return path
}

// TestFleetSecretOrreryd starts orreryd, with a hosts file that lists the fake agent, and shows that a start with a host
// listed and the secret of the --fleet-secret file reaches READY. It also shows that a start with a host listed and no
// usable fleet secret fails, and names --fleet-secret, before any request reaches the agent.
func TestFleetSecretOrreryd(t *testing.T) {
	t.Run("a host listed with the flag's secret starts", func(t *testing.T) {
		agent := startFleetSecretAgent(t)
		getenv, root := hostMigrationEnv(t, fleetSecretHostsFile(agent.addr))
		args := []string{
			"--socket", filepath.Join(root, "orreryd.sock"), "--host", hostMigrationName,
			"--fleet-secret", fleetSecretFileWith(t, fleetSecretText),
		}
		opts, err := parseFlags(args, getenv)
		if err != nil {
			t.Fatalf("parseFlags: %v", err)
		}
		startHostMigrationServe(t, getenv, opts)
	})

	refusals := []struct {
		name       string
		secretFile string
	}{
		{name: "no --fleet-secret"},
		{name: "a --fleet-secret file that holds no secret", secretFile: fleetSecretFileWith(t, " \n")},
	}
	for _, tc := range refusals {
		t.Run("a host listed with "+tc.name+" fails naming the flag", func(t *testing.T) {
			agent := startFleetSecretAgent(t)
			getenv, root := hostMigrationEnv(t, fleetSecretHostsFile(agent.addr))
			args := []string{"--socket", filepath.Join(root, "orreryd.sock"), "--host", hostMigrationName}
			if tc.secretFile != "" {
				args = append(args, "--fleet-secret", tc.secretFile)
			}
			opts, err := parseFlags(args, getenv)
			if err != nil {
				t.Fatalf("parseFlags: %v", err)
			}
			err = serve(t.Context(), opts, slog.New(slog.DiscardHandler), getenv)
			if err == nil {
				t.Fatal("serve started with a host listed and no usable --fleet-secret, want an error")
			}
			if !strings.Contains(err.Error(), "--fleet-secret") {
				t.Errorf("serve error = %v, want one naming --fleet-secret", err)
			}
			select {
			case got := <-agent.requests:
				t.Errorf("the agent received a request %+v before serve refused to start", got.req)
			default:
			}
		})
	}
}
