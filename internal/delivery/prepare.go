package delivery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/transport"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/publication"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const prepareRole = "preparation"

func (j *job) execute(ctx context.Context, clk clock.Clock) *receipt {
	a := j.Attempt
	r := j.failure(clk, "")
	r.Manifest = a.Manifest
	r.Manifest.Platform = runtime.GOOS + "/" + runtime.GOARCH
	r.Manifest.Inputs = map[string]string{}
	r.Manifest.Limitation = "Mutable host tools and external inputs. No finished-result reuse."
	r.Manifest.Argv = displayArgs(j.Argv)
	err := j.run(ctx, clk, r)
	r.Ended = clk.Now().UnixMilli()
	switch {
	case errors.Is(err, errLate):
		r.Limit = notStarted
	case err != nil:
		r.Result.ExitCode = capture.NoExit
		r.Limit = "No exit was observed: " + capture.Sanitize(err.Error()).Text
		if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			r.Missing = ""
			if a.Manifest.TimeoutSeconds == 0 {
				r.Limit = "Command deadline reached. " + r.Limit
			} else {
				r.Limit = fmt.Sprintf(
					"Stopped at the %s command limit. %s",
					time.Duration(a.Manifest.TimeoutSeconds)*time.Second,
					r.Limit,
				)
			}
		}
	}
	raw, encodeErr := proto.MarshalOptions{Deterministic: true}.Marshal(r.Manifest)
	if encodeErr == nil {
		r.Manifest.Identity = fmt.Sprintf("v1-%x", sha256.Sum256(raw))
	}
	return r
}

func displayArgs(argv []string) []string {
	args := make([]string, 0, len(argv))
	previous := ""
	for _, arg := range argv {
		args = append(args, capture.Argument(previous, arg).Text)
		previous = arg
	}
	return args
}

func (j *job) run(ctx context.Context, clk clock.Clock, r *receipt) error {
	if j.Attempt.Origin == ordinary {
		env := capture.Environment{}
		var err error
		r.Result, err = env.Run(ctx, j.Dir, j.Argv)
		return errors.Join(err)
	}
	if j.Attempt.Origin == installedCapture {
		return j.installed(ctx, r)
	}
	return j.runProject(ctx, clk, r)
}

func (j *job) runProject(ctx context.Context, clk clock.Clock, r *receipt) error {
	var p profile
	if failure := j.loadProfile(r, &p, j.Attempt.Host); failure != nil {
		return failure
	}

	if failure := j.checkoutProject(ctx, &p, r); failure != nil {
		return failure
	}
	if j.Source != nil || j.Attempt.Origin != workspaceCapture {
		defer func() {
			if !j.Prepare || r.Missing != "" {
				eraseFiles(j.Dir, j.spool())
			}
		}()
	}
	return j.runEnvironment(ctx, clk, &p, r)
}
func (j *job) checkoutProject(ctx context.Context, p *profile, r *receipt) error {
	m := r.Manifest
	if j.Source != nil {
		if err := transport.Checkout(ctx, j.Dir, filepath.Join(filepath.Dir(j.Dir), packFile), *j.Source); err != nil {
			return fmt.Errorf("realize command source: %w", err)
		}
		return nil
	}
	if j.Attempt.Origin != workspaceCapture {
		if err := workspace.Checkout(ctx, j.Repo, j.Dir, m.Revision); err != nil {
			return fmt.Errorf("checkout: %w", err)
		}
	} else if failure := j.identify(ctx, p, r); failure != nil {
		return failure
	}
	m.Tree = workspace.Object(ctx, j.Dir, m.Revision, "")
	return nil
}
func (j *job) runEnvironment(ctx context.Context, clk clock.Clock, p *profile, r *receipt) error {
	env, err := j.environment(ctx, p, r)
	if err == nil && j.Source != nil {
		err = j.verifyClosure(ctx, r)
	}
	if err == nil && (j.Attempt.Origin != workspaceCapture || j.Disposable) {
		err = j.prepare(ctx, clk, p, env, r)
	}
	if err != nil {
		r.Missing = capture.Sanitize(err.Error()).Text
		return err
	}
	if j.Prepare {
		r.Result.ExitCode = 0
		return nil
	}
	if j.Source != nil {
		if failure := transport.Verify(ctx, j.Dir, *j.Source, true); failure != nil {
			return fmt.Errorf("changed source: %w", failure)
		}
		r.Prepared = clk.Now().UnixMilli()
	}
	if failure := j.runPrepared(ctx, clk, env, r); failure != nil {
		return failure
	}
	if j.Source != nil && r.Result.ExitCode == 0 {
		return j.collectOutputs(ctx, r, env.Private)
	}
	return nil
}

