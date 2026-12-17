package enginehost

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/proof"
)

// reattachStore is the durable store a placement is bound into. It keeps the last placement it accepted and counts the binds.
type reattachStore struct {
	ProofCheckStore
	saved ProofPlacement
	binds int
}

func (s *reattachStore) BindProofCheck(_ context.Context, _ proof.Fence, _, next ProofPlacement) error {
	s.binds++
	s.saved = next
	return nil
}

// reattachCheck is a physical check resolved from a saved checkpoint, as ProofPhysical.resolve leaves it: the checkpoint is
// its saved placement, and exchangeDir is the exchange directory the reattach runs under.
func reattachCheck(durable ProofCheckStore, saved ProofPlacement, exchangeDir string) *physicalCheck {
	check := checkpointCheck(durable)
	check.capture.hostName = "origin"
	check.saved = saved
	check.exchangeDir = exchangeDir
	return check
}

// TestProofPhysicalReattachPlacement rechecks a reattach's placement against the checkpoint it resumes. The launch and the
// exchange directory of a reattach are the ones saved; a relaunch that would change either is refused before it is bound,
// and the saved checkpoint stays as it was.
func TestProofPhysicalReattachPlacement(t *testing.T) {
	held := grants.Grant{ID: "grant-0", Members: []grants.Member{{Host: "origin", Pool: "pool", Name: "member"}}}
	plan := gatePlan{program: "/bin/gate"}
	argv := []string{"/bin/check", "member"}

	durable := &reattachStore{}
	if err := reattachCheck(durable, ProofPlacement{}, "/exchange/one").bind(
		t.Context(), held, nil, plan, gateRun{Argv: argv}, nil,
	); err != nil {
		t.Fatalf("first placement: %v", err)
	}
	saved := durable.saved
	if saved.Launch == "" || saved.ExchangeDir != "/exchange/one" || durable.binds != 1 {
		t.Fatalf("first placement saved launch=%q exchange=%q binds=%d", saved.Launch, saved.ExchangeDir, durable.binds)
	}

	t.Run("same-launch-and-exchange-preserved", func(t *testing.T) {
		if err := reattachCheck(durable, saved, "/exchange/one").bind(
			t.Context(), held, nil, plan, gateRun{Argv: argv}, nil,
		); err != nil {
			t.Fatalf("reattach with the saved launch: %v", err)
		}
		if durable.saved.Launch != saved.Launch || durable.saved.ExchangeDir != saved.ExchangeDir {
			t.Fatalf("reattach changed saved launch=%q exchange=%q, want launch=%q exchange=%q",
				durable.saved.Launch, durable.saved.ExchangeDir, saved.Launch, saved.ExchangeDir)
		}
	})

	binds := durable.binds
	refused := []struct {
		name  string
		check *physicalCheck
		plan  gatePlan
		argv  []string
	}{
		{
			"changed-launch-program",
			reattachCheck(durable, saved, "/exchange/one"),
			gatePlan{program: "/bin/other"},
			argv,
		},
		{"changed-launch-argv", reattachCheck(durable, saved, "/exchange/one"), plan, []string{"/bin/check", "other"}},
		{"moved-exchange-dir", reattachCheck(durable, saved, "/exchange/two"), plan, argv},
		{"dropped-exchange-dir", reattachCheck(durable, saved, ""), plan, argv},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.check.bind(t.Context(), held, nil, tc.plan, gateRun{Argv: tc.argv}, nil)
			if !errors.Is(err, proof.ErrStale) {
				t.Fatalf("reattach err = %v, want %v", err, proof.ErrStale)
			}
			if durable.binds != binds || durable.saved.Launch != saved.Launch ||
				durable.saved.ExchangeDir != saved.ExchangeDir {
				t.Fatalf("refused reattach rebound the checkpoint: binds=%d launch=%q exchange=%q",
					durable.binds, durable.saved.Launch, durable.saved.ExchangeDir)
			}
		})
	}
}
