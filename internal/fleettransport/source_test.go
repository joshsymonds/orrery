package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

const sourceProfile = `
[profiles.full]
argv=["fixture", "two words", "*"]
tree="."
base="edited"
edits=["edit me", "new file", "remove"]
locality="origin"
routes=[{class="lab",name="build"}]
toolchain={lock="kit/lock",entry="fixture",cache="attempt"}
inputs={portable=["samples/public"],site_bound=["local/private"]}
outputs={paths=["report"],max_bytes=4096,return="local",dump="deny"}
capabilities={platform="linux-amd64",tools=[]}
exclusive={host=false,device=false,resources=[]}
minimum={cpu_cores=1}
estimate={cpu_cores=1}
`

func sourceGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	host := hostexec.Local{
		Environ: []string{
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_DATE=2001-01-01T00:00:00Z",
			"GIT_COMMITTER_DATE=2001-01-01T00:00:00Z",
		},
	}
	data, err := host.Git(t.Context(), hostexec.GitCall{Dir: repo, Args: args})
	if err != nil {
		t.Fatalf("fixture Git %s failed: %v", args[0], err)
	}
	return strings.TrimSuffix(string(data), "\n")
}

func sourceOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func fixtureHash(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }

type sourceFixture struct {
	execution                                    Execution
	access                                       Access
	history, base, middle, head, installed, repo string
}

func fixtureSource(t *testing.T, privateRevision string) sourceFixture {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) string { return sourceGit(t, repo, args...) }
	git("init", "--template=", "--object-format=sha1")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.invalid")
	write := func(name, value string) {
		target := filepath.Join(repo, name)
		sourceOK(t, os.MkdirAll(filepath.Dir(target), 0o700))
		sourceOK(t, os.WriteFile(target, []byte(value), 0o644))
	}
	commit := func(message string) string {
		git("add", "-A")
		git("commit", "-m", message)
		return git("rev-parse", "HEAD")
	}
	write("secret-history", "HISTORY-BYTES-CANARY")
	history := commit("HISTORY-MESSAGE-CANARY")
	git("rm", "secret-history")
	write("kit/lock", "locked")
	write("kit/tool", "base version")
	write("remove", "obsolete")
	write("edit me", "original")
	write(".gitignore", "samples/\n")
	write(".gitattributes", "kit/tool export-ignore\n")
	if privateRevision == "base" {
		write("alternate/private", "PROTECTED-CANARY")
	}
	base := commit("base")
	write("intermediate-only", "INTERMEDIATE-BLOB-CANARY")
	middle := commit("ancestor")
	git("rm", "intermediate-only")
	if privateRevision == "base" {
		git("rm", "alternate/private")
	}
	if privateRevision == "head" {
		write("alternate/private", "PROTECTED-CANARY")
	}
	write("kit/tool", "head version")
	sourceOK(t, os.Chmod(filepath.Join(repo, "kit/tool"), 0o755))
	write("-literal name", "tracked")
	head := commit("code")
	other := strings.NewReplacer("profiles.full", "profiles.other", "\"fixture\", \"two words\"", "\"other\", \"two words\"", "local/private", "alternate/private").
		Replace(sourceProfile)
	narrow := strings.NewReplacer("profiles.full", "profiles.kit", "\"fixture\", \"two words\"", "\"kit\", \"two words\"", "tree=\".\"", "tree=\"kit\"", "kit/lock", "lock", "origin", "portable", "[\"local/private\"]", "[]").
		Replace(sourceProfile)
	write(fleet.DeclarationPath, "version=1\n"+sourceProfile+other+narrow)
	write("kit/tool", "INSTALLED-CODE-CANARY")
	write("kit/lock", "INSTALLED-LOCK-CANARY")
	installed := commit("DECLARATION-COMMIT-CANARY")
	git("update-ref", fleet.InstalledRef, installed)
	write("edit me", "DIRTY-EDIT-CANARY")
	write("ambient", "UNTRACKED-CANARY")
	git("config", "remote.origin.url", "CONFIG-CREDENTIAL-CANARY")
	origin := &fleetv1.FleetMachine{MachineId: "origin", Incarnation: "boot-A"}
	pin := &fleetv1.FleetComponent{Version: "v1", Sha256: fixtureHash("component")}
	binding := fleet.Binding{
		Selection: fleet.Selection{
			Repository:      repo,
			CommonDir:       filepath.Join(repo, ".git"),
			CodeCommit:      head,
			InstalledCommit: installed,
			RequiredProfile: "full",
			Edits: []fleet.Edit{
				{Path: "edit me", SHA256: fixtureHash("approved")},
				{Path: "remove", Deleted: true},
				{Path: "new file", SHA256: fixtureHash("added")},
			},
		},
		RequestID: "work",
		Arrived:   time.Unix(100, 0),
		Keys: []*fleetv1.FleetWorkKey{
			{Repository: repo, Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE, WorkId: "test"},
		},
		Origin:       origin,
		Runner:       pin,
		Policy:       pin,
		Capabilities: pin,
		Argv:         []string{"fixture", "two words", "*"},
	}
	private := LocalInput{
		Path:   filepath.Join(t.TempDir(), "SITE-PATH-CANARY"),
		Target: "local/private",
		SHA256: fixtureHash("SITE-BYTES-CANARY"),
	}
	sourceOK(t, os.WriteFile(private.Path, []byte("SITE-BYTES-CANARY"), 0o600))
	access := Access{
		Policy: Policy{
			Tool: ToolConfig{
				Entry:         "fixture",
				Runner:        pin,
				ClosureSHA256: fixtureHash("closure"),
				LockSHA256:    fixtureHash("locked"),
			},
			AllowSource: func(context.Context, Material) error { return nil },
			SiteInputs:  map[string]LocalInput{"opaque-id": private},
		},
	}
	input := SourceInputs{
		BaseCommit: base,
		Edits: []FileData{
			{Path: "new file", Mode: 0o100644, Data: []byte("added")},
			{Path: "edit me", Mode: 0o100755, Data: []byte("approved")},
		},
		Portable: []FileData{{Path: "samples/public", Mode: 0o100644, Data: []byte("portable")}},
	}
	fx := sourceFixture{
		execution: Execution{Binding: binding, Source: input},
		access:    access,
		history:   history,
		middle:    middle,
		base:      base,
		head:      head,
		installed: installed,
		repo:      repo,
	}
	bindSource(t, &fx)
	return fx
}

