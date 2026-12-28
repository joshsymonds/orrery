package integration_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func (p *deliveryProject) originDirector(t *testing.T, words, audience string) *deliveryPeer {
	t.Helper()
	stepReadoptWrite(t, filepath.Join(p.root, "config", "orrery", "role-definitions.toml"),
		"[astra-high]\nharness = \"claude\"\n")
	d := p.conversation(t, words)
	a := p.proposal("list", "START", words)
	a["publication"] = "PUBLICATION_ACCEPTANCE_ONLY"
	if audience != "" {
		a["publication"], a["audience"] = "PUBLICATION_REQUIRED", audience
	}
	if result := submitDesigns(t, d, a); !strings.Contains(result, "EXECUTION_INTENT_ACTIVE") {
		t.Fatal(result)
	}
	d.generation = 1
	if text := d.run(t, fields{"notice": true}, true); !strings.Contains(text, "Design list, generation 1") {
		t.Fatal(text)
	}
	return d
}

func TestOriginDirectorEvidence(t *testing.T) {
	p := boundedProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	d := p.originDirector(t, "Fix list. Stop at acceptance.", "")
	d.act(t, "commission", "commission", fields{
		"id": "render", "objective": "Repair empty list", "blueprints": []string{"empty"}, "owned": []string{"list"},
		"target": "Accepted",
	})
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, repairList)
	e.act(t, "submit", "submit", fields{"id": "fixed"})
	e.finish(t, "ready", "Repaired")
	for _, r := range wave(t, p, rev) {
		r.finish(t, "done", "No gaps")
	}
	p.next(t, "Reviewer", "materiality").finish(t, "done", "Conforms")
	p.until(t, func(s *v1.Design) bool {
		return len(s.Reviews) == 1 && s.Reviews[0].Conclusion == v1.Conclusion_CONCLUSION_ACCEPTED
	})

	probe := fields{
		"revision": "fixed", "blueprints": []string{"empty"}, "argv": []string{"sh", "-ec", "pwd; ./list"},
	}
	result := d.act(t, "sample", "capture", probe)
	o := result.Observation
	dir, output, ok := strings.Cut(o.GetEvidence().GetText(), "\n")
	if !ok || !filepath.IsAbs(dir) || dir == p.repo || strings.TrimSpace(output) != "[]" {
		t.Fatal("expected the repaired list in a private checkout", o)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("capture checkout %q after teardown: %v", dir, err)
	}
	if o.GetActor() != d.Session || o.Revision != rev || o.ExitCode == nil || *o.ExitCode != 0 ||
		o.Evidence.Subject.Kind != v1.SubjectKind_SUBJECT_KIND_CANDIDATE ||
		o.Evidence.Subject.Id != "fixed" || result.Attempt.Manifest.Environment == "" {
		t.Fatal(result)
	}
	d.act(t, "done", "fulfill", fields{
		"observations": []string{o.Id}, "explanation": "The accepted CLI prints [] for an empty list.",
	})
	s := p.inspect(t, 0).Design
	if s.Delivered == nil || len(s.Delivered.Observations) != 1 || s.Delivered.Observations[0] != o.Id ||
		len(s.Releases) != 0 || len(s.Candidates[0].Checks) != 0 {
		t.Fatal(s)
	}
}

func TestOriginDirectorAudience(t *testing.T) {
	p := newDeliveryProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	const start = "Start and publish list on both hosts."
	d := p.originDirector(t, start, "both hosts")
	d.act(t, "resolve", "audience", fields{"source": "Inventory", "members": []fields{
		{"target": "desktop", "state": "AUDIENCE_STATE_REQUIRED"},
		{"target": "laptop", "state": "AUDIENCE_STATE_REQUIRED"},
	}})
	change := fields{"source": "Laptop sold", "members": []fields{
		{"target": "laptop", "state": "AUDIENCE_STATE_EXCLUDED", "reason": "Sold"},
	}}
	d.refused(t, "frozen", "audience", change, "ownerInstruction")
	change["ownerInstruction"] = start
	d.refused(t, "used", "audience", change, "already recorded")
	const words = "I sold the laptop. Exclude it."
	wantExit(t, p.orrery(t, "session", "say", d.Session, words), 0)
	if text := d.run(t, fields{"notice": true}, true); !strings.Contains(text, words) {
		t.Fatal(text)
	}
	change["ownerInstruction"] = "Exclude it."
	d.refused(t, "partial", "audience", change, "verbatim")
	change["ownerInstruction"] = words
	result := d.act(t, "exclude", "audience", change)
	if d.act(t, "exclude", "audience", change).Version != result.Version {
		t.Fatal("retry changed the decision")
	}
	d.refused(t, "reuse", "audience", change, "already recorded")
	s := p.inspect(t, 0).Design
	if len(s.Audience) != 2 || s.Audience[1].Actor != d.Session || s.Audience[1].OwnerInstruction != words {
		t.Fatal(s.Audience)
	}
}
