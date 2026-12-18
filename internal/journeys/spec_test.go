package journeys

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestVerdictRequiresEveryCheck(t *testing.T) {
	t.Parallel()
	required := []string{"output", "commit"}
	pass := Check{Name: "output", Pass: true}
	commit := Check{Name: "commit", Pass: true}
	for name, got := range map[string][]Check{
		"empty": nil, "missing": {pass}, "duplicate": {pass, pass, commit},
		"failed": {pass, {Name: "commit"}}, "stray": {pass, commit, {Name: "other", Pass: true}},
	} {
		if err := Verify(required, got); err == nil {
			t.Errorf("%s verdict passed", name)
		}
	}
	if err := Verify(required, []Check{commit, pass}); err != nil {
		t.Error(err)
	}
	if Verify(nil, nil) == nil || Verify([]string{"output", "output"}, []Check{pass}) == nil {
		t.Error("invalid declarations accepted")
	}
}

func TestEvidenceKeepsPayloadsPrivate(t *testing.T) {
	t.Parallel()
	event := Event{Kind: Prompt, Source: "peer", Attempt: "turn-1", Bytes: 8, Data: []byte("sensitive fixture body")}
	report, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(report), "fixture") || strings.Contains(string(report), "Data") ||
		strings.Contains(string(report), "c2Vuc2l0") {
		t.Fatalf("leaked raw payload: %s", report)
	}
	var parsed Event
	if err = json.Unmarshal(
		report,
		&parsed,
	); err != nil || parsed.Kind != Prompt || parsed.Bytes != 8 ||
		parsed.Data != nil {
		t.Fatal("missing attribution or payload leaked")
	}
}