// workspaceCacheKey lets project tools resume work across disposable checkouts
// of one invocation. The tool must still match its own inputs. Shared commands,
// independent verification and publication must not inherit workspace results.
func (j *job) workspaceCacheKey() string {
	a := j.Attempt
	if j.Source == nil || a.Origin != workspaceCapture || a.Actor == "" || a.Schedule == nil || a.Schedule.Reuse {
		return ""
	}
	return digestOf([]any{
		a.Actor, a.Agreement, a.Host, j.RootID, a.Manifest.Environment, a.Manifest.Inputs, a.Schedule.External,
	})
}

func (j *job) runPrepared(ctx context.Context, clk clock.Clock, env capture.Environment, r *receipt) error {
	// The preparation can have taken longer than the permit allows.
	if j.late(clk) {
		return errLate
	}
	if key := j.workspaceCacheKey(); key != "" {
		env.Values = append(env.Values, "VADA_WORKSPACE_CACHE_KEY="+key)
	}
	var err error
	env.Progress = func(result capture.Result) {
		if failure := persist(filepath.Join(j.spool(), "progress"), result); failure != nil {
			return
		}
	}
	r.Result, err = env.Run(ctx, j.Dir, j.Argv)
	if j.Attempt.Origin == workspaceCapture && j.Source == nil {
		j.after(ctx, r)
	}
	if err != nil {
		return fmt.Errorf("capture failed: %w", err)
	}
	return nil
}

func (j *job) after(ctx context.Context, r *receipt) {
	head, dirty, err := workspace.Head(context.WithoutCancel(ctx), j.Dir)
	if err != nil || head != r.Manifest.Revision {
		r.Limit += " HEAD moved or could not be identified after the command."
	}
	if dirty && r.Limit == "" {
		r.Limit = "Workspace had uncommitted changes after the command."
	}
	if workspace.Pin(context.WithoutCancel(ctx), j.Repo, r.Manifest.Revision) != nil {
		r.Limit += " Could not retain capture revision."
	}
}

// Host tools share the scheduled execution mark without inheriting activated
// paths or private bindings.
func (j *job) hostEnvironment() capture.Environment {
	if j.Source != nil {
		return capture.Environment{Execution: j.Attempt.Execution}
	}
	return capture.Environment{}
}

func (j *job) environment(ctx context.Context, p *profile, r *receipt) (capture.Environment, error) {
	env := j.hostEnvironment()
	m := r.Manifest
	tmp := filepath.Join(j.Root, "commands", j.Attempt.Execution, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return env, fmt.Errorf("create temporary directory: %w", err)
	}
	env.Values = []string{"TMPDIR=" + tmp, "TMP=" + tmp, "TEMP=" + tmp}
	if failure := j.identities(ctx, p, m); failure != nil {
		return env, failure
	}
	if p.Public.Recipe.Activate != direnvTools {
		if err := j.activate(ctx, p, &env, m, tmp); err != nil {
			return env, err
		}
	}
	if err := j.files(ctx, p, &env); err != nil {
		return env, err
	}
	if p.Public.Recipe.Activate == direnvTools {
		if err := j.activate(ctx, p, &env, m, tmp); err != nil {
			return env, err
		}
	}
	for name, value := range p.Values {
		env.Values = append(env.Values, name+"="+value)
		env.Private = append(env.Private, value)
	}
	return env, nil
}

