package store

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

func TestDeliveryRetainedPolicyJudgment(t *testing.T) {
	t.Parallel()
	t.Run("restart", func(t *testing.T) {
		t.Parallel()
		original := proofFixture(t)
		installDeliveryPin(t, original, "example/two", "declaration")
		prior := readProofs(t, original, proofRecord())
		var path string
		if err := original.read.QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").
			Scan(&path); err != nil {
			t.Fatal(err)
		}
		if err := original.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := Open(t.Context(), path, noSync())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if closeErr := reopened.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		})
		current := readProofs(t, reopened, proofRecord())
		if current.Snapshot != prior.Snapshot {
			t.Fatal("restart lost authority")
		}
		if err = judgeProof(t.Context(), reopened, proofDecision(prior), current); err != nil {
			t.Fatal(err)
		}
		if got := readProofs(
			t,
			reopened,
			proofRecord(),
		); got.State != deliveryFulfilled ||
			got.Snapshot != prior.Snapshot {
			t.Fatalf("missing decision %v", got)
		}
		t.Logf("reopened, judged and read snapshot %s", current.Snapshot)
	})
	t.Run("citation_controls", func(t *testing.T) {
		t.Parallel()
		s := proofFixture(t)
		installDeliveryPin(t, s, "example/one", "declaration")
		current := readProofs(t, s, proofRecord())
		req := proofDecision(current)
		req.Snapshot = "stale"
		if err := judgeProof(t.Context(), s, req, current); err == nil {
			t.Fatal("accepted stale snapshot")
		} else {
			t.Log(err)
		}
		for _, runs := range [][]string{{"one"}, {"both"}, {"one", "both", "both"}, {"outdated", "both"}, {"one", "foreign"}} {
			req = proofDecision(current)
			req.Verdicts[1].Runs = runs
			if err := judgeProof(t.Context(), s, req, current); err == nil {
				t.Fatalf("accepted %v", runs)
			} else {
				t.Log(err)
			}
		}
		if len(rowsOf(t, s.db.DB, "delivery_judgments")) != 0 {
			t.Fatal("rejected citations persisted")
		}
	})
	for _, tc := range []struct {
		name, owner, contributor string
		want                     bool
	}{
		{"retained", "", "declaration", true},
		{"no_fulfillment", "task", "declaration", true},
		{"unpinned", "", "", true},
		{"mixed", "fulfillment", "declaration", false},
		{"staged_contributor", "", "fulfillment", false},
		{"fully_staged", "fulfillment", "fulfillment", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := proofFixture(t)
			for id, stage := range map[string]string{"example/one": tc.owner, "example/two": tc.contributor} {
				if stage == "" {
					continue
				}
				installDeliveryPin(t, s, id, stage)
			}
			current := readProofs(t, s, proofRecord())
			for _, id := range []string{"one", "both"} {
				if p := findDeliveryProof(t, current.Requirements[0], id); !p.Applicable || p.Verdict != "holds" {
					t.Fatalf("%s invalid: %+v", id, p)
				}
			}
			err := judgeProof(t.Context(), s, proofDecision(current), current)
			if err != nil && !strings.Contains(err.Error(), "cite current supporting evidence") {
				t.Fatal(err)
			}
			if (err == nil) != tc.want {
				t.Fatalf("legacy citations want acceptance %v, got %v", tc.want, err)
			}
			t.Logf("snapshot %s, retained citations accepted=%t, error=%v", current.Snapshot, err == nil, err)
		})
	}
}

func installDeliveryPin(t *testing.T, s *Store, id, stage string) {
	t.Helper()
	pin, err := proof.Resolve(
		t.Context(),
		storedProofSource{},
		proof.ResolveRequest{Repository: "/test", Host: "fixture", Base: strings.Repeat("b", 40), Authority: "fixture"},
	)
	if err != nil {
		t.Fatal(err)
	}
	stored := executionPin{Pin: *pin}
	if stage != "declaration" {
		stored.Stages, err = proof.PinStages(
			pin,
			"stage-object",
			[]byte("version=1\n[[bindings]]\nstage='"+stage+"'\nscope={required=true,phases=['green']}\n"),
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	blob, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	proofExec(
		t,
		s,
		"INSERT INTO proof_pins(change_id,version,git_object,sha256,pin_json) VALUES ($1,$2,$3,$4,$5)",
		id,
		pin.Version,
		pin.GitObject,
		pin.SHA256,
		blob,
	)
}
