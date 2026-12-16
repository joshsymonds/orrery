package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// outputsConfig is the trusted installation and ledger facts a reserved managed check reopens with. Each field is one fact
// the reopen derives its approved outputs from, so a case changes exactly one of them.
type outputsConfig struct {
	paths    []string // the pinned profile's outputs.paths, tree-relative
	ret      string   // the pinned profile's outputs.return
	maxBytes int64    // the pinned profile's outputs.max_bytes
	required string   // the origin's authenticated required profile; empty means none
	reports  map[string]string
	members  []proof.Member // the proof declaration's members
	selected []string       // the ledger's selected members
	files    []string       // files the check itself keeps
}

func defaultOutputsConfig() outputsConfig {
	return outputsConfig{
		paths:    []string{physicalReport, "member.txt", "diagnostic.dump", "extra.txt"},
		ret:      "return",
		maxBytes: 1024,
		required: "check",
		reports:  map[string]string{"check": physicalReport},
		members:  []proof.Member{{ID: "check", Artifacts: []string{"member.txt"}}},
		selected: []string{"check"},
	}
}

// outputsDecl is the installed declaration of the candidate: one profile running the reserved argv.
func outputsDecl(cfg outputsConfig) string {
	paths := make([]string, len(cfg.paths))
	for i, name := range cfg.paths {
		paths[i] = fmt.Sprintf("%q", name)
	}
	return fmt.Sprintf(`version = 1
[profiles.check]
argv = ["/bin/check", "check"]
tree = "."
base = "commit"
edits = []
locality = "portable"
routes = [{class="studio", name="build"}]
toolchain = {lock="devenv.lock", entry="devenv", cache="project"}
inputs = {portable=[], site_bound=[]}
outputs = {paths=[%s], max_bytes=%d, return=%q, dump="deny"}
capabilities = {platform="linux-amd64", tools=["devenv"]}
exclusive = {host=false, device=false, resources=[]}
minimum = {cpu_cores=0.5, ram_bytes=4096}
estimate = {cpu_cores=1.25, gpu_count=0}
`, strings.Join(paths, ", "), cfg.maxBytes, cfg.ret)
}

// newOutputsFixture reserves the check on a candidate that installs outputsDecl. The reviewed base is the candidate itself, or
// its earlier parent, so both orderings reopen the same way.
func newOutputsFixture(t *testing.T, cfg outputsConfig, earlier bool) *reopenFixture {
	t.Helper()
	f := newPhysicalFixture(t)
	parent := f.rev
	f.rev = stepGitTestCommit(t, f.repo, map[string]string{
		fleet.DeclarationPath: outputsDecl(cfg),
		"devenv.lock":         "lock",
	})
	base := f.rev
	if earlier {
		base = parent
	}
	pin := reservedPin(t, &v1.DeliveryChange{Repository: f.repo, Host: "origin", Base: base})
	f.spec = ProofCheck{
		exchange: &projectExchange{req: proof.RecipeRequest{
			Pin: *pin, DeclarationSHA256: pin.SHA256, Base: base, Candidate: f.rev,
			Manifest: &v1.ProofRecord_Manifest{Argv: []string{"/bin/check", "check"}, Directory: "."},
		}},
		Members: cfg.members,
		Files:   cfg.files,
	}
	f.work("check")
	f.mu.Lock()
	f.works[0].WardenRequest = "warden-check"
	f.works[0].Owners = []proof.Ownership{{Receiver: f.works[0].Source.Inputs.Receiver}}
	f.works[0].Source.Execution.Members = cfg.selected
	f.mu.Unlock()
	origins := func(_ context.Context, name, repo string) (FleetOrigin, error) {
		origin := bindingOrigin(repo)
		origin.Authority.Name = name
		origin.Reports = cfg.reports
		if cfg.required != "" {
			origin.Required = func([]string) string { return cfg.required }
		}
		return origin, nil
	}
	f.executor.Origins = origins
	return &reopenFixture{
		f:        f,
		producer: ReviewedProducer{Physical: f.executor, Run: f.auth, Origins: origins},
		base:     base,
	}
}