func bindSource(t *testing.T, fx *sourceFixture) {
	t.Helper()
	binding := fx.execution.Binding
	req, err := (fleet.LocalBinder{}).Bind(t.Context(), binding)
	sourceOK(t, err)
	resolved, err := (fleet.LocalResolver{}).Resolve(t.Context(), binding.Selection)
	sourceOK(t, err)
	profile := resolved.Manifest.Profiles[req.Pins.Profile]
	fx.access.Candidate = fleet.Candidate{Profile: profile, Origin: req.Origin, Destination: req.Origin}
	fx.access.Policy.Outputs = profile.Outputs
	fx.execution.Grant = Grant{
		Request: req,
		Board: &fleetv1.FleetRecord{
			RequestId: "work",
			RecordId:  "board",
			Body: &fleetv1.FleetRecord_Board{
				Board: &fleetv1.FleetBoard{Generation: 3, RequestIds: []string{"work"}},
			},
		},
		Ruling: &fleetv1.FleetRecord{
			RequestId: "work",
			RecordId:  "ruling",
			Body: &fleetv1.FleetRecord_Ruling{
				Ruling: &fleetv1.FleetRuling{
					BoardId:         "board",
					BoardGeneration: 3,
					Decision:        fleetv1.FleetDecision_FLEET_DECISION_GRANT,
				},
			},
		},
		Lease: &fleetv1.FleetRecord{
			RequestId: "work",
			RecordId:  "lease",
			Body: &fleetv1.FleetRecord_Lease{
				Lease: &fleetv1.FleetLease{
					RulingId: "ruling",
					GrantId:  "grant",
					HolderId: "holder",
					Machine:  req.Origin,
				},
			},
		},
		Attempt: &fleetv1.FleetRecord{
			RequestId: "work",
			RecordId:  "attempt",
			Body: &fleetv1.FleetRecord_Attempt{
				Attempt: &fleetv1.FleetAttempt{
					LeaseId:  "lease",
					GrantId:  "grant",
					HolderId: "holder",
					Machine:  req.Origin,
				},
			},
		},
	}
}

