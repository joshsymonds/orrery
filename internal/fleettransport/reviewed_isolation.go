package fleettransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/reviewedrecords"
)

const (
	// reviewedMount is the approved source the reporter runs in. It is read-only.
	reviewedMount = "/reviewed"
	// reviewedReports is the member directory alone, never the whole reports tree.
	reviewedReports = "/reports/members"
)

// reviewedAttempt is the approved local occurrence one supervised reviewed
// launch runs. Result receives the reporter's stdout and is never public.
type reviewedAttempt struct {
	Binding    *ReviewedBinding
	Permission *ReviewedPermission
	Result     io.Writer // supervisor-owned durable sink, never public progress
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
	if installed.ReviewerRoot == "" {
		return sandboxCommand{}, errIsolation
	}
	tree := filepath.Join(installed.ReviewerRoot, reviewedTree)
	if err := verifyReviewedTree(tree, attempt.Binding.Source.Files); err != nil {
		return sandboxCommand{}, err
	}
	stdin, err := reviewedStdin(attempt.Binding.Request.Recipe)
	if err != nil {
		return sandboxCommand{}, err
	}
	members := filepath.Join(installed.Reports, installed.Reviewed.Members)
	if mkErr := os.Mkdir(members, 0o700); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
		return sandboxCommand{}, errIsolation
	}
	if !physicalDirectory(members) {
		return sandboxCommand{}, errIsolation
	}
	entries, err := os.ReadDir(members)
	if err != nil || len(entries) != 0 {
		return sandboxCommand{}, errIsolation
	}
	spec, err := buildIsolated(ctx, installed, env, &reviewedMounts{tree: tree, members: members})
	if err != nil {
		return sandboxCommand{}, err
	}
	spec.stdin = stdin
	return spec, nil
}

// reviewedStdin translates the approved logical recipe into the absolute sandbox
// paths the reporter requires. Each approved logical name translates only under
// its own key; any other value is refused. The result is private stdin only.
func reviewedStdin(recipe []byte) ([]byte, error) {
	var top map[string]json.RawMessage
	if json.Unmarshal(recipe, &top) != nil {
		return nil, ErrReviewed
	}
	var pin map[string]json.RawMessage
	if json.Unmarshal(top["pin"], &pin) != nil {
		return nil, ErrReviewed
	}
	if err := rewriteLogical(top, "root", "work", workMount); err != nil {
		return nil, err
	}
	if err := rewriteLogical(top, "artifacts", "reports/members", reviewedReports); err != nil {
		return nil, err
	}
	if err := rewriteLogical(pin, "repository", "reviewed", reviewedMount); err != nil {
		return nil, err
	}
	pinned, err := json.Marshal(pin)
	if err != nil {
		return nil, ErrReviewed
	}
	top["pin"] = pinned
	stdin, err := json.Marshal(top)
	if err != nil {
		return nil, ErrReviewed
	}
	return stdin, nil
}

// rewriteLogical replaces fields[key] with the destination path when it names
// exactly the approved logical path, and refuses anything else.
func rewriteLogical(fields map[string]json.RawMessage, key, logical, destination string) error {
	var value string
	if json.Unmarshal(fields[key], &value) != nil || value != logical {
		return ErrReviewed
	}
	data, err := json.Marshal(destination)
	if err != nil {
		return ErrReviewed
	}
	fields[key] = data
	return nil
}

// verifyReviewedTree requires the materialized approved tree to hold exactly the
// approved files: the same paths, modes, sizes and digests, with no link, device
// or extra entry. Only directories that lead to approved files may exist.
func verifyReviewedTree(tree string, files []ReviewedFile) error {
	if !physicalDirectory(tree) {
		return errIsolation
	}
	expected := make(map[string]ReviewedFile, len(files))
	dirs := map[string]bool{}
	for _, file := range files {
		expected[file.Path] = file
		for dir := filepath.Dir(file.Path); dir != "." && !dirs[dir]; dir = filepath.Dir(dir) {
			dirs[dir] = true
		}
	}
	seen := 0
	err := filepath.WalkDir(tree, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := filepath.Rel(tree, name)
		if relErr != nil {
			return fmt.Errorf("relative path of %s: %w", name, relErr)
		}
		if rel == "." {
			return nil
		}
		if entry.IsDir() {
			if dirs[rel] {
				return nil
			}
			return ErrReviewed
		}
		file, ok := expected[rel]
		if !ok {
			return ErrReviewed
		}
		seen++
		return matchReviewedFile(name, file)
	})
	if err != nil || seen != len(files) {
		return ErrReviewed
	}
	return nil
}

// matchReviewedFile checks one materialized file against its approved bytes.
func matchReviewedFile(name string, file ReviewedFile) error {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != os.FileMode(file.Mode) ||
		info.Size() != file.SizeBytes {
		return ErrReviewed
	}
	data, err := readRooted(filepath.Dir(name), filepath.Base(name))
	if err != nil || sourceHash(data) != file.SHA256 {
		return ErrReviewed
	}
	return nil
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
	files, declared, err := collectOutputs(members, layout, binding, result, secrets, remaining)
	if err != nil {
		return nil, err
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

// collectOutputs reads and checks every approved output against its own limit and
// the remaining aggregate. It returns the present files and the member names the
// binding declares, which the caller compares with the directory's entries.
func collectOutputs(
	members outputDir,
	layout ReviewedLayout,
	binding *ReviewedBinding,
	result []byte,
	secrets [][]byte,
	remaining int64,
) (map[string][]byte, map[string]bool, error) {
	recordsPrivate := layout.Members + "/" + reviewedrecords.Name
	declared := make(map[string]bool)
	files := make(map[string][]byte, len(binding.Outputs))
	for _, out := range binding.Outputs {
		data, present, err := readReviewedOutput(members, layout, out, result)
		if err != nil {
			return nil, nil, err
		}
		if out.Private != layout.Result {
			declared[strings.TrimPrefix(out.Private, layout.Members+"/")] = true
		}
		if !present {
			continue
		}
		if int64(len(data)) > remaining || dumpContent(data) || containsAny(data, secrets) {
			return nil, nil, errReturn
		}
		if out.Private == recordsPrivate && checkRecords(data, secrets) != nil {
			return nil, nil, errReturn
		}
		remaining -= int64(len(data))
		files[out.Path] = data
	}
	return files, declared, nil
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

// checkRecords validates the authorized records stream before it can leave: the
// framing and names through the codec, then every payload on its own. A dump
// nested in one record does not look like a dump as a whole file, so each
// payload is checked for dump content and secrets independently.
func checkRecords(data []byte, secrets [][]byte) error {
	err := reviewedrecords.Walk(data, func(_ string, payload []byte) error {
		if dumpContent(payload) || containsAny(payload, secrets) {
			return errReturn
		}
		return nil
	})
	if err != nil {
		return errReturn
	}
	return nil
}

func containsAny(data []byte, secrets [][]byte) bool {
	return slices.ContainsFunc(secrets, func(secret []byte) bool {
		return len(secret) != 0 && bytes.Contains(data, secret)
	})
}
