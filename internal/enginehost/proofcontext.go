package enginehost

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProofProject reads only the host and anchors resolved by the authorized store transaction.
func (s *proofService) ProofProject(
	ctx context.Context,
	epic store.ChangeRow,
	head *v1.ProofsGetResponse_Identity,
	section string,
) ([]*v1.ProofsGetResponse_Entry, error) {
	hosts := s.hosts
	if hosts == nil {
		hosts = hostexec.LocalHosts()
	}
	host, err := hosts.Host(epic.Host)
	if err != nil {
		return nil, proof.ErrUnavailable
	}
	for _, rev := range []string{epic.Base, epic.StoredBase, head.Candidate} {
		if _, err = hex.DecodeString(rev); err != nil || len(rev) != 40 && len(rev) != 64 {
			return nil, proof.ErrStale
		}
	}
	if section == "gates" {
		return proofGates(ctx, host, epic)
	}
	return proofDiffs(ctx, host, epic, head)
}

func proofGates(ctx context.Context, host hostexec.Host, epic store.ChangeRow) ([]*v1.ProofsGetResponse_Entry, error) {
	out := make([]*v1.ProofsGetResponse_Entry, 0, len(epic.DoneGates))
	for _, name := range epic.DoneGates {
		gate, resolveErr := proofGate(ctx, host, epic, name)
		def := &v1.ProofsGetResponse_Gate{Name: name, Version: epic.Base}
		entry := &v1.ProofsGetResponse_Entry{Fact: &v1.ProofsGetResponse_Entry_Gate{Gate: def}}
		if resolveErr != nil {
			entry.Availability = v1.ProofRecord_OUTCOME_UNAVAILABLE
			entry.Reason = resolveErr.Error()
		} else {
			data, encodeErr := json.Marshal(gate)
			if encodeErr != nil {
				return nil, fmt.Errorf("encode gate: %w", encodeErr)
			}
			def.Declaration = &v1.ProofRecord_Declaration{
				EffectiveJson: string(data),
				Authority:     "epic gates and project at original base",
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

func proofDiffs(
	ctx context.Context,
	host hostexec.Host,
	epic store.ChangeRow,
	head *v1.ProofsGetResponse_Identity,
) ([]*v1.ProofsGetResponse_Entry, error) {
	out := make([]*v1.ProofsGetResponse_Entry, 0, 2)
	git := func(args ...string) (string, error) {
		data, gitErr := host.Git(
			ctx,
			hostexec.GitCall{Dir: epic.Repository, Args: args, Env: []string{"GIT_NO_REPLACE_OBJECTS=1"}},
		)
		if gitErr != nil {
			return "", proof.ErrUnavailable
		}
		return string(data), nil
	}
	tree, err := git("rev-parse", "--verify", head.Candidate+"^{tree}")
	if err != nil {
		return nil, err
	}
	head.Tree = strings.TrimSpace(tree)
	for i, base := range []string{epic.Base, epic.StoredBase} {
		diff, diffErr := git("diff", "--no-ext-diff", "--no-textconv", "--binary", base, head.Candidate, "--")
		if diffErr != nil {
			return nil, diffErr
		}
		paths, pathErr := git("diff", "--name-only", "-z", base, head.Candidate, "--")
		if pathErr != nil {
			return nil, pathErr
		}
		comparison := &v1.ProofsGetResponse_Comparison{Base: base, Head: head, Diff: &diff}
		if paths != "" {
			comparison.Paths = strings.Split(strings.TrimSuffix(paths, "\x00"), "\x00")
		}
		entry := new(v1.ProofsGetResponse_Entry)
		if i == 0 {
			entry.Fact = &v1.ProofsGetResponse_Entry_OriginalBase{OriginalBase: comparison}
		} else {
			entry.Fact = &v1.ProofsGetResponse_Entry_StoredBase{StoredBase: comparison}
		}
		out = append(out, entry)
	}
	return out, nil
}

func proofGate(ctx context.Context, host hostexec.Host, epic store.ChangeRow, name string) (any, error) {
	for _, gate := range epic.Gates {
		if gate.Name == name {
			return gate, nil
		}
	}
	resolved, err := gates.ResolveAtBase(ctx, host, name, nil, epic.Repository, epic.Base)
	if err != nil {
		return nil, fmt.Errorf("resolve gate: %w", err)
	}
	return resolved.Gate, nil
}