func sourceTestBuilder() Builder {
	return NewBuilder(SourceConfig{Binder: fleet.LocalBinder{}, Snapshots: fleet.LocalResolver{}})
}

func (fx sourceFixture) transfer(t *testing.T) (Workspace, sourceBlobs) {
	t.Helper()
	plan, blobs, err := sourceTestBuilder().Build(t.Context(), fx.execution, fx.access)
	sourceOK(t, err)
	var stream bytes.Buffer
	sourceOK(
		t,
		WriteFrame(
			&stream,
			&wire.Frame{Version: 1, Fence: plan.Fence, Operation: &wire.Frame_Prepare{Prepare: plan.Manifest}},
		),
	)
	all, ok := blobs.(sourceBlobs)
	if !ok {
		t.Fatal("cannot audit transfer")
	}
	for hash := range all {
		reader, openErr := blobs.Open(t.Context(), hash)
		sourceOK(t, openErr)
		data, readErr := io.ReadAll(reader)
		sourceOK(t, readErr)
		sourceOK(t, reader.Close())
		if fixtureHash(string(data)) != hash {
			t.Fatal("outbound hash differs")
		}
		sourceOK(
			t,
			WriteFrame(
				&stream,
				&wire.Frame{
					Version:   1,
					Fence:     plan.Fence,
					Operation: &wire.Frame_Upload{Upload: &wire.Chunk{Sha256: hash, Data: data}},
				},
			),
		)
	}
	sourceOK(t, blobs.Close())
	for _, secret := range []string{"CANARY", fx.repo, "secret-history", "intermediate-only", fx.access.Policy.SiteInputs["opaque-id"].SHA256, "local/private"} {
		if bytes.Contains(stream.Bytes(), []byte(secret)) {
			t.Fatal("private or unrelated data crossed frame boundary")
		}
	}
	t.Logf(
		"audited %d outbound bytes: excluded unrelated history, installed code/lock, dirty and untracked files, credentials and private site path, hash and bytes",
		stream.Len(),
	)
	prepare, err := ReadFrame(&stream)
	sourceOK(t, err)
	received := make(sourceBlobs)
	for stream.Len() > 0 {
		frame, frameErr := ReadFrame(&stream)
		sourceOK(t, frameErr)
		chunk := frame.GetUpload()
		received[chunk.Sha256] = chunk.Data
	}
	return Workspace{
		Root:   t.TempDir(),
		Plan:   Plan{Fence: prepare.Fence, Manifest: prepare.GetPrepare()},
		Policy: fx.access.Policy,
	}, received
}

