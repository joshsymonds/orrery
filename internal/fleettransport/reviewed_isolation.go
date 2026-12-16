package fleettransport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedAttempt is the approved local occurrence one supervised reviewed
// launch runs. Result receives the reporter's stdout and is never public.
type reviewedAttempt struct {
	Binding    *ReviewedBinding
	Permission *ReviewedPermission
	Result     io.Writer
}

// boundedCapture keeps one private result and refuses anything beyond its limit.
type boundedCapture struct {
	limit int64
	data  []byte
}

// Write refuses to keep bytes past the limit. The copy loop then drains the pipe.
func (c *boundedCapture) Write(p []byte) (int, error) {
	if int64(len(c.data)+len(p)) > c.limit {
		return 0, errReturn
	}
	c.data = append(c.data, p...)
	return len(p), nil
}

// verifyReviewed checks, immediately before launch, the installed tool closure,
// the actual argv, the reviewed root, the attempt and the private bindings. Each
// fact is compared with the approved binding; nothing is repaired or inferred.
func verifyReviewed(fence *wire.Fence, installed Installed, env Environment, attempt reviewedAttempt) error {
	binding, permission := attempt.Binding, attempt.Permission
	if binding == nil || attempt.Result == nil {
		return ErrReviewed
	}
	if permission == nil {
		return ErrReviewedPermission
	}
	exchange, _, err := binding.Encoded()
	if err != nil {
		return err
	}
	manifest := installed.Workspace.Plan.Manifest
	if !proto.Equal(manifest.GetReviewed(), exchange) {
		return ErrReviewed
	}
	if !permission.Matches(binding) {
		return ErrReviewedPermission
	}
	if layoutErr := CheckReviewedInstall(installed, binding); layoutErr != nil {
		return layoutErr
	}
	if fence.GetRequestId() != binding.Request.RequestID || fence.GetAttemptId() != binding.Request.AttemptID {
		return ErrReviewedSubstitution
	}
	if !sameTool(env, manifest, binding.Tool) {
		return ErrReviewed
	}
	// The launched argv is exactly the authenticated message argv, never a superset.
	if !slices.Equal(manifest.GetArgv(), binding.Request.Message.GetArgv()) {
		return ErrReviewedSubstitution
	}
	return checkReviewedArgv(manifest.GetArgv())
}

// sameTool requires the installed closure and the manifest's pins to be the
// approved tool identity, not merely a measured tool of some other identity.
func sameTool(env Environment, manifest *wire.Manifest, tool ReviewedTool) bool {
	return env.ClosureSHA256 == tool.ClosureSHA256 &&
		manifest.GetTool().GetClosureSha256() == tool.ClosureSHA256 &&
		manifest.GetPins().GetToolEntry() == tool.Entry &&
		manifest.GetPins().GetLockSha256() == tool.LockSHA256
}

// checkReviewedArgv requires a bare program name, which resolves only through
// the read-only tool PATH. A path or relative name would resolve inside the
// writable reviewed tree, where the workload could substitute the reporter.
func checkReviewedArgv(argv []string) error {
	if len(argv) == 0 || argv[0] == "" || argv[0] == "." || argv[0] == ".." || strings.ContainsRune(argv[0], '/') {
		return ErrReviewed
	}
	return nil
}

// reviewedCommand returns the trusted typed invocation. It creates the one
// writable member directory the approved layout names, and that directory must
// be empty: a leftover file from another attempt is never returned as evidence.
func reviewedCommand(
	ctx context.Context,
	installed Installed,
	env Environment,
	fence *wire.Fence,
	attempt reviewedAttempt,
) (sandboxCommand, error) {
	if err := verifyReviewed(fence, installed, env, attempt); err != nil {
		return sandboxCommand{}, err
	}
	members := filepath.Join(installed.Reports, installed.Reviewed.Members)
	if err := os.Mkdir(members, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return sandboxCommand{}, errIsolation
	}
	if !physicalDirectory(members) {
		return sandboxCommand{}, errIsolation
	}
	entries, err := os.ReadDir(members)
	if err != nil || len(entries) != 0 {
		return sandboxCommand{}, errIsolation
	}
	return isolatedCommand(ctx, installed, env)
}

// collectReviewed reads the approved members as exact bytes and returns the
// result from the private sink. Each file is bounded by its own limit and the
// manifest's aggregate. Symlinks, hard links, undeclared entries, dump-shaped
// content and secrets are refused, never rewritten.
func collectReviewed(
	installed Installed,
	binding *ReviewedBinding,
	result []byte,
	secrets [][]byte,
) (map[string][]byte, error) {
	if binding == nil || CheckReviewedInstall(installed, binding) != nil {
		return nil, errReturn
	}
	layout := *installed.Reviewed
	members, err := outputRoot(filepath.Join(layout.Root, layout.Members), false)
	if err != nil {
		return nil, err
	}
	defer members.Close()
	remaining := installed.Workspace.Plan.Manifest.GetOutputs().GetMaxBytes()
	declared := make(map[string]bool)
	files := make(map[string][]byte, len(binding.Outputs))
	for _, out := range binding.Outputs {
		data, present, readErr := readReviewedOutput(members, layout, out, result)
		if readErr != nil {
			return nil, readErr
		}
		if out.Private != layout.Result {
			declared[strings.TrimPrefix(out.Private, layout.Members+"/")] = true
		}
		if !present {
			continue
		}
		if int64(len(data)) > remaining || dumpContent(data) || containsAny(data, secrets) {
			return nil, errReturn
		}
		remaining -= int64(len(data))
		files[out.Path] = data
	}
	names, err := members.Readdirnames(-1)
	if err != nil {
		return nil, errReturn
	}
	for _, name := range names {
		if !declared[name] {
			return nil, errReturn
		}
	}
	return files, nil
}

// readReviewedOutput returns one approved output's exact bytes. An optional
// member that is absent is reported as not present; anything unreadable, or
// over its own limit, is refused.
func readReviewedOutput(
	members outputDir,
	layout ReviewedLayout,
	out ReviewedOutput,
	result []byte,
) ([]byte, bool, error) {
	if out.Private == layout.Result {
		if int64(len(result)) > out.MaxBytes {
			return nil, false, errReturn
		}
		return result, true, nil
	}
	name := strings.TrimPrefix(out.Private, layout.Members+"/")
	data, err := members.read(name, out.MaxBytes)
	if errors.Is(err, fs.ErrNotExist) && !out.Required {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errReturn
	}
	return data, true, nil
}

func containsAny(data []byte, secrets [][]byte) bool {
	return slices.ContainsFunc(secrets, func(secret []byte) bool {
		return len(secret) != 0 && bytes.Contains(data, secret)
	})
}
