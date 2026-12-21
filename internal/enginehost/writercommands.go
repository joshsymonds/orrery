package enginehost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

const unknownCommandSource = "unknown"

// Sample the caller's checkout after admission. A remote runner may copy it
// later. This best-effort observation is never a proof or an execution key.
func (c *CommandRuns) launchSource(ctx context.Context, run store.CommandRun) string {
	if run.Repository == "" || run.Caller == "" {
		return ""
	}
	host, err := c.cfg.Hosts.Host(run.Host)
	if err != nil {
		return ""
	}
	step, err := c.cfg.Store.Step(ctx, run.Caller)
	if err == nil && step.Role == "implementer" {
		return commandSource(ctx, host, run.Repository)
	}
	// Avoid reading arbitrary untracked files from a conversation's checkout.
	head, err := stepGitResolve(ctx, host, run.Repository, "HEAD")
	if err != nil {
		return ""
	}
	status, err := host.Git(ctx, hostexec.GitCall{Dir: run.Repository, Args: []string{
		gitNoOptionalLocks, gitStatusCommand, "--porcelain=v1", "--untracked-files=normal", "-z",
	}})
	if err != nil {
		return "source HEAD=" + head + " dirty=unknown"
	}
	return fmt.Sprintf("source HEAD=%s dirty=%t", head, len(status) > 0)
}

func commandSource(ctx context.Context, host hostexec.Host, root string) string {
	head, err := stepGitResolve(ctx, host, root, "HEAD")
	if err != nil {
		return ""
	}
	diff, err := host.Git(ctx, hostexec.GitCall{Dir: root, Args: []string{
		gitNoOptionalLocks, "diff", "--no-ext-diff", "--no-textconv", "--binary", head, "--",
	}})
	if err != nil {
		return ""
	}
	names, err := host.Git(ctx, hostexec.GitCall{Dir: root, Args: []string{
		"ls-files", "--others", "--exclude-standard", "-z",
	}})
	if err != nil {
		return ""
	}
	sum := sha256.New()
	sum.Write(sha256Digest(diff))
	sum.Write(sha256Digest(names))
	for name := range bytes.SplitSeq(names, []byte{0}) {
		if len(name) == 0 {
			continue
		}
		data, readErr := host.ReadRooted(ctx, root, string(name))
		if readErr != nil {
			return ""
		}
		sum.Write(sha256Digest(data))
	}
	return fmt.Sprintf("source HEAD=%s changes=%x", head, sum.Sum(nil))
}

func sha256Digest(data []byte) []byte {
	digest := sha256.Sum256(data)
	return digest[:]
}

func writerMetrics(
	ctx context.Context,
	st *store.Store,
	scope SignalScope,
	query *v1.CommandMetricsRequest,
) (*v1.CommandMetricsResponse, error) {
	if scope.Role != "implementer" && scope.Role != "orchestrator" {
		return nil, signalDenied()
	}
	if query.GetPage() != nil || query.GetRequest() != "" || query.GetGrant() != "" || query.GetProject() != "" ||
		len(query.GetArgv()) > 0 {
		return nil, signalInvalid()
	}
	rows, err := st.WriterCommands(ctx, scope.Session, commandCountOf(query.GetCount()))
	if err != nil {
		return nil, fmt.Errorf("writer history: %w", err)
	}
	out := &v1.CommandMetricsResponse{}
	for _, row := range rows {
		out.Details = append(out.Details, writerDetail(row))
	}
	return out, nil
}

func writerDetail(run store.CommandRun) *v1.SignalDetail {
	state := run.State
	if state == store.CommandEnded {
		state = run.End.State
		if state == commandExited {
			state = fmt.Sprintf("exit %d", run.End.Exit)
		}
	}
	stamp := run.SourceStamp
	if stamp == "" {
		stamp = unknownCommandSource
	}
	text := state + " queued=" + run.Created.UTC().Format(time.RFC3339)
	if !run.Launched.IsZero() {
		text += " launch=" + run.Launched.UTC().Format(time.RFC3339) + " machine=" + safeText(run.Machine)
	}
	if !run.End.Ended.IsZero() {
		text += " ended=" + run.End.Ended.UTC().Format(time.RFC3339)
	}
	args := strings.Join(safeArgv(run.Argv), " ")
	return &v1.SignalDetail{
		Kind:   "writer",
		Key:    commandRunID(run.ID),
		Source: stamp,
		Text:   fmt.Sprintf("%s %.240s", text, args),
	}
}

const gitStatusCommand = "status"
