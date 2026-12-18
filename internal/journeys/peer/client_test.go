package peer

import (
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// serveTurns serves handler over HTTP on a private Unix socket and returns the socket's path.
func serveTurns(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "peer.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Close()
		if err := <-served; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	})
	return socket
}

// The client posts each turn as JSON to http://journey/turn over the socket and returns the backend's reply.
func TestTurnClientPostsOverUnixSocket(t *testing.T) {
	t.Parallel()
	want := Request{
		Harness: "codex",
		Model:   "fixture-codex",
		Prompt:  fixturePrompt,
		Session: "fixture-thread",
		Args:    []string{"app-server", "--stdio"},
	}
	for name, reply := range map[string]Reply{
		"answer": {Text: fixtureAnswer},
		"fail":   {Text: "fixture refusal", Fail: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			received := make(chan Request, 1)
			socket := serveTurns(t, func(w http.ResponseWriter, r *http.Request) {
				media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if r.Method != http.MethodPost || r.URL.Path != "/turn" || r.Host != "journey" || err != nil ||
					media != "application/json" {
					http.Error(w, "unexpected request", http.StatusBadRequest)
					return
				}
				var got Request
				if err = json.NewDecoder(r.Body).Decode(&got); err != nil {
					http.Error(w, "undecodable turn", http.StatusBadRequest)
					return
				}
				select {
				case received <- got:
				default:
					http.Error(w, "repeated turn", http.StatusConflict)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(reply)
			})
			got, err := dial(socket)(t.Context(), want)
			if err != nil {
				t.Fatal(err)
			}
			if got != reply {
				t.Fatalf("reply %+v, want %+v", got, reply)
			}
			if sent := <-received; !reflect.DeepEqual(sent, want) {
				t.Fatalf("backend received %+v, want %+v", sent, want)
			}
		})
	}
}

// A backend refusal or an absent backend is an error, never a reply, and the error never quotes the prompt.
func TestTurnClientReportsBackendFailure(t *testing.T) {
	t.Parallel()
	refusing := serveTurns(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "fixture backend failure", http.StatusInternalServerError)
	})
	for name, socket := range map[string]string{
		"refused": refusing,
		"absent":  filepath.Join(t.TempDir(), "absent.sock"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reply, err := dial(socket)(t.Context(), Request{Harness: "claude", Prompt: fixturePrompt})
			if err == nil {
				t.Fatalf("got reply %+v from a failed backend", reply)
			}
			if strings.Contains(err.Error(), "PRIVATE-7f3a") {
				t.Fatal("client error quotes the prompt")
			}
		})
	}
}
