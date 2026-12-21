package interpret

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperInterruptedJudgment(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	for range 2 {
		calls := w.fakes.steps.calls
		last := calls[len(calls)-1]
		if err := w.s.ApplyEngine(
			t.Context(),
			[]store.EngineOp{store.StepEnd{ID: last.ID, End: "engine_restarted"}},
			runClock(),
		); err != nil {
			t.Fatal(err)
		}
		log := w.pass()
		next := w.fakes.steps.calls
		if len(next) != len(calls)+1 || next[len(calls)].ID == last.ID || next[len(calls)].Role != "shipper" ||
			w.flowOf(last.Epic).Epic.Phase != store.PhaseReleasing {
			t.Fatalf(
				"lost judgment stopped or duplicated reviewed work: %d calls, phase %s %s",
				len(next),
				w.flowOf(last.Epic).Epic.Phase,
				log,
			)
		}
	}
	call := w.fakes.steps.calls[2]
	w.endStep(
		call.ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{call.Epic}, "reason": "ship independently"},
	)
	w.pass()
	if d, err := w.s.Shipping(
		t.Context(),
		call.Epic,
	); err != nil || d.ID != call.ID ||
		d.State != store.ShippingSelected {
		t.Fatalf("fresh choice did not land: %+v %v", d, err)
	}
}

func TestShipperCorrectableAnswers(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	now := runClock()
	w.runner.now = func() time.Time { return now }
	w.pass()
	call := w.fakes.steps.calls[0]
	if call.ReturnCheck == nil {
		t.Fatal("missing Shipper return check")
	}
	for _, tc := range []struct {
		members []string
		when    int64
		reason  string
		want    string
	}{
		{[]string{"absent"}, 0, "publish", runEpic},
		{[]string{runEpic, runEpic}, 0, "publish", runEpic},
		{[]string{runEpic, releaseSecondEpic}, 0, "publish", "incompatible"},
		{[]string{runEpic}, 1, "publish", "Omit reconsider"},
		{[]string{runEpic}, 0, " ", "reason"},
		{[]string{}, now.Unix(), "wait", "future"},
		{[]string{}, now.Unix() + 1, "wait", ""},
		{[]string{releaseSecondEpic}, 0, "publish", ""},
	} {
		answer := shipperReturn{Status: "done", Members: tc.members, Reason: tc.reason}
		if tc.when != 0 {
			answer.Reconsider = &tc.when
		}
		raw, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		got := call.ReturnCheck(t.Context(), raw)
		if tc.want == "" && len(got) != 0 || !strings.Contains(strings.Join(got, " "), tc.want) {
			t.Errorf("answer %s got %q, want %q", raw, got, tc.want)
		}
	}
}

func TestShipperExpiredAnswer(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	call := w.fakes.steps.calls[0]
	w.endStep(
		call.ID,
		"done",
		"done",
		map[string]any{
			"status":     "done",
			"members":    []string{},
			"reason":     "await interface",
			"reconsider": runClock().Unix(),
		},
	)
	w.pass()
	if len(w.fakes.steps.calls) != 2 || w.fakes.steps.calls[1].Role != "shipper" ||
		w.flowOf(call.Epic).Epic.Phase != store.PhaseReleasing {
		t.Fatalf(
			"elapsed answer stopped reviewed work: %d starts, phase %s",
			len(w.fakes.steps.calls),
			w.flowOf(call.Epic).Epic.Phase,
		)
	}
}

func TestShipperMissingStartOnWake(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.fakes.steps.refuse = errors.New("role unavailable")
	w.pass()
	calls := w.fakes.steps.calls
	if len(calls) == 0 {
		t.Fatal("no Shipper call attempted")
	}
	first := calls[0]
	flow := w.flowOf(first.Epic)
	if flow.Epic.Phase != store.PhaseReleasing || len(releaseRunsOf(flow.Releases, store.ReleasePartShipper)) != 1 {
		t.Fatalf("missing start stopped host or repeated journal entries: %+v", flow.Releases)
	}
	w.fakes.steps.refuse = nil
	w.pass()
	next := w.fakes.steps.calls
	if len(next) != len(calls)+1 || next[len(calls)].ID != first.ID {
		t.Fatal("did not recover unstarted judgment under its original ID")
	}
}

func TestShipperFinalRefusal(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	first := w.fakes.steps.calls[0]
	if err := w.s.ApplyEngine(
		t.Context(),
		[]store.EngineOp{store.StepEnd{ID: first.ID, End: "failed", Reason: "refused release authority"}},
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	w.pass()
	flow := w.flowOf(first.Epic)
	if flow.Epic.Phase != store.PhaseStopped || !strings.Contains(flow.Epic.Parked, "refused release authority") {
		t.Fatalf("lost final refusal: %s %q", flow.Epic.Phase, flow.Epic.Parked)
	}
}

func TestShipperCorrectsGroupingAfterPush(t *testing.T) {
	t.Parallel()
	w, _, _, _ := shippingPair(t)
	queue, err := w.s.ShippingQueue(t.Context(), runEpic, runClock())
	if err != nil || len(queue) != 2 {
		t.Fatalf("read ready contributions: %+v %v", queue, err)
	}
	members := []string{queue[0].ID, queue[1].ID}
	if why := shippingMembers(members, queue); why != "" {
		t.Fatalf("compatible contributions refused: %s", why)
	}
	for _, prepared := range []bool{false, true} {
		queue[1].Prepared = prepared
		if !prepared {
			queue[1].Published = 1
		} else {
			queue[1].Published = 0
		}
		if why := shippingMembers(members, queue); !strings.Contains(why, queue[1].ID) {
			t.Fatalf("group containing an existing release needs a targeted correction, got %q", why)
		}
		if why := shippingMembers(members[1:], queue); why != "" {
			t.Fatalf("solo continuation refused: %s", why)
		}
		if shippingEffects(queue[0], queue) == shippingEffects(queue[1], queue) {
			t.Fatal("prompt advertises the existing candidate as available for grouping")
		}
	}
}

func TestShipperReconsiderOnlyOnWait(t *testing.T) {
	t.Parallel()
	queue := []store.ShippingEntry{{ID: runEpic, Phase: store.PhaseReleasing, Path: "release"}}
	check := (&Runner{now: runClock}).shipperCheck(queue)
	ship := `{"status":"done","members":["` + runEpic + `"],"reason":"unblock"}`
	if got := check(t.Context(), []byte(ship)); len(got) != 0 {
		t.Fatal(got)
	}
	old := strings.TrimSuffix(ship, "}") + `,"reconsider":0}`
	if got := check(t.Context(), []byte(old)); len(got) == 0 {
		t.Error("accepted a reconsider field on immediate publication")
	}
	row := store.StepRow{
		ID:     "old",
		End:    "done",
		Result: old,
		Schema: `{"type":"object","additionalProperties":false,"properties":{
"status":{"type":"string","enum":["done"]},"members":{"type":"array","items":{"type":"string"}},
"reason":{"type":"string"},"reconsider":{"type":"integer"}},"required":["status","members","reason","reconsider"]}`,
	}
	if !acceptShippingDecision(row, queue, nil, runClock(), queue, &store.Shipping{}) {
		t.Fatal("lost an old publication with its required zero")
	}
}
