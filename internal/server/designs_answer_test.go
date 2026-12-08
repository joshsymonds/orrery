package server_test

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/stage"
	"github.com/joshsymonds/orrery/internal/store"
)

// designAnswerDesign is the design the answer tests ask their question on, and designAnswerSession is the sessions row
// a session header names in the answer tests.
const (
	designAnswerDesign  = "design-answer"
	designAnswerSession = "session-answer"
)

// designAnswerTime is the unix seconds the answer tests store as the creation of the design, the question and the
// answer.
const designAnswerTime int64 = 1_700_000_300

// seedDesignQuestion creates the design designAnswerDesign in st with one open question, which recommends its first
// option.
func seedDesignQuestion(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	if err := st.CreateDesign(ctx, store.Design{
		ID: designAnswerDesign, Title: "Design answer", Conversation: designSession,
		Created: time.Unix(designAnswerTime, 0),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	if _, err := st.AskDesignQuestion(ctx, store.DesignQuestion{
		Design:         designAnswerDesign,
		Text:           "Should the scout stay?",
		Options:        []string{"Keep the scout", "Drop the scout"},
		Recommendation: "Keep the scout",
		Asked:          time.Unix(designAnswerTime, 0),
	}); err != nil {
		t.Fatalf("AskDesignQuestion: %v", err)
	}
}

// serveStageEngine serves orreryd's Stage service over st on a loopback listener until the test ends, with the fixed
// answer clock. It returns a generated Stage client for the listener.
func serveStageEngine(t *testing.T, st *store.Store) enginev1connect.StageClient {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	stages := stage.NewService(stage.Config{
		Store: st,
		Now:   func() time.Time { return time.Unix(designAnswerTime, 0) },
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- enginehost.ServeWith(ctx, ln, enginehost.ServeConfig{Stage: stages}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith: %v", err)
		}
	})
	return enginev1connect.NewStageClient(http.DefaultClient, "http://"+ln.Addr().String())
}

// designsAnswerHandler returns the guarded handler of a server reading designs from reader and forwarding the answers
// to stages, which is nil for none.
func designsAnswerHandler(t *testing.T, reader *store.Reader, stages enginev1connect.StageClient) http.Handler {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins:        []string{allowedLogin},
		Tmux:          newTmuxClient(t),
		Push:          newPushStore(t),
		Sessions:      reader,
		StageCommands: stages,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}
