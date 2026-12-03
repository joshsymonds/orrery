package fleethost_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
)

// replying returns a reply that answers every Work with res and err.
func replying(res *fleetv1.Result, err error) func(*fleetv1.Work) (*fleetv1.Result, error) {
	return func(*fleetv1.Work) (*fleetv1.Result, error) {
		return res, err
	}
}

// TestPanesWakeAndDecline checks that WakePane and DeclinePane send their Works with the pane's fields, and that each Result
// maps to the error or answer the node client gives for it: a woken pane, a refusal, a withdrawn Work, a host that did not
// answer, and each decline refusal.
func TestPanesWakeAndDecline(t *testing.T) {
	t.Parallel()
	keeper := &fakeKeeper{}
	h := fleethost.New(fleethost.Config{Name: hostName, Keeper: keeper})
	ctx := t.Context()

	keeper.reply = replying(&fleetv1.Result{Ok: true, Answer: &fleetv1.Result_WakePane{
		WakePane: &fleetv1.WakePaneAnswer{Woke: true},
	}}, nil)
	woke, err := h.WakePane(ctx, "orrery", "%3", "keep going")
	if err != nil || !woke {
		t.Fatalf("WakePane = %t, %v; want the pane woken", woke, err)
	}
	works := keeper.works()
	if wake := works[len(works)-1].GetWakePane(); wake.GetServer() != "orrery" || wake.GetPane() != "%3" ||
		wake.GetText() != "keep going" {
		t.Fatalf("the wake_pane Work names %q, %q, %q", wake.GetServer(), wake.GetPane(), wake.GetText())
	}

	keeper.reply = replying(
		&fleetv1.Result{Detail: "pane is gone", ResultCode: fleetv1.ResultCode_RESULT_CODE_FAILED},
		nil,
	)
	if _, err = h.WakePane(ctx, "orrery", "%3", "keep going"); !errors.Is(err, node.ErrRefused) {
		t.Fatalf("WakePane refused = %v, want node.ErrRefused", err)
	}
	keeper.reply = replying(&fleetv1.Result{
		Detail:     "the host's take ended",
		ResultCode: fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE,
	}, nil)
	if _, err = h.WakePane(ctx, "orrery", "%3", "keep going"); !errors.Is(err, holderhost.ErrUnreachable) {
		t.Fatalf("WakePane withdrawn = %v, want holderhost.ErrUnreachable", err)
	}
	keeper.reply = replying(nil, errors.New("the host has no take"))
	if _, err = h.WakePane(ctx, "orrery", "%3", "keep going"); !errors.Is(err, holderhost.ErrUnreachable) {
		t.Fatalf("WakePane with no answer = %v, want holderhost.ErrUnreachable", err)
	}

	keeper.reply = replying(&fleetv1.Result{Ok: true}, nil)
	if err = h.DeclinePane(ctx, "%3", "question-hash"); err != nil {
		t.Fatalf("DeclinePane: %v", err)
	}
	works = keeper.works()
	if decline := works[len(works)-1].GetDeclinePane(); decline.GetPane() != "%3" ||
		decline.GetQuestionHash() != "question-hash" {
		t.Fatalf("the decline_pane Work names %q, %q", decline.GetPane(), decline.GetQuestionHash())
	}
	for _, tc := range []struct {
		code fleetv1.ResultCode
		want error
	}{
		{code: fleetv1.ResultCode_RESULT_CODE_QUESTION_NOT_OPEN, want: node.ErrQuestionNotOpen},
		{code: fleetv1.ResultCode_RESULT_CODE_PANE_IN_MODE, want: node.ErrPaneInMode},
		{code: fleetv1.ResultCode_RESULT_CODE_FAILED, want: node.ErrRefused},
	} {
		keeper.reply = replying(&fleetv1.Result{Detail: "refused", ResultCode: tc.code}, nil)
		if err = h.DeclinePane(ctx, "%3", "question-hash"); !errors.Is(err, tc.want) {
			t.Fatalf("DeclinePane refused with %s = %v, want %v", tc.code, err, tc.want)
		}
	}
}

// healthedKeeper is a fakeKeeper whose Health is health, received at received, so a read of the host's readings finds them.
type healthedKeeper struct {
	*fakeKeeper
	health   *fleetv1.Health
	received time.Time
}

// Health returns the health and the time it was received, as the test sets them.
func (k *healthedKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	return k.health, k.received, nil
}

// TestPanesFromHeartbeat checks that ListPanes and Roots read the host's stored heartbeat, that Load reads the newest health
// the host sent, that Heard and Reach answer the Keeper's, and that a host that was never heard has no heartbeat or health,
// so each read names it.
func TestPanesFromHeartbeat(t *testing.T) {
	t.Parallel()
	heard := time.Date(2026, time.December, 1, 9, 30, 0, 0, time.UTC)
	panes := []*orreryv1.Pane{{Id: "%1", Host: hostName}, {Id: "%2", Host: hostName}}
	keeper := &healthedKeeper{
		fakeKeeper: &fakeKeeper{
			reach: true,
			heard: heard,
			heartbeat: &fleetv1.Heartbeat{
				Panes: []*fleetv1.HostPane{{Pane: panes[0], Server: "default"}, {Pane: panes[1]}},
				Roots: []string{"/work"},
			},
		},
		health:   &fleetv1.Health{Readings: &fleetv1.HostReadings{LoadPercent: 42.5, MemoryPercent: 61.25}},
		received: healthReceivedAt(),
	}
	h := fleethost.New(fleethost.Config{Name: hostName, Keeper: keeper})
	ctx := t.Context()

	got, err := h.ListPanes(ctx)
	if err != nil {
		t.Fatalf("ListPanes: %v", err)
	}
	if len(got) != len(panes) {
		t.Fatalf("ListPanes = %d panes, want %d", len(got), len(panes))
	}
	for i := range panes {
		if !proto.Equal(got[i], panes[i]) {
			t.Fatalf("pane %d = %v, want %v", i, got[i], panes[i])
		}
	}
	load, err := h.Load(ctx)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := (node.Load{LoadPercent: 42.5, MemoryPercent: 61.25}); load != want {
		t.Fatalf("Load = %+v, want %+v", load, want)
	}
	roots, err := h.Roots(ctx)
	if err != nil {
		t.Fatalf("Roots: %v", err)
	}
	if !slices.Equal(roots, []string{"/work"}) {
		t.Fatalf("Roots = %q, want [/work]", roots)
	}
	if !h.Heard().Equal(heard) {
		t.Fatalf("Heard = %v, want %v", h.Heard(), heard)
	}
	if reach, _ := h.Reach(); !reach {
		t.Fatal("Reach = false, want the Keeper's reach")
	}

	keeper.fakeKeeper.heartbeat = nil
	keeper.fakeKeeper.heard = time.Time{}
	keeper.health = &fleetv1.Health{}
	keeper.received = time.Time{}
	if _, err = h.ListPanes(ctx); err == nil || !strings.Contains(err.Error(), hostName) {
		t.Fatalf("ListPanes of a host never heard = %v, want an error naming %s", err, hostName)
	}
	if _, err = h.Load(ctx); err == nil || !strings.Contains(err.Error(), hostName) {
		t.Fatalf("Load of a host never heard = %v, want an error naming %s", err, hostName)
	}
	if _, err = h.Roots(ctx); err == nil || !strings.Contains(err.Error(), hostName) {
		t.Fatalf("Roots of a host never heard = %v, want an error naming %s", err, hostName)
	}
}
