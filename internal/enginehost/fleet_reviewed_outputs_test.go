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
	// reviewed is the installed release's mapping for the required profile. Nil means the release declares no reviewed roles.
	reviewed []fleettransport.ReviewedOutput
	selected []string // the ledger's selected members
	files    []string // files the check itself keeps
}

// defaultReviewed is the reviewed layout the installed release maps for a two-member profile with six artifacts: one result,
// four member artifacts returned to the reviewer, and one diagnostic that stays local. Member artifacts carry their base name
// as their private name, as the release writes them, so the names are unique. The result is physicalReport because the shared
// physical fixture declares that report on every check; a reportless recipe declares none and skips that consistency check.
func defaultReviewed(maxBytes int64) []fleettransport.ReviewedOutput {
	return []fleettransport.ReviewedOutput{
		{
			Path:     physicalReport,
			Required: true,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "result.json",
			MaxBytes: maxBytes,
		},
		{
			Path:     "alpha/one.txt",
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "members/one.txt",
			MaxBytes: maxBytes,
		},
		{
			Path:     "alpha/two.txt",
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "members/two.txt",
			MaxBytes: maxBytes,
		},
		{
			Path:     "beta/three.txt",
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "members/three.txt",
			MaxBytes: maxBytes,
		},
		{
			Path:     "beta/four.txt",
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "members/four.txt",
			MaxBytes: maxBytes,
		},
		{
			Path:     "diagnostic/run.dump",
			Delivery: wire.Delivery_DELIVERY_LOCAL,
			Private:  "members/run.dump",
			MaxBytes: maxBytes,
		},
	}
}

func defaultOutputsConfig() outputsConfig {
	paths := []string{
		physicalReport,
		"alpha/one.txt",
		"alpha/two.txt",
		"beta/three.txt",
		"beta/four.txt",
		"diagnostic/run.dump",
	}
	return outputsConfig{
		paths:    paths,
		ret:      "return",
		maxBytes: 1024,
		required: "check",
		reviewed: defaultReviewed(1024),
		selected: []string{"alpha", "beta"},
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
		Files: cfg.files,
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
		if cfg.required != "" {
			origin.Required = func([]string) string { return cfg.required }
			origin.ReviewedOutputs = map[string][]fleettransport.ReviewedOutput{cfg.required: cfg.reviewed}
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

// returnedFiles is the realistic return of the default layout: the result and each member artifact, never the diagnostic.
func returnedFiles() map[string][]byte {
	return map[string][]byte{
		physicalReport:   []byte(`{"ok":true}`),
		"alpha/one.txt":  []byte("one"),
		"alpha/two.txt":  []byte("two"),
		"beta/three.txt": []byte("three"),
		"beta/four.txt":  []byte("four"),
	}
}

func TestReviewedOutputsDerivedOnReopen(t *testing.T) {
	want := defaultReviewed(1024)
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
				t.Fatalf(
					"reopened source %q identity %+v, want %q %+v",
					got.Source,
					got.Selector.Identity,
					x.base,
					reserved.Identity,
				)
			}
			returned, err := mapReviewedReturn(got.Outputs, returnedFiles())
			if err != nil {
				t.Fatalf("map reopened return: %v", err)
			}
			if string(returned.result) != `{"ok":true}` || len(returned.members) != 4 ||
				string(returned.members["one.txt"]) != "one" || string(returned.members["four.txt"]) != "four" {
				t.Fatalf("mapped return = %q members %v", returned.result, returned.members)
			}
			// The diagnostic is declared but local: a return that carries it is an integrity failure.
			withDiagnostic := returnedFiles()
			withDiagnostic["diagnostic/run.dump"] = []byte("d")
			if _, err := mapReviewedReturn(got.Outputs, withDiagnostic); !errors.Is(err, proof.ErrIntegrity) {
				t.Fatalf("returned diagnostic: err=%v, want ErrIntegrity", err)
			}
			// A returned file no approved output names is an integrity failure, even one the profile declares.
			withExtra := returnedFiles()
			withExtra["extra.txt"] = []byte("x")
			if _, err := mapReviewedReturn(got.Outputs, withExtra); !errors.Is(err, proof.ErrIntegrity) {
				t.Fatalf("unapproved extra file: err=%v, want ErrIntegrity", err)
			}
			// The result is required: a return that omits it is an integrity failure.
			withoutReport := returnedFiles()
			delete(withoutReport, physicalReport)
			if _, err := mapReviewedReturn(got.Outputs, withoutReport); !errors.Is(err, proof.ErrIntegrity) {
				t.Fatalf("missing report: err=%v, want ErrIntegrity", err)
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
	if _, err := mapReviewedReturn(
		got.Outputs,
		map[string][]byte{physicalReport: []byte("{}")},
	); !errors.Is(
		err,
		ErrReviewedAuthority,
	) {
		t.Fatalf("return without approved outputs: err=%v, want ErrReviewedAuthority", err)
	}
}

func TestReviewedOutputsRefuseUnsupportedMappings(t *testing.T) {
	cases := map[string]func(*outputsConfig){
		// The release declares no reviewed mapping for the authenticated profile.
		"mapping-absent": func(c *outputsConfig) { c.reviewed = nil },
		// The result is missing, so the layout has no report role.
		"report-missing": func(c *outputsConfig) { c.reviewed = c.reviewed[1:] },
		// A member private name takes the result's place, so no output is the result.
		"report-substituted": func(c *outputsConfig) { c.reviewed[0].Private = "members/one.txt" },
		// The result is not returned to the reviewer.
		"report-local": func(c *outputsConfig) { c.reviewed[0].Delivery = wire.Delivery_DELIVERY_LOCAL },
		// The diagnostic is returned, so it is a member rather than the local diagnostic.
		"diagnostic-returned": func(c *outputsConfig) { c.reviewed[5].Delivery = wire.Delivery_DELIVERY_RETURN },
		// Two outputs share one private name, so one return file could map to two roles.
		"private-duplicate": func(c *outputsConfig) { c.reviewed[2].Private = "members/one.txt" },
		// A member private name nests beneath the members directory.
		"member-name-nested": func(c *outputsConfig) { c.reviewed[1].Private = "members/a/one.txt" },
		// The result is not the profile's declared report.
		"report-not-declared": func(c *outputsConfig) { c.paths = c.paths[1:] },
		// The profile does not return its outputs, so nothing can be approved for return.
		"report-not-returned": func(c *outputsConfig) { c.ret = "deny" },
		"zero-ceiling": func(c *outputsConfig) {
			c.maxBytes = 0
			c.reviewed = defaultReviewed(0)
		},
		// The release's limit differs from the pinned declaration's limit.
		"limit-differs": func(c *outputsConfig) { c.reviewed = defaultReviewed(2048) },
		// A member artifact the profile does not declare.
		"member-undeclared":      func(c *outputsConfig) { c.paths = slicesWithout(c.paths, "beta/four.txt") },
		"member-selected-twice":  func(c *outputsConfig) { c.selected = []string{"alpha", "alpha"} },
		"member-selected-nested": func(c *outputsConfig) { c.selected = []string{"a/alpha", "beta"} },
		// A file the check keeps that no approved output names.
		"check-file-unmapped": func(c *outputsConfig) { c.files = []string{"extra.txt"} },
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

// slicesWithout returns a copy of items without name.
func slicesWithout(items []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(items), func(item string) bool { return item == name })
}
