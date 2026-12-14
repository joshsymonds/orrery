package enginehost

import (
	"context"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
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
