package interpret

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// Exact stored schema identities at 3a520c51f. Only these earlier assignments
// may take a commit from the return. Never infer the version from model output.
const (
	oldTaskSchema       = "9ec898241ac556bdd3b11257ad0d61449c679c6c54985ae71a658345b8f160e2"
	oldTakeMainSchema   = "f1bb50ddf2fcd9fa478391d4af63cf7f4ca89768501b2588b93d77bbb2944c23"
	oldIntegratorSchema = "33f2966b6d1c63e6b2675d8e128391cb26a75bb1d472b681e1cafc7c78a965b4"
)

func priorSchema(schema, digest string) bool {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(schema))) == digest
}

// stepGitHeadCheck records this receipt atomically with the result and
// StepLoop round. Never credit a previous correction or a later checkout.
func checkedHead(row store.StepRow) string {
	if row.End != releaseDone {
		return ""
	}
	return row.CheckedHead()
}

func mergeHead(ctx context.Context, host hostexec.Host, wt string) (string, error) {
	out, err := gitOutput(ctx, host, wt, "rev-parse", "--verify", "HEAD^{commit}")
	return strings.TrimSpace(out), err
}

// A step may wait for gate admission before recording. Repeat the clean
// checkout check, including untracked files, at that handoff.
func checkoutFailure(ctx context.Context, host hostexec.Host, wt, commit string) string {
	out, err := gitOutput(
		ctx,
		host,
		wt,
		"--no-optional-locks",
		"status",
		"--porcelain=v1",
		"-z",
		"--untracked-files=all",
	)
	if err != nil {
		return "cannot check the worktree: " + err.Error()
	}
	if out != "" {
		return "the worktree has uncommitted changes"
	}
	head, err := mergeHead(ctx, host, wt)
	if err != nil {
		return "cannot check HEAD: " + err.Error()
	}
	if head != commit || head == "" {
		return fmt.Sprintf("HEAD %s differs from checked HEAD %s", head, commit)
	}
	return ""
}

// Reconstruct the start from the running node and its persisted rounds.
// A pause prevents new work. It does not change an existing assignment.
func readoptMergeCheck(
	ctx context.Context, hosts hostexec.Hosts, flow store.EpicFlow, row store.StepRow,
) (func(context.Context, json.RawMessage) []string, error) {
	i := slices.IndexFunc(flow.Runs, func(run store.NodeRun) bool {
		return run.Path == row.Task && run.State == store.NodeRunning
	})
	dir := filepath.Dir(row.Workspace)
	if i < 0 || row.ReadOnly || filepath.Base(dir) != row.ID || filepath.Base(row.Workspace) != taskWorktree {
		return nil, mergeMismatch(row)
	}
	host, err := hosts.Host(flow.Epic.Host)
	if err != nil {
		return nil, fmt.Errorf("host of epic %s: %w", row.Epic, err)
	}
	run := flow.Runs[i]
	if row.Schema == TakeMainSchema {
		return readoptResolverCheck(ctx, host, flow.Epic.Repository, run, row)
	}
	rows := flowRows(flow)
	rows.Steps, rows.Epic.Paused, rows.Epic.Parked = nil, false, ""
	act := (kinds.Integrate{}).Decide(kinds.Node{Run: run}, rows)
	if run.Kind != kindIntegrate || act.Kind != kinds.ActTaskIntegrator || act.Items[0] != kinds.TaskStart ||
		act.IDs[0] != row.ID || act.Items[2] != row.Revision || act.Items[3] == "" {
		return nil, mergeMismatch(row)
	}
	merge := taskMerge(flow.Epic.Repository, dir, row.Revision, act.Items[3])
	merge.migrations = taskMigrationCheck(run.Result, row.Revision)
	merge.conflicts, err = taskConflicts(ctx, host, merge)
	if err != nil {
		return nil, err
	}
	return taskIntegratorCheck(ctx, host, merge)
}

func readoptResolverCheck(
	ctx context.Context, host hostexec.Host, repo string, run store.NodeRun, row store.StepRow,
) (func(context.Context, json.RawMessage) []string, error) {
	result, parseErr := kinds.ParseTakeMainResult(run.Result)
	if parseErr != nil || run.Kind != kindTakeMain || run.Revision != "" || result.Contained || result.Error != "" ||
		row.ID != kinds.TakeMainStepID(run) || row.Revision != result.Base || result.Origin == "" {
		return nil, mergeMismatch(row)
	}
	return resolverCheck(ctx, host, resolverMerge(repo, filepath.Dir(row.Workspace), result))
}

func mergeMismatch(row store.StepRow) error {
	return fmt.Errorf("step %s does not match the active merge of %s", row.ID, row.Task)
}

// Both merge offers retain the original wire spelling of other_changes.
func decodeMergeAnswer(raw []byte, answer, changes any) error {
	if err := json.Unmarshal(raw, answer); err != nil {
		return fmt.Errorf("the return is not a JSON object: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("read merge fields: %w", err)
	}
	if value, present := fields["other_changes"]; present {
		if err := json.Unmarshal(value, changes); err != nil {
			return fmt.Errorf("other_changes: %w", err)
		}
	}
	return nil
}