func TestReviewedOutputsDerivedOnReopen(t *testing.T) {
	want := []fleettransport.ReviewedOutput{
		{Path: physicalReport, Required: true, Delivery: wire.Delivery_DELIVERY_RETURN, Private: "result.json", MaxBytes: 1024},
		{Path: "member.txt", Required: true, Delivery: wire.Delivery_DELIVERY_RETURN, Private: "members/check", MaxBytes: 1024},
	}
	for _, earlier := range []bool{false, true} {
		name := "coinciding-base"
		if earlier {
			name = "earlier-base"
		}
		t.Run(name, func(t *testing.T) {
			x := newOutputsFixture(t, defaultOutputsConfig(), earlier)
			reserved := x.reserved(t)
			got, err := x.producer.Reopen(t.Context(), reserved)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			if !slices.Equal(got.Outputs, want) {
				t.Fatalf("outputs = %+v, want %+v", got.Outputs, want)
			}
			if got.Source != x.base || got.Selector.Identity != reserved.Identity {
				t.Fatalf("reopened source %q identity %+v, want %q %+v", got.Source, got.Selector.Identity, x.base, reserved.Identity)
			}
			returned, err := mapReviewedReturn(got.Outputs, map[string][]byte{
				physicalReport: []byte(`{"ok":true}`),
				"member.txt":   []byte("member bytes"),
			})
			if err != nil {
				t.Fatalf("map reopened return: %v", err)
			}
			if string(returned.result) != `{"ok":true}` || string(returned.members["check"]) != "member bytes" ||
				len(returned.members) != 1 {
				t.Fatalf("mapped return = %q members %v", returned.result, returned.members)
			}
			// A returned file no approved output names is an integrity failure, even one the profile declares.
			if _, err := mapReviewedReturn(got.Outputs, map[string][]byte{
				physicalReport: []byte("{}"),
				"member.txt":   []byte("m"),
				"extra.txt":    []byte("x"),
			}); !errors.Is(err, proof.ErrIntegrity) {
				t.Fatalf("unapproved extra file: err=%v, want ErrIntegrity", err)
			}
			// A dump the profile declares is never a member, so it cannot come back under a member name.
			if _, err := mapReviewedReturn(got.Outputs, map[string][]byte{
				physicalReport:    []byte("{}"),
				"member.txt":      []byte("m"),
				"diagnostic.dump": []byte("d"),
			}); !errors.Is(err, proof.ErrIntegrity) {
				t.Fatalf("undeclared dump: err=%v, want ErrIntegrity", err)
			}
			// The approved member is required: a return that omits it is an integrity failure.
			if _, err := mapReviewedReturn(got.Outputs, map[string][]byte{physicalReport: []byte("{}")}); !errors.Is(err, proof.ErrIntegrity) {
				t.Fatalf("missing member: err=%v, want ErrIntegrity", err)
			}
		})
	}
}

// TestReviewedOutputsWithoutProfile reopens a reservation whose origin names no required profile. It approves nothing, so a
// managed return refuses rather than mapping any file.
func TestReviewedOutputsWithoutProfile(t *testing.T) {
	cfg := defaultOutputsConfig()
	cfg.required = ""
	x := newOutputsFixture(t, cfg, false)
	got, err := x.producer.Reopen(t.Context(), x.reserved(t))
	if err != nil {
		t.Fatalf("reopen without profile: %v", err)
	}
	if len(got.Outputs) != 0 {
		t.Fatalf("outputs without profile = %+v, want none", got.Outputs)
	}
	if _, err := mapReviewedReturn(got.Outputs, map[string][]byte{physicalReport: []byte("{}")}); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("return without approved outputs: err=%v, want ErrReviewedAuthority", err)
	}
}

func TestReviewedOutputsRefuseUnsupportedMappings(t *testing.T) {
	cases := map[string]func(*outputsConfig){
		"report-unmapped":     func(c *outputsConfig) { c.reports = map[string]string{} },
		"report-not-declared": func(c *outputsConfig) { c.reports = map[string]string{"check": "missing.json"} },
		"report-not-returned": func(c *outputsConfig) { c.ret = "deny" },
		"zero-ceiling":        func(c *outputsConfig) { c.maxBytes = 0 },
		"member-not-declared": func(c *outputsConfig) { c.members = nil },
		"member-two-artifacts": func(c *outputsConfig) {
			c.members[0].Artifacts = []string{"member.txt", "extra.txt"}
		},
		"member-artifact-undeclared": func(c *outputsConfig) { c.members[0].Artifacts = []string{"secret.txt"} },
		"member-name-nested":         func(c *outputsConfig) { c.members[0].ID, c.selected = "a/check", []string{"a/check"} },
		"member-selected-twice":      func(c *outputsConfig) { c.selected = []string{"check", "check"} },
		"check-file-unmapped":        func(c *outputsConfig) { c.files = []string{"extra.txt"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := defaultOutputsConfig()
			mutate(&cfg)
			x := newOutputsFixture(t, cfg, false)
			reserved := x.reserved(t)
			got, err := x.producer.Reopen(t.Context(), reserved)
			if err == nil {
				t.Fatalf("reopen authorized %+v, want refusal", got.Outputs)
			}
			if !errors.Is(err, ErrReviewedAuthority) {
				t.Fatalf("err=%v, want ErrReviewedAuthority", err)
			}
		})
	}
}
