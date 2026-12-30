package enginehost

import (
	"io"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/engine/session"
)

// errorTurnResult is the result line of a turn that ended in error with the text "Prompt is too long" and no structured
// return, as claude writes it.
const errorTurnResult = `{"type":"result","subtype":"success","is_error":true,"result":"Prompt is too long",` +
	`"session_id":"session_1"}` + "\n"

// errorTurnStdin is the stdin of a session process that takes every write and keeps none.
type errorTurnStdin struct{}

func (errorTurnStdin) Write(p []byte) (int, error) { return len(p), nil }

func (errorTurnStdin) Close() error { return nil }

// errorTurnStdout reads the stdout lines of a session process. It ends only once release is closed, so the session's
// initialize write, which fails once its stream has ended, is written while the stream is still open.
type errorTurnStdout struct {
	lines   io.Reader
	release <-chan struct{}
}

func (s errorTurnStdout) Read(p []byte) (int, error) {
	n, err := s.lines.Read(p)
	if err == io.EOF {
		<-s.release
	}
	return n, err
}

// errorTurnProcess is a session process whose stdout is the stdout lines, and which exits when they end. It stands in
// for claude, whose lines the session's translator reads.
type errorTurnProcess struct{ stdout io.ReadCloser }

func (p errorTurnProcess) Stdin() io.WriteCloser { return errorTurnStdin{} }

func (p errorTurnProcess) Stdout() io.ReadCloser { return p.stdout }

func (p errorTurnProcess) Stderr() string { return "" }

func (p errorTurnProcess) Stop() error { return nil }

func (p errorTurnProcess) Wait() error { return nil }

// translatedTurnEnds reads the stdout lines through a session, as the session translates what claude writes, and
// returns the turn ends they give in order, as the manager hands them to a step.
func translatedTurnEnds(t *testing.T, stdout string) []session.TurnEnded {
	t.Helper()
	release := make(chan struct{})
	stream := errorTurnStdout{lines: strings.NewReader(stdout), release: release}
	sess, err := session.New(errorTurnProcess{stdout: io.NopCloser(stream)})
	close(release)
	if err != nil {
		t.Fatalf("start session over the stdout lines: %v", err)
	}
	var ends []session.TurnEnded
	for line := range sess.Lines() {
		for _, event := range line.Events {
			if ended, ok := event.(session.TurnEnded); ok {
				ends = append(ends, ended)
			}
		}
	}
	return ends
}

// TestErrorTurnEndNamesItsError checks that a step whose turn ends in error with no return says so: its turn check,
// which takes the schema check's place, and its end reason hold the error's text, and a turn that ends with no error and
// no return still reads as missing on its schema check.
func TestErrorTurnEndNamesItsError(t *testing.T) {
	t.Parallel()
	t.Run("prompt_too_long", func(t *testing.T) {
		t.Parallel()
		f := newStepLoopFixture(t, nil)
		_, done := f.start(t)

		// The first error turn is sent back, and the second, which fails the same way, repeats it and ends the step.
		for _, ended := range translatedTurnEnds(t, errorTurnResult+errorTurnResult) {
			f.run.Return(ended)
		}
		waitRunEnd(t, done)

		row := f.row(t)
		// The turn check's detail is the terminal reason and the error text; the result line gives no terminal reason.
		const detail = ": Prompt is too long"
		if len(row.Checks) != 2 {
			t.Fatalf("checks = %+v, want one turn check per round", row.Checks)
		}
		for _, check := range row.Checks {
			if check.Name != stepLoopTurnName || check.OK || check.Detail != detail {
				t.Errorf("round %d check = %+v, want a failing turn check with detail %q", check.Round, check, detail)
			}
		}
		t.Logf("turn check detail: %q", row.Checks[0].Detail)
		t.Logf("step end: %s, reason: %q", row.End, row.Reason)
		if row.End != stepLoopEndChecksFailed || !strings.Contains(row.Reason, "Prompt is too long") {
			t.Errorf("end = %q reason %q, want checks_failed naming %q", row.End, row.Reason, "Prompt is too long")
		}
	})
	t.Run("no_error_no_return", func(t *testing.T) {
		t.Parallel()
		f := newStepLoopFixture(t, nil)
		_, done := f.start(t)

		// The turn with no error and no return is sent back, and the done return after it ends the step done.
		stdout := `{"type":"result","subtype":"success","is_error":false,"result":"all done","session_id":"session_1"}` +
			"\n" +
			`{"type":"result","subtype":"success","is_error":false,"result":"done",` +
			`"structured_output":{"status":"DONE"},"session_id":"session_1"}` + "\n"
		for _, ended := range translatedTurnEnds(t, stdout) {
			f.run.Return(ended)
		}
		waitRunEnd(t, done)

		row := f.row(t)
		if len(row.Checks) == 0 || row.Checks[0].Round != 1 || row.Checks[0].Name != stepLoopSchemaName {
			t.Fatalf("checks = %+v, want round 1's schema check first", row.Checks)
		}
		const want = "$: missing return value"
		if got := row.Checks[0].Detail; got != want {
			t.Errorf("round 1 schema detail = %q, want %q", got, want)
		}
		t.Logf("schema check detail: %q", row.Checks[0].Detail)
	})
}

func TestStepSubmissionRefusalIsFinal(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	f.run.worked.Store(true)
	const message = "no Daybreak access"
	ended := session.TurnEnded{IsError: true, TerminalReason: "submission_refused", Result: message}
	if f.run.turnEnded(t.Context(), ended) || len(f.sessions.continuedTexts()) != 0 {
		t.Fatalf("retried rejected submission: %v", f.sessions.continuedTexts())
	}
	if row := f.row(t); row.End != "failed" || !strings.Contains(row.Reason, message) || len(row.Checks) > 0 {
		t.Fatalf("end %q, reason %q, checks %v", row.End, row.Reason, row.Checks)
	}
}
