package timeline

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestLostWorldReportsLastObservationWithoutTranscript(t *testing.T) {
	t.Parallel()
	sc := journeys.Scenario{Name: "case", Required: []string{"edit"}}
	result := journeys.Result{Events: []journeys.Event{
		{
			Source: "peer",
			ID:     "call",
			Name:   "turn",
			Kind:   journeys.Prompt,
			Phase:  "start",
			Data:   []byte("private body"),
			Bytes:  12,
		},
	}}
	r, err := Report(sc, "revision", result, errors.New("private error"), time.Second)
	if err == nil || r.Passed || r.Revision != "revision" || r.Name != "case" || r.Time.Interrupted != 1 ||
		r.Time.PromptBytes != 12 ||
		r.Elapsed != time.Second ||
		!strings.Contains(r.Failure, "turn") {
		t.Fatal("missing interrupted case evidence")
	}
	buf, err := json.Marshal(r)
	if err != nil || strings.Contains(string(buf), "private") {
		t.Fatal("unsafe report")
	}
}

func TestReportRechecksChildAssertionsAndIdentity(t *testing.T) {
	t.Parallel()
	sc := journeys.Scenario{Name: "case", Required: []string{"edit"}}
	valid := journeys.Result{
		Version:  1,
		Name:     "case",
		Revision: "revision",
		Passed:   true,
		Checks:   []journeys.Check{{Name: "edit", Pass: true}},
		Events:   []journeys.Event{{Name: "edit", ID: "1"}},
	}
	if r, err := Report(sc, "revision", valid, nil, time.Second); err != nil || !r.Passed {
		t.Fatal("complete case rejected")
	}
	for _, change := range []func(*journeys.Result){
		func(r *journeys.Result) { r.Checks = nil }, func(r *journeys.Result) { r.Revision = "other" },
		func(r *journeys.Result) { r.Passed = false }, func(r *journeys.Result) { r.Name = "other" },
		func(r *journeys.Result) { r.Events = nil }, func(r *journeys.Result) { r.Version++ },
		func(r *journeys.Result) { r.Events = append(r.Events, r.Events...) },
	} {
		broken := valid
		change(&broken)
		if r, err := Report(sc, "revision", broken, nil, time.Second); err == nil || r.Passed || r.Failure == "" {
			t.Fatal("false pass or missing failure")
		}
	}
}
