package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
)

// listedPanes is a Panes client that answers List with its panes. A call of any other method panics, since the pane
// questions make none.
type listedPanes struct {
	orreryv1connect.PanesClient
	panes []*v1.Pane
}

func (l listedPanes) List(
	context.Context, *connect.Request[v1.PanesListRequest],
) (*connect.Response[v1.PanesListResponse], error) {
	return connect.NewResponse(&v1.PanesListResponse{Panes: l.panes}), nil
}

// fakePaneAgent is the agent of one host: its Panes lists panes, and DeclinePane records each call and answers
// declineErr.
type fakePaneAgent struct {
	panes      []*v1.Pane
	declineErr error
	declined   []string
}

func (a *fakePaneAgent) Panes() orreryv1connect.PanesClient {
	return listedPanes{panes: a.panes}
}

func (a *fakePaneAgent) DeclinePane(_ context.Context, pane, questionHash string) error {
	a.declined = append(a.declined, pane+" "+questionHash)
	return a.declineErr
}

// seenRouter records the key of each Seen it is told. The pane questions call it on the test's goroutine.
type seenRouter struct {
	seen []notice.Key
}

func (*seenRouter) Notify(context.Context, route.Notice) {}

func (*seenRouter) Changed(notice.Key) {}

func (r *seenRouter) Seen(_ context.Context, key notice.Key, _ int64) {
	r.seen = append(r.seen, key)
}

// TestHostPaneQuestionsReadAndDeclineThroughTheAgent reads and declines a pane on vermissian from a controller named
// ultraviolet. The question comes from the agent's pane listing, the decline goes to the agent, and each agent refusal
// keeps its meaning. A pane the agent does not list, and a host that is neither the controller nor an agent, find no
// pane. A pane seen is reported to the router under the pane's host.
func TestHostPaneQuestionsReadAndDeclineThroughTheAgent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	agent := &fakePaneAgent{panes: []*v1.Pane{
		{Id: "%1", State: "waiting", QuestionHash: "h-ask", Changed: 1_700_000_100},
		{Id: "%2", State: "working", QuestionHash: "h-old", Changed: 1_700_000_050},
	}}
	router := &seenRouter{}
	questions := &hostPaneQuestions{
		controller: "ultraviolet",
		local:      newPaneQuestions(questionServer(options{})),
		agents:     map[string]paneAgent{"vermissian": agent},
		router:     router,
	}

	got, err := questions.PaneQuestion(ctx, "vermissian", "%1")
	if err != nil {
		t.Fatalf("PaneQuestion: %v", err)
	}
	if want := (enginehost.PaneQuestion{Waiting: true, Hash: "h-ask", Changed: 1_700_000_100}); got != want {
		t.Errorf("question of %%1 = %+v, want %+v", got, want)
	}
	got, err = questions.PaneQuestion(ctx, "vermissian", "%2")
	if err != nil {
		t.Fatalf("PaneQuestion of %%2: %v", err)
	}
	if got.Waiting {
		t.Errorf("question of %%2 = %+v, want not waiting", got)
	}
	for _, host := range []string{"vermissian", "elsewhere"} {
		pane := "%9"
		if host == "elsewhere" {
			pane = "%1"
		}
		if _, err := questions.PaneQuestion(ctx, host, pane); !errors.Is(err, enginehost.ErrNoPane) {
			t.Errorf("PaneQuestion of %s on %s = %v, want ErrNoPane", pane, host, err)
		}
	}

	if err := questions.DeclinePane(ctx, "vermissian", "%1", "h-ask"); err != nil {
		t.Fatalf("DeclinePane: %v", err)
	}
	for _, tc := range []struct {
		agentErr, want error
	}{
		{fmt.Errorf("guard: %w", node.ErrQuestionNotOpen), enginehost.ErrQuestionNotOpen},
		{fmt.Errorf("copy mode: %w", node.ErrPaneInMode), enginehost.ErrPaneInMode},
	} {
		agent.declineErr = tc.agentErr
		if err := questions.DeclinePane(ctx, "vermissian", "%1", "h-ask"); !errors.Is(err, tc.want) {
			t.Errorf("DeclinePane with agent error %v = %v, want %v", tc.agentErr, err, tc.want)
		}
	}
	if err := questions.DeclinePane(ctx, "elsewhere", "%1", "h-ask"); !errors.Is(err, enginehost.ErrNoPane) {
		t.Errorf("DeclinePane on an unknown host = %v, want ErrNoPane", err)
	}
	if want := []string{"%1 h-ask", "%1 h-ask", "%1 h-ask"}; !slices.Equal(agent.declined, want) {
		t.Errorf("agent declines = %v, want %v", agent.declined, want)
	}

	questions.PaneSeen(ctx, "vermissian", "%1", time.Unix(1_700_000_200, 0))
	if want := []notice.Key{{Pane: "%1", Host: "vermissian"}}; !slices.Equal(router.seen, want) {
		t.Errorf("router seen keys = %+v, want %+v", router.seen, want)
	}
}
