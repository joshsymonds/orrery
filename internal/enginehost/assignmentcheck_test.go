package enginehost

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
	"github.com/joshsymonds/orrery/internal/store"
)

func assignmentSpec(t *testing.T, change *v1.DeliveryChange) *enginev1.EpicContract {
	t.Helper()
	spec, err := store.DeliverySpecification(change)
	if err != nil {
		t.Fatal(err)
	}
	spec.Assignment = &enginev1.EngineerAssignment{
		Writer: "implementer", WriterReason: "One file.", Files: []string{"README"}, Gate: "check",
	}
	return spec
}

func assignmentGetenv(t *testing.T) func(string) string {
	t.Helper()
	config := t.TempDir()
	rolestest.Write(t, config,
		roles.Role{Name: "implementer", Harness: roles.HarnessClaude, WriterGuide: "Small changes."},
		roles.Role{Name: "reviewer", Harness: roles.HarnessClaude})
	return func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return config
		}
		return epicTestGetenv(key)
	}
}

// builderHosts reaches only the host the execution is placed on.
type builderHosts struct{ local hostexec.Hosts }

func (h builderHosts) Host(name string) (hostexec.Host, error) {
	if name != "builder" {
		return nil, errors.New("wrong host " + name)
	}
	return h.local.Host("")
}

func TestAssignmentCheckedOnExecutionHost(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	base := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	stepGitTestWrite(t, repo, "README", "offered\n")
	stepGitTestRun(t, repo, "commit", "-qam", "offered")
	candidate := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	stepGitTestRun(t, repo, "checkout", "-q", "--orphan", "unrelated")
	stepGitTestRun(t, repo, "commit", "-qm", "unrelated")
	unrelated := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	getenv := assignmentGetenv(t)
	service := &epicService{hosts: builderHosts{local: hostexec.LocalHosts()}}
	row := store.ChangeRow{ID: "synthetic-repo-0a1b2c3/one", Host: "builder", Repository: repo, Base: base}
	offer := func(commit string) func(*enginev1.EpicContract) {
		return func(spec *enginev1.EpicContract) { spec.Assignment.Candidate = commit }
	}
	writer := func(name string) func(*enginev1.EpicContract) {
		return func(spec *enginev1.EpicContract) { spec.Assignment.Writer = name }
	}
	gate := func(name string) func(*enginev1.EpicContract) {
		return func(spec *enginev1.EpicContract) { spec.Assignment.Gate = name }
	}
	for name, test := range map[string]struct {
		edit func(*enginev1.EpicContract)
		want string
	}{
		"eligible":            {writer("implementer"), ""},
		"offered":             {offer(candidate), ""},
		"judge as writer":     {writer("reviewer"), "assignment.writer"},
		"unknown writer":      {writer("nobody"), "assignment.writer"},
		"unknown gate":        {gate("absent"), "assignment.gate"},
		"agent gate":          {gate("review"), "assignment.gate"},
		"malformed":           {offer(candidate[:12]), "assignment.candidate"},
		"base as candidate":   {offer(base), "assignment.candidate"},
		"missing candidate":   {offer(strings.Repeat("c", 40)), "assignment.candidate"},
		"unrelated candidate": {offer(unrelated), "assignment.candidate"},
		"unknown judge": {
			func(spec *enginev1.EpicContract) { spec.Requirements[1].Item.Judge = "nobody" },
			"requirements[1].item.judge",
		},
		"unknown extra judge": {
			func(spec *enginev1.EpicContract) {
				item := proto.CloneOf(spec.Requirements[0].Item)
				item.Judge = "nobody"
				spec.Assignment.Candidate = candidate
				spec.Assignment.AdditionalEvidence = []*enginev1.EvidenceItem{item}
			},
			"assignment.additional_evidence[0].judge",
		},
		"discovery": {
			func(spec *enginev1.EpicContract) {
				spec.Assignment.Files, spec.Assignment.TestChanges = nil, []string{"greeting_test.go"}
			}, "",
		},
		"offered without files": {
			func(spec *enginev1.EpicContract) {
				spec.Assignment.Candidate = candidate
				spec.Assignment.Files, spec.Assignment.TestChanges = nil, []string{"greeting_test.go"}
			}, "assignment.files",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			spec := assignmentSpec(t, deliveryTestSpec(t, repo, "one", "R1", "R2"))
			test.edit(spec)
			err := service.checkAssignment(t.Context(), spec, row, getenv)
			if test.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("refusal = %v, want %q", err, test.want)
			}
		})
	}
}

func TestAssignmentRefusalStartsNothing(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t, false)
	change := f.proposal.Proposed.Changes[0]
	spec := assignmentSpec(t, change)
	spec.Assignment.Writer = "reviewer"
	body, err := protojson.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	change.Specification = string(body)
	if _, err = f.owner.Decide(t.Context(), connect.NewRequest(f.plan(t))); err != nil {
		t.Fatal(err)
	}
	service := newDeliveryService(ServeConfig{
		Delivery: f.store, Contracts: contractTestContracts(f.store), Epics: f.store, Host: "controller",
		ProofStages: archiveService{},
	})
	service.epics.getenv = assignmentGetenv(t)
	if err = service.drainStarts(t.Context()); err != nil {
		t.Fatal(err)
	}
	record, err := f.store.Delivery(t.Context(), &v1.DeliveryGetRequest{Contract: epicServiceID})
	if err != nil || record.State != store.DeliveryPreparationFailed ||
		!strings.Contains(record.String(), "assignment.writer") {
		t.Fatalf("start = %v, %v", record, err)
	}
	rows, err := f.store.Epics(t.Context())
	if err != nil || len(rows) != 0 {
		t.Fatalf("partial executions: %v, %v", rows, err)
	}
}