func TestFleetR7_Source(t *testing.T) {
	fx := fixtureSource(t, "")
	t.Setenv("GIT_DIR", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", "CREDENTIAL-CANARY")
	ws, blobs := fx.transfer(t)
	t.Run("pinned-files-and-exact-comparison", func(t *testing.T) { fx.verify(t, ws, blobs) })
	t.Run("narrow-without-history", func(t *testing.T) { fx.narrow(t) })
	t.Run("controller-refusals", func(t *testing.T) { fx.rejectBuilds(t) })
	t.Run("worker-refusals", func(t *testing.T) { rejectInstalls(t, ws, blobs) })
	for _, revision := range []string{"head", "base"} {
		t.Run("alternate-profile-private-"+revision, func(t *testing.T) {
			protected := fixtureSource(t, revision)
			protected.refuse(t)
		})
	}
}

func (fx sourceFixture) verify(t *testing.T, ws Workspace, blobs sourceBlobs) {
	t.Helper()
	got, err := NewInstaller().Install(t.Context(), ws, blobs)
	sourceOK(t, err)
	m := ws.Plan.Manifest
	if m.Pins.Declaration.Commit != fx.installed || m.Pins.CodeRevision.Commit != fx.head ||
		m.Comparison.Base.Commit != fx.base ||
		!slices.Equal(got.Inputs, []LocalInput{ws.Policy.SiteInputs["opaque-id"]}) ||
		m.Pins.LockSha256 != fixtureHash("locked") {
		t.Fatal("wrong declaration, revision, lock or origin input")
	}
	want := map[string]string{
		"kit/lock":       "locked",
		"kit/tool":       "head version",
		"edit me":        "approved",
		"new file":       "added",
		"samples/public": "portable",
		"-literal name":  "tracked",
		".gitignore":     "samples/\n",
		".gitattributes": "kit/tool export-ignore\n",
	}
	actual := map[string]string{}
	sourceOK(t, filepath.WalkDir(got.Tree, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == ".git" {
			return filepath.SkipDir
		}
		if entry.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(got.Tree, name)
		if relErr != nil {
			return relErr
		}
		data, readErr := os.ReadFile(name)
		if readErr != nil {
			return readErr
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		mode := fs.FileMode(0o644)
		if rel == "kit/tool" || rel == "edit me" {
			mode = 0o755
		}
		if info.Mode() != mode {
			return errors.New("wrong installed mode")
		}
		actual[rel] = string(data)
		return nil
	}))
	if !maps.Equal(want, actual) {
		t.Fatal("observed file set or content mismatch")
	}
	base := map[string]string{
		"kit/lock":       "locked",
		"kit/tool":       "base version",
		"edit me":        "original",
		"remove":         "obsolete",
		".gitignore":     "samples/\n",
		".gitattributes": "kit/tool export-ignore\n",
	}
	if got.TreeSHA256 != fixtureDigest(want, "kit/tool", "edit me") ||
		m.Comparison.Base.Sha256 != fixtureDigest(base) ||
		got.TreeSHA256 == m.Pins.CodeRevision.Sha256 {
		t.Fatal("source or base digest mismatch")
	}
	git := func(args ...string) string { return sourceGit(t, got.Tree, args...) }
	git("merge-base", "--is-ancestor", fx.base, "HEAD")
	if git("rev-parse", "HEAD") != fx.head || git("merge-base", "HEAD", "origin/main") != fx.base ||
		git("rev-list", "HEAD") != fx.head+"\n"+fx.middle+"\n"+fx.base {
		t.Fatal("wrong comparison ancestry")
	}
	diff := git("diff", "--name-only", fx.base, "--", ".")
	others := git("ls-files", "--others", "--exclude-standard")
	if diff != "-literal name\nedit me\nkit/tool\nremove" || others != "new file" {
		t.Fatalf("wrong tracked or untracked comparison: %q %q", diff, others)
	}
	ids := map[string]bool{fx.middle: true}
	for _, commit := range []string{fx.base, fx.head} {
		ids[commit] = true
		ids[sourceGit(t, fx.repo, "rev-parse", commit+"^{tree}")] = true
		for line := range strings.Lines(sourceGit(t, fx.repo, "ls-tree", "-rt", commit)) {
			ids[strings.Fields(line)[2]] = true
		}
	}
	observed := strings.Fields(git("cat-file", "--batch-all-objects", "--batch-check=%(objectname)"))
	slices.Sort(observed)
	if !slices.Equal(observed, slices.Sorted(maps.Keys(ids))) || slices.Contains(observed, fx.history) {
		t.Fatal("excess or missing Git objects")
	}
	t.Logf(
		"source %s (old code, independent installed declaration), base %s: exact hashes, lock, %d files and modes including edit/add/delete and portable input; site input local only",
		got.TreeSHA256,
		m.Comparison.Base.Sha256,
		len(actual),
	)
	t.Logf(
		"HEAD %s merge-base %s, diff %q, ls-files %q; exact %d-object boundary",
		fx.head,
		fx.base,
		diff,
		others,
		len(observed),
	)
}

func fixtureDigest(files map[string]string, executable ...string) string {
	var rows strings.Builder
	for _, name := range slices.Sorted(maps.Keys(files)) {
		mode := "100644"
		if slices.Contains(executable, name) {
			mode = "100755"
		}
		rows.WriteString(mode + "\x00" + name + "\x00" + fixtureHash(files[name]) + "\n")
	}
	return fixtureHash(rows.String())
}

func (fx sourceFixture) narrow(t *testing.T) {
	t.Helper()
	fx.execution.Binding.Argv = []string{"kit", "two words", "*"}
	fx.execution.Binding.Selection.RequiredProfile = "kit"
	fx.execution.Binding.Selection.Edits = nil
	fx.execution.Source.Edits = nil
	bindSource(t, &fx)
	fx.refuse(t) // Original root tree would reveal unrelated sibling paths.
	fx.execution.Source.BaseCommit = ""
	ws, blobs := fx.transfer(t)
	if ws.Plan.Manifest.Comparison != nil || len(blobs) != 3 || len(ws.Plan.Manifest.Code) != 2 {
		t.Fatal("unselected transfer members")
	}
	got, err := NewInstaller().Install(t.Context(), ws, blobs)
	sourceOK(t, err)
	if got.TreeSHA256 != fixtureDigest(
		map[string]string{"lock": "locked", "tool": "head version", "samples/public": "portable"},
		"tool",
	) {
		t.Fatal("subtree digest mismatch")
	}
	if _, statErr := os.Lstat(filepath.Join(ws.Root, "tree/.git")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatal("unexpected Git history")
	}
	t.Log("only selected subtree and supplied portable bytes transferred; refused comparison exposing sibling paths")
}

func (fx sourceFixture) refuse(t *testing.T) {
	t.Helper()
	builder := SourceBuilder[sourceBlobs]{
		SourceConfig: SourceConfig{Binder: fleet.LocalBinder{}, Snapshots: fleet.LocalResolver{}},
		seal: func(data sourceBlobs) sourceBlobs {
			t.Error("published private bytes before refusal")
			return data
		},
	}
	plan, blobs, err := builder.Build(t.Context(), fx.execution, fx.access)
	if err == nil || plan.Manifest != nil || blobs != nil {
		t.Fatal("unsafe source prepared")
	}
}

func (fx sourceFixture) rejectBuilds(t *testing.T) {
	t.Helper()
	for label, mutate := range map[string]func(*sourceFixture){
		"changed-request": func(f *sourceFixture) { f.execution.Grant.Request.Keys[0].WorkId = "other" },
		"changed-lock":    func(f *sourceFixture) { f.execution.Grant.Request.Pins.LockSha256 = fixtureHash("wrong") },
		"mutable-base":    func(f *sourceFixture) { f.execution.Source.BaseCommit = "HEAD" },
		"installed-base":  func(f *sourceFixture) { f.execution.Source.BaseCommit = f.installed },
		"non-ancestor-base": func(f *sourceFixture) {
			f.execution.Source.BaseCommit = f.head
			f.execution.Binding.Selection.CodeCommit = f.base
			bindSource(t, f)
		},
		"wrong-edit": func(f *sourceFixture) { f.execution.Source.Edits[0].Data = []byte("wrong") },
		"deletion-with-bytes": func(f *sourceFixture) {
			f.execution.Source.Edits = append(f.execution.Source.Edits, FileData{Path: "remove"})
		},
		"missing-portable":    func(f *sourceFixture) { f.execution.Source.Portable = nil },
		"undeclared-portable": func(f *sourceFixture) { f.execution.Source.Portable[0].Path = "../secret" },
		"site-bytes-aliased":  func(f *sourceFixture) { f.execution.Source.Portable[0].Data = []byte("SITE-BYTES-CANARY") },
		"candidate-tree":      func(f *sourceFixture) { f.access.Candidate.Profile.Tree = "kit" },
		"missing-authority":   func(f *sourceFixture) { f.access.Policy.AllowSource = nil },
	} {
		t.Run(label, func(t *testing.T) {
			changed := fx
			changed.execution.Source.Edits = slices.Clone(fx.execution.Source.Edits)
			changed.execution.Source.Portable = slices.Clone(fx.execution.Source.Portable)
			changed.execution.Grant.Request = proto.CloneOf(fx.execution.Grant.Request)
			mutate(&changed)
			changed.refuse(t)
		})
	}
	for _, use := range []MaterialUse{Code, Comparison, WorkingEdit, Portable} {
		t.Run("deny-"+string(use), func(t *testing.T) {
			changed := fx
			changed.access.Policy.AllowSource = func(_ context.Context, m Material) error {
				if m.Use == use && m.Object.Kind == "blob" {
					return errors.New("denied")
				}
				return nil
			}
			changed.refuse(t)
		})
	}
	t.Run("deny-deletion", func(t *testing.T) {
		changed := fx
		changed.access.Policy.AllowSource = func(_ context.Context, m Material) error {
			if m.Use == WorkingEdit && m.Object.Path == "remove" {
				return errors.New("denied")
			}
			return nil
		}
		changed.refuse(t)
	})
	t.Run("deny-comparison-metadata", func(t *testing.T) {
		changed := fx
		changed.access.Policy.AllowSource = func(_ context.Context, m Material) error {
			if m.Object.Kind == "commit" && m.Object.Commit == fx.base {
				return errors.New("denied")
			}
			return nil
		}
		changed.refuse(t)
	})
}

func rejectInstalls(t *testing.T, original Workspace, originalBlobs sourceBlobs) {
	t.Helper()
	tests := map[string]func(*Workspace, sourceBlobs){
		"damaged": func(w *Workspace, b sourceBlobs) {
			key := w.Plan.Manifest.Code[0].Content.Sha256
			b[key] = bytes.Repeat([]byte{'!'}, len(b[key]))
		},
		"missing": func(w *Workspace, b sourceBlobs) { delete(b, w.Plan.Manifest.Comparison.BaseFiles[0].Content.Sha256) },
		"truncated": func(w *Workspace, b sourceBlobs) {
			key := w.Plan.Manifest.PortableInputs[0].Content.Sha256
			b[key] = b[key][:1]
		},
		"excess": func(w *Workspace, b sourceBlobs) {
			key := w.Plan.Manifest.Edits[0].GetWrite().Content.Sha256
			b[key] = slices.Concat(b[key], []byte{1})
		},
		"wrong-lock": func(w *Workspace, _ sourceBlobs) { w.Policy.Tool.LockSHA256 = fixtureHash("wrong") },
		"wrong-lock-content": func(w *Workspace, _ sourceBlobs) {
			w.Policy.Tool.LockSHA256 = fixtureHash("wrong")
			w.Plan.Manifest.Pins.LockSha256 = w.Policy.Tool.LockSHA256
		},
		"wrong-base": func(w *Workspace, _ sourceBlobs) {
			w.Plan.Manifest.Comparison.Base.Tree = w.Plan.Manifest.Pins.CodeRevision.Tree
		},
		"missing-metadata": func(w *Workspace, _ sourceBlobs) {
			w.Plan.Manifest.Comparison.Objects = w.Plan.Manifest.Comparison.Objects[1:]
		},
		"changed-object":     func(w *Workspace, _ sourceBlobs) { w.Plan.Manifest.Code[0].GitOid = fixtureHash("fake")[:40] },
		"incomplete-tree":    func(w *Workspace, _ sourceBlobs) { w.Plan.Manifest.Code = w.Plan.Manifest.Code[1:] },
		"wrong-final-hash":   func(w *Workspace, _ sourceBlobs) { w.Plan.Manifest.InstalledTreeSha256 = fixtureHash("wrong") },
		"wrong-mode":         func(w *Workspace, _ sourceBlobs) { w.Plan.Manifest.Code[0].Mode = 0o100755 },
		"symlink-mode":       func(w *Workspace, _ sourceBlobs) { w.Plan.Manifest.Code[0].Mode = 0o120000 },
		"special-mode":       func(w *Workspace, _ sourceBlobs) { w.Plan.Manifest.PortableInputs[0].Mode = 0o10644 },
		"conflicting-size":   func(w *Workspace, _ sourceBlobs) { w.Plan.Manifest.Comparison.BaseFiles[0].Content.SizeBytes++ },
		"duplicate":          func(w *Workspace, _ sourceBlobs) { m := w.Plan.Manifest; m.Code = append(m.Code, m.Code[0]) },
		"changed-edit-order": func(w *Workspace, _ sourceBlobs) { slices.Reverse(w.Plan.Manifest.Edits) },
		"extra-on-disk": func(w *Workspace, _ sourceBlobs) {
			w.Policy.AllowSource = func(_ context.Context, m Material) error {
				if m.Object.Kind == "tree" {
					sourceOK(t, os.WriteFile(filepath.Join(w.Root, "tree", "unexpected"), []byte("extra"), 0o600))
				}
				return nil
			}
		},
		"off-origin": func(w *Workspace, _ sourceBlobs) { w.Plan.Fence.Machine.Incarnation = "other" },
		"worker-policy": func(w *Workspace, _ sourceBlobs) {
			w.Policy.AllowSource = func(_ context.Context, m Material) error {
				if m.Object.Kind == "tree" {
					return errors.New("denied")
				}
				return nil
			}
		},
		"site-link-ancestor": func(w *Workspace, _ sourceBlobs) {
			input := w.Policy.SiteInputs["opaque-id"]
			link := filepath.Join(t.TempDir(), "link")
			sourceOK(t, os.Symlink(filepath.Dir(input.Path), link))
			input.Path = filepath.Join(link, filepath.Base(input.Path))
			w.Policy.SiteInputs = map[string]LocalInput{"opaque-id": input}
		},
	}
	for _, name := range []string{"../escape", "/absolute", ".GiT/config", "kit/../escape", "kit//duplicate", "KIT/lock", "kit/tool/child", "alias\\path"} {
		tests["path-"+name] = func(w *Workspace, _ sourceBlobs) {
			m := w.Plan.Manifest
			m.PortableInputs[0].Path = name
			// Even a consistent final digest must not authorize an unsafe path.
			m.InstalledTreeSha256 = fixtureDigest(
				map[string]string{
					"kit/lock":       "locked",
					"kit/tool":       "head version",
					"edit me":        "approved",
					"new file":       "added",
					name:             "portable",
					"-literal name":  "tracked",
					".gitignore":     "samples/\n",
					".gitattributes": "kit/tool export-ignore\n",
				},
				"kit/tool",
				"edit me",
			)
		}
	}
	for label, mutate := range tests {
		t.Run(label, func(t *testing.T) {
			ws := original
			ws.Root = t.TempDir()
			ws.Plan = Plan{Fence: proto.CloneOf(original.Plan.Fence), Manifest: proto.CloneOf(original.Plan.Manifest)}
			blobs := maps.Clone(originalBlobs)
			mutate(&ws, blobs)
			ws.Plan.Fence.ManifestSha256 = fixtureHash(string(protocolPayload(t, ws.Plan.Manifest)))
			assertSourceRejected(t, ws, blobs)
		})
	}
	t.Run("redirected-workspace", func(t *testing.T) {
		ws := original
		link := filepath.Join(t.TempDir(), "link")
		target := t.TempDir()
		sourceOK(t, os.Symlink(target, link))
		ws.Root = filepath.Join(link, "owned")
		sourceOK(t, os.Mkdir(ws.Root, 0o700))
		assertSourceRejected(t, ws, originalBlobs)
	})
	t.Run("preexisting-link-not-owned", func(t *testing.T) {
		ws := original
		ws.Root = t.TempDir()
		outside := t.TempDir()
		link := filepath.Join(ws.Root, "tree")
		sourceOK(t, os.Symlink(outside, link))
		if _, err := NewInstaller().Install(t.Context(), ws, originalBlobs); err == nil {
			t.Fatal("accepted nonempty root")
		}
		target, err := os.Readlink(link)
		sourceOK(t, err)
		entries, err := os.ReadDir(outside)
		sourceOK(t, err)
		if target != outside || len(entries) != 0 {
			t.Fatal("unowned path touched")
		}
	})
	t.Log(
		"rejected unsafe paths, aliases, links, modes, off-origin access, wrong lock/base and corrupt or incomplete data; audited cleanup of owned partials and preservation of unrelated paths",
	)
}

func assertSourceRejected(t *testing.T, ws Workspace, b sourceBlobs) {
	t.Helper()
	got, err := NewInstaller().Install(t.Context(), ws, b)
	if err == nil || !reflect.DeepEqual(got, Installed{}) {
		t.Fatal("unsafe installation published")
	}
	entries, err := os.ReadDir(ws.Root)
	sourceOK(t, err)
	if len(entries) != 0 {
		t.Fatal("partial source remained after abort")
	}
}
