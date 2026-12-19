package enginehost

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const proofBlobKind = "blob"

type proofReader struct{ hosts hostexec.Hosts }

// ReadProofBlob uses literal tree paths and an object id, never a revision supplied by the file.
func (reader proofReader) ReadProofBlob(
	ctx context.Context,
	repository, host, commit, path string,
) (string, []byte, bool, error) {
	execution, err := resolveHost(reader.hosts, host)
	if err != nil {
		return "", nil, false, err
	}
	entry, err := stepGit(
		ctx,
		execution,
		repository,
		"--no-replace-objects",
		"--literal-pathspecs",
		"ls-tree",
		"--full-tree",
		commit,
		"--",
		path,
	)
	if err != nil || entry == "" {
		return "", nil, false, err
	}
	meta, _, _ := strings.Cut(entry, "\t")
	mode, rest, _ := strings.Cut(meta, " ")
	kind, object, _ := strings.Cut(rest, " ")
	if (mode != gitModeFile && mode != gitModeExecutable) || kind != proofBlobKind || object == "" {
		return "", nil, false, fmt.Errorf("%s is not a regular file (mode %s)", path, mode)
	}
	data, err := execution.Git(
		ctx,
		hostexec.GitCall{Dir: repository, Args: []string{"--no-replace-objects", "cat-file", proofBlobKind, object}},
	)
	if err != nil {
		return "", nil, false, fmt.Errorf("read blob %s: %w", object, err)
	}
	return object, data, true, nil
}

func pinOverrides(pin *proof.Pin) *proof.Overrides {
	if pin == nil {
		return nil
	}
	return pin.Overrides
}

// ProjectStages checks that the installed lifecycle service supports each reviewed
// stage, gate and required control before any execution is committed.
type ProjectStages interface {
	proof.StageService
	CheckStagePolicy(context.Context, proof.StagePolicy) error
	CheckDeliveryPolicy(store.ChangeRow) error
}

func (s *epicService) resolveStages(ctx context.Context, row store.ChangeRow) (*proof.StagePin, error) {
	object, data, found, err := (proofReader{hosts: s.hosts}).ReadProofBlob(
		ctx,
		row.Repository,
		row.Host,
		row.Base,
		proof.StagePolicyPath,
	)
	if err != nil {
		return nil, err
	}
	if !found {
		var absent *proof.StagePin
		return absent, nil
	}
	pin, err := proof.PinStages(row.ProofPin, object, data)
	if err != nil {
		return nil, fmt.Errorf("pin stages: %w", err)
	}
	policy, err := pin.Policy(row.ProofPin)
	if err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	for _, binding := range policy.Bindings {
		if len(binding.Checks) == 0 {
			continue
		}
		host, hostErr := resolveHost(s.hosts, row.Host)
		if hostErr != nil {
			return nil, hostErr
		}
		if gateErr := ValidateProjectChecks(ctx, host, row.Repository, row.Base, binding.Checks); gateErr != nil {
			return nil, gateErr
		}
	}
	if s.stages == nil {
		return nil, proof.ErrUnavailable
	}
	if err = s.stages.CheckStagePolicy(ctx, policy); err != nil {
		return nil, fmt.Errorf("installed services: %w", err)
	}
	return pin, nil
}

// ReadStagePolicy uses the same host and regular-file checks as declaration preparation.
func ReadStagePolicy(ctx context.Context, hosts hostexec.Hosts, pin *proof.Pin) ([]byte, bool, error) {
	_, data, found, err := (proofReader{hosts: hosts}).ReadProofBlob(
		ctx,
		pin.Repository,
		pin.Host,
		pin.Base,
		proof.StagePolicyPath,
	)
	return data, found, err
}

// ValidateProjectChecks verifies the command, deadline and resource policy
// at the reviewed Git revision before accepting its phase as the gate.
func ValidateProjectChecks(
	ctx context.Context,
	host hostexec.Host,
	repo, base string,
	checks []proof.BoundCheck,
) error {
	for _, check := range checks {
		resolved, resolveErr := gates.ResolveAtBase(ctx, host, check.Name, nil, repo, base)
		if resolveErr != nil {
			return fmt.Errorf("composition check %s: %w", check.Name, resolveErr)
		}
		if !implementsCheck(resolved.Gate, check) {
			return fmt.Errorf(
				"%w: reviewed phase %s no longer implements project check %s",
				proof.ErrStale,
				check.Phase,
				check.Name,
			)
		}
	}
	return nil
}

func implementsCheck(g gates.Gate, c proof.BoundCheck) bool {
	return g.Name == c.Name && g.Agent == "" && len(g.Assertions) == 0 && !g.Always && slices.Equal(g.Argv, c.Argv) &&
		int64(
			g.Limit/time.Second,
		) == c.Limit && g.Starting == (gates.Requirement{}) && slices.Equal(g.Needs, []gates.Need{{Pool: gates.DefaultPool, Count: 1}})
}