func (j *job) files(ctx context.Context, p *profile, env *capture.Environment) error {
	for name, data := range p.Files {
		if !workspace.Ignored(ctx, j.Dir, name) {
			return fmt.Errorf("private file collision at %s", name)
		}
		if j.Attempt.Origin != workspaceCapture || j.Disposable {
			if failure := j.materialize(name, data); failure != nil {
				return failure
			}
		} else if b, err := privateFile(j.Dir, name); err != nil || string(b) != string(data) {
			return fmt.Errorf("restore private file %s", name)
		}
		env.Private = append(env.Private, string(data))
		for line := range strings.SplitSeq(string(data), "\n") {
			_, value, ok := strings.Cut(line, "=")
			if !ok {
				value = line
			}
			env.Private = append(env.Private, strings.Trim(value, " \t\r\"'"))
		}
	}
	return nil
}

func (j *job) materialize(name string, data []byte) error {
	root, err := os.OpenRoot(j.Dir)
	if err != nil {
		return fmt.Errorf("open target: %w", err)
	}
	defer closeRoot(root)
	current := ""
	for part := range strings.SplitSeq(filepath.Dir(name), "/") {
		current = filepath.Join(current, part)
		info, e := root.Lstat(current)
		if e != nil || !info.IsDir() {
			return fmt.Errorf("unsafe private file parent at %s", current)
		}
	}
	const ownerOnly = 0o600
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, ownerOnly)
	if err != nil {
		return fmt.Errorf("private file collision at %s", name)
	}
	if failure := j.remember(f, name); failure != nil {
		return errors.Join(failure, f.Close(), root.Remove(name))
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func (j *job) spool() string { return filepath.Join(j.Root, "commands", j.Attempt.Execution) }

// Persist the identity before writing the first private byte. Recovery must
// never remove a tracked collision or a replacement file.
func (j *job) remember(f *os.File, name string) error {
	path := filepath.Join(j.spool(), "materials")
	files := map[string]string{}
	if exists(j.spool(), "materials") {
		if err := readPrivate(path, &files); err != nil {
			return err
		}
	}
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("identify private input: %w", err)
	}
	files[name] = fileID(info)
	return persist(path, files)
}

