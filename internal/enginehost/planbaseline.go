package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

// The project opts in to one historical measurement at the common base,
// including the actual route chosen by Warden. This is never a proof claim.
// Resolve before taking the drive mutex, without reading a mutable checkout.
func (n *NodeChecks) baseline(ctx context.Context, c store.NodeCheck) (string, string) {
	if !c.MeasureBase || c.Path != "cost" || c.OnController || c.Step != "" || c.Gate == "" || c.NotRun != "" {
		return "", ""
	}
	row, err := n.store.Epic(ctx, c.Epic)
	if err != nil || !baselineIdentity(row, c) {
		return "", "private: missing base or gate identity"
	}
	if row.ProofPin != nil && row.ProofPin.Overrides != nil {
		return "", "private: proof overrides"
	}
	host, err := n.hosts.Host(row.Host)
	if err != nil {
		return "", "private: host unavailable"
	}
	resolved, err := gates.ResolveAtBase(ctx, host, c.Gate, nil, row.Repository, row.Base)
	return n.projectBaseline(row, c, resolved.Gate, err)
}

func baselineIdentity(row store.ChangeRow, c store.NodeCheck) bool {
	return row.Host != "" && row.Base != "" && row.Base == c.Revision && row.Repository != "" &&
		len(row.DoneGates) > 0 && row.DoneGates[0] == c.Gate
}

func (n *NodeChecks) projectBaseline(
	row store.ChangeRow,
	c store.NodeCheck,
	gate gates.Gate,
	err error,
) (string, string) {
	if err != nil || !gate.PlanBaseline || gate.Always {
		return "", ""
	}
	if !slices.Equal(gate.Argv, c.Argv) || int64(gate.Limit/time.Second) != c.Limit {
		return "", "private: command or limit differs"
	}
	for _, g := range row.Gates {
		if g.Name == c.Gate {
			return "", "private: independent gate"
		}
	}
	needs := c.Needs
	if len(needs) == 0 {
		needs = []store.EpicGateNeed{{Pool: gates.DefaultPool, Count: 1}}
	}
	if !slices.EqualFunc(needs, gate.Needs, func(a store.EpicGateNeed, b gates.Need) bool {
		return a.Pool == b.Pool && a.Count == int64(b.Count)
	}) {
		return "", "private: gate needs differ"
	}
	return n.baselineKey(row, c)
}

// The commit pins project routes, toolchain declarations, reports and
// starting requirements. Include Change-local gate definitions as well.
// Keep only a digest of the launch environment in the durable identity.
func (n *NodeChecks) baselineKey(row store.ChangeRow, c store.NodeCheck) (string, string) {
	var declaration, policy string
	if row.ProofPin != nil {
		declaration = row.ProofPin.SHA256
	}
	if row.ProofStages != nil {
		policy = row.ProofStages.SHA256
	}
	data, err := json.Marshal(
		[]any{"cost-v1", row.Repository, row.Host, row.Base, row.Gates, c.Gate, c.Argv, c.Limit, c.Needs,
			declaration, policy, remoteOnly(row), n.build, n.environ, FleetRuled(n.pools)},
	)
	if err != nil {
		return "", "private: unmeasured environment"
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), "plan baseline"
}
