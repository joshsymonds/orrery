package node

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// fakePane is the pane that the decline tests decline.
const fakePane = "%1"

// fakeHostPanes is the HostPanes of these tests. DeclinePane answers declineErr and records each of its calls. The tests
// reach the panes only through the agent's decline-pane op, so no test calls Handler, Watch or Load, which HostPanes also
// names, and each answers nothing.
type fakeHostPanes struct {
	// declineErr is what DeclinePane answers, and declined records the pane and question hash of each of its calls.
	declineErr error
	declined   [][2]string
}

// Handler serves no pane.
func (*fakeHostPanes) Handler() http.Handler {
	return http.NotFoundHandler()
}

// Watch waits until ctx ends, and sends no event.
func (*fakeHostPanes) Watch(ctx context.Context, _ func(PaneEvent) error) error {
	<-ctx.Done()
	return ctx.Err()
}

// Load answers the zero Load.
func (*fakeHostPanes) Load(context.Context) (Load, error) {
	return Load{}, nil
}

// DeclinePane records the pane and question hash, and answers the fake's declineErr. The agent calls it on the goroutine
// that serves the Work, and the test reads declined only after the answer has returned, so it takes no lock.
func (p *fakeHostPanes) DeclinePane(_ context.Context, pane, questionHash string) error {
	p.declined = append(p.declined, [2]string{pane, questionHash})
	return p.declineErr
}

// TestNodeDeclinePane answers a decline-pane Work through the agent. The agent hands the pane and question hash to its
// HostPanes, and each refusal the HostPanes gives keeps its result_code in the Result: a pane in a tmux mode, and any
// other failure, which is FAILED. An agent with no panes fails the op. A question not open is answered in
// TestAnswerWorkWakeDeclineAndState.
func TestNodeDeclinePane(t *testing.T) {
	declineWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_DeclinePane{DeclinePane: &fleetv1.DeclinePane{
		Pane: fakePane, QuestionHash: "h-ask",
	}}}
	for _, tc := range []struct {
		name       string
		declineErr error
		code       fleetv1.ResultCode
	}{
		{name: "declined"},
		{
			name: "pane in a tmux mode", declineErr: fmt.Errorf("copy mode: %w", ErrPaneInMode),
			code: fleetv1.ResultCode_RESULT_CODE_PANE_IN_MODE,
		},
		{
			name: "other failure", declineErr: errors.New("tmux is gone"),
			code: fleetv1.ResultCode_RESULT_CODE_FAILED,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			panes := &fakeHostPanes{declineErr: tc.declineErr}
			rig := newAnswerRig(t, AgentConfig{Panes: panes})
			got := rig.answer(t, declineWork)
			if tc.code == fleetv1.ResultCode_RESULT_CODE_UNSPECIFIED {
				wantResult(t, got, &fleetv1.Result{Id: answerID, Ok: true})
			} else {
				wantCode(t, got, tc.code)
			}
			if want := [][2]string{{fakePane, "h-ask"}}; !slices.Equal(panes.declined, want) {
				t.Fatalf("declined = %v, want %v", panes.declined, want)
			}
		})
	}
	rig := newAnswerRig(t, AgentConfig{})
	wantCode(t, rig.answer(t, declineWork), fleetv1.ResultCode_RESULT_CODE_FAILED)
}