func eraseFiles(dir, spool string) {
	var files map[string]string
	if readPrivate(filepath.Join(spool, "materials"), &files) != nil {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer closeRoot(root)
	for name, id := range files {
		info, e := root.Lstat(name)
		if e == nil && fileID(info) == id && noLinks(root, name) == nil {
			if err = root.Remove(name); err != nil {
				continue
			}
		}
	}
}

func (j *job) prepare(ctx context.Context, clk clock.Clock, p *profile, env capture.Environment, r *receipt) error {
	deps := p.Public.Recipe.Dependencies
	for _, dep := range deps {
		if len(dep.Outputs) > 0 && j.complete(dep) {
			continue
		}
		result, err := env.Run(ctx, j.Dir, dep.Prepare)
		r.Setup = append(r.Setup, preparation{displayArgs(dep.Prepare), result, clk.Now().UnixMilli()})
		if err != nil {
			return fmt.Errorf("check setup: %w", err)
		}
		if result.ExitCode != 0 {
			return fmt.Errorf("check setup failed with exit %d", result.ExitCode)
		}
		if !j.complete(dep) {
			return fmt.Errorf("missing prepared outputs %v", dep.Outputs)
		}
	}
	if len(deps) == 0 && p.Public.Recipe.Activate == hostTools && len(p.Files) == 0 {
		return nil
	}
	head, dirty, err := workspace.Head(ctx, j.Dir)
	if err != nil || head != r.Manifest.Revision || dirty && j.Attempt.Origin != workspaceCapture {
		return errors.New("check setup changed the Candidate; install only ignored files")
	}
	return nil
}

func (j *job) complete(dep *v1.ProjectDependency) bool {
	for _, output := range dep.Outputs {
		if _, err := os.Stat(filepath.Join(j.Dir, output)); err != nil {
			return false
		}
	}
	return true
}

func (r *receipt) missingBinding(version string) {
	r.BindingMissing = true
	r.Missing = "restore approved binding " + version + " or explicitly rebind"
}

func (j *job) loadProfile(r *receipt, p *profile, source string) error {
	m := r.Manifest

	if j.OnNode && j.Profile != nil {
		*p = *j.Profile
		return nil
	}
	if m.Environment != "" {
		if err := readPrivate(
			profilePath(j.Root, m.Environment),
			p,
		); err != nil ||
			p.Public.GetVersion() != m.Environment || !p.matchesSource(source, j.Source != nil) {
			r.missingBinding(m.Environment)
			return errors.New(r.Missing)
		}
	} else {
		p.Public = &v1.ProjectEnvironment{Recipe: &v1.ProjectRecipe{Activate: hostTools}}
	}
	return nil
}

func (j *job) installed(ctx context.Context, r *receipt) error {
	m := r.Manifest
	target := publication.Target{
		Repository:  j.Repo,
		Revision:    m.Revision,
		Artifact:    j.Artifact,
		Destination: j.Argv[0],
	}
	var err error
	r.Result, err = target.Capture(ctx, j.Argv)
	if err != nil {
		m.Revision = ""
		return fmt.Errorf("verify installed identity: %w", err)
	}
	r.Limit = "Verified installed content before and after execution only."
	return nil
}

func (j *job) identify(ctx context.Context, p *profile, r *receipt) error {
	head, dirty, err := workspace.Head(ctx, j.Dir)
	if err != nil {
		if len(p.Trusted) > 0 || len(p.Files) > 0 || len(p.Values) > 0 {
			return fmt.Errorf("workspace unavailable: %w", err)
		}
		r.Limit = "Workspace revision unknown."
	}
	r.Manifest.Revision = head
	if dirty {
		r.Limit = "Workspace had uncommitted changes. Revision identifies HEAD only."
	}
	return nil
}

func (j *job) identities(ctx context.Context, p *profile, m *v1.InputManifest) error {
	if err := j.activationInputs(ctx, p, m); err != nil {
		return err
	}
	for _, dep := range p.Public.Recipe.Dependencies {
		for _, name := range dep.Inputs {
			id := workspace.Object(ctx, j.Dir, m.Revision, name)
			if id == "" {
				return fmt.Errorf("missing dependency input %s", name)
			}
			m.Inputs[name] = id
		}
	}

	return nil
}

func (j *job) activationInputs(ctx context.Context, p *profile, m *v1.InputManifest) error {
	var changed []string
	ids := map[string]string{}
	for name, expected := range p.Trusted {
		id := workspace.Object(ctx, j.Dir, m.Revision, name)
		ids[name] = id
		if id != expected {
			changed = append(changed, name)
		}
		if id == "" && !exists(j.Dir, name) {
			continue
		}
		data, err := privateFile(j.Dir, name)
		if id == "" || err != nil || !workspace.Matches(ctx, j.Dir, id, data) {
			return fmt.Errorf("restore trusted activation input %s in this checkout", name)
		}
		m.Inputs[name] = id
	}
	if len(changed) != 0 &&
		!slices.ContainsFunc(p.Approved, func(set map[string]string) bool { return maps.Equal(set, ids) }) {
		slices.Sort(changed)
		return fmt.Errorf(
			"activation inputs %q changed since %s. Review the diff, then use delivery control "+
				"to approve the environment with approvedRevision %s or keep work queued",
			changed, p.Public.Recipe.ApprovedRevision, m.Revision,
		)
	}
	return nil
}
