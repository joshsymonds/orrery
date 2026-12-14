package enginehost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Present separate Git repositories at the controller's exact pathname.
type sourceHost struct {
	hostexec.Host
	visible, root string
	reads         atomic.Int64
}

func (h *sourceHost) path(name string) string {
	h.reads.Add(1)
	return h.root + strings.TrimPrefix(name, h.visible)
}

func (h *sourceHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	call.Dir = h.path(call.Dir)
	out, err := h.Host.Git(ctx, call)
	if err == nil && bytes.Contains(out, []byte(h.root)) {
		out = bytes.ReplaceAll(out, []byte(h.root), []byte(h.visible))
	}
	return out, err
}
func (h *sourceHost) EvalSymlinks(ctx context.Context, p string) (string, error) {
	resolved, err := h.Host.EvalSymlinks(ctx, h.path(p))
	return strings.Replace(resolved, h.root, h.visible, 1), err
}
func (h *sourceHost) Lstat(ctx context.Context, p string) (fs.FileInfo, error) {
	return h.Host.Lstat(ctx, h.path(p))
}
func (h *sourceHost) ReadDir(ctx context.Context, p string) ([]fs.DirEntry, error) {
	return h.Host.ReadDir(ctx, h.path(p))
}
func (h *sourceHost) ReadRooted(ctx context.Context, p, name string) ([]byte, error) {
	return h.Host.ReadRooted(ctx, h.path(p), name)
}

type originBuild struct {
	baseDigest string
	exec       ft.Execution
	access     ft.Access
}

func originRepository(t *testing.T, visible, name string) (*sourceHost, FleetOrigin, fleet.Binding, ft.SourceInputs) {
	t.Helper()
	root := stepGitTestRepo(t)
	base := stepGitTestCommit(t, root, map[string]string{"check.sh": name + " base", "paper.lock": "locked"})
	code := stepGitTestCommit(t, root, map[string]string{"check.sh": name + " code", ".gitignore": "sample\n"})
	declaration := strings.NewReplacer(`base = "commit"`, `base = "edited"`, "edits = []", `edits = ["README"]`, "portable=[]", `portable=["sample"]`, "cache=\"project\"", "cache=\"attempt\"").
		Replace(paperProfile)
	origin := bindingOrigin(visible)
	origin.Authority.Name = name
	origin.Authority.Machine.MachineId = name
	origin.RequiredSource = fv.FleetSource_FLEET_SOURCE_INSTALLED
	origin.InstalledCommit = stepGitTestCommit(
		t,
		root,
		map[string]string{fleet.DeclarationPath: declaration, "check.sh": "declaration only"},
	)
	stepGitTestRun(t, root, "update-ref", fleet.InstalledRef, origin.InstalledCommit)
	stepGitTestRun(t, root, "checkout", "--detach", code)
	stepGitTestWrite(t, root, "README", name+" edit")
	stepGitTestWrite(t, root, "sample", name+" portable")
	host := &sourceHost{Host: hostexec.NewLocal(), visible: visible, root: root}
	in := origin.inputs(visible, code, fleet.Checkout{Host: name, Directory: visible, StepBase: base})
	inv := FleetInvocation{Workspace: visible, Argv: []string{"/bin/sh", "check.sh"}}
	var out FleetProvenance
	if err := resolveMaterial(t.Context(), host, origin, &in, &out, inv); err != nil {
		t.Fatal(err)
	}
	in.RequestID = name
	return host, origin, in.binding(
		fv.FleetWorkKind_FLEET_WORK_KIND_GATE,
		name,
		time.Unix(100, 0),
		inv.Argv,
	), out.Verified.Source
}

func originExecution(
	t *testing.T,
	w *workAuthority,
	host hostexec.Host,
	b fleet.Binding,
	source ft.SourceInputs,
) originBuild {
	t.Helper()
	req, err := w.Bind(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	resolver := fleet.OnOrigin(host)
	base := b.Selection
	base.CodeCommit, base.Edits = source.BaseCommit, nil
	resolved, err := resolver.Resolve(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	_, profile, err := (fleet.LocalBinder{Resolver: resolver}).BindProfile(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	records := newDispatchFixture(t).state.Histories[0].Records
	for _, r := range records {
		r.RequestId = b.RequestID
	}
	records[0].GetBoard().RequestIds = []string{b.RequestID}
	grant := ft.Grant{Request: req, Board: records[0], Ruling: records[1], Lease: records[2], Attempt: records[3]}
	return originBuild{
		baseDigest: resolved.Code.Sha256,
		exec:       ft.Execution{Binding: b, Source: source, Grant: grant},
		access: ft.Access{
			Candidate: fleet.Candidate{
				Profile:     profile,
				Origin:      req.Origin,
				Destination: grant.Lease.GetLease().Machine,
			},
			Policy: ft.Policy{Outputs: profile.Outputs, Tool: ft.ToolConfig{
				Entry:         req.Pins.ToolEntry,
				Runner:        b.Runner,
				ClosureSHA256: paperComponent("closure").Sha256,
				LockSHA256:    req.Pins.LockSha256,
			}, AllowSource: func(context.Context, ft.Material) error { return nil }},
		},
	}
}

func originDigest(files []*wire.File, path string) string {
	for _, file := range files {
		if file.GetPath() == path {
			return file.Content.GetSha256()
		}
	}
	return ""
}

func (f originBuild) check(t *testing.T, builder ft.Builder) {
	t.Helper()
	plan, blobs, err := builder.Build(t.Context(), f.exec, f.access)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := blobs.Close(); err != nil {
			t.Error(err)
		}
	}()
	name := f.exec.Binding.Checkout.Host
	m := plan.Manifest
	if m.Comparison.GetBase().GetCommit() != f.exec.Source.BaseCommit ||
		m.Comparison.Base.Sha256 != f.baseDigest ||
		m.Pins.CodeRevision.Sha256 != f.exec.Grant.Request.Pins.CodeRevision.Sha256 ||
		m.Pins.Declaration.Commit != f.exec.Binding.Selection.InstalledCommit ||
		len(m.Edits) != 1 ||
		len(m.PortableInputs) != 1 {
		t.Fatalf("wrong manifest %v", m)
	}
	for suffix, digest := range map[string]string{
		" code":     originDigest(m.Code, "check.sh"),
		" base":     originDigest(m.Comparison.BaseFiles, "check.sh"),
		" edit":     originDigest([]*wire.File{m.Edits[0].GetWrite()}, "README"),
		" portable": originDigest(m.PortableInputs, "sample"),
	} {
		want := name + suffix
		if digest != paperComponent(want).Sha256 {
			t.Fatalf("wrong digest for %q: %s", want, digest)
		}
		r, err := blobs.Open(t.Context(), digest)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if closeErr := r.Close(); err != nil || closeErr != nil || string(data) != want {
			t.Fatalf("got %q %v %v", data, err, closeErr)
		}
		t.Logf("checked origin %q sha256=%s", data, digest)
	}
	t.Logf(
		"source=%s comparison=%s installed=%s",
		m.Pins.CodeRevision.Sha256,
		m.Comparison.Base.Sha256,
		m.Pins.Declaration.Commit,
	)
}

func TestFleetR9_OriginSource(t *testing.T) {
	visible := stepGitTestRepo(t)
	stepGitTestCommit(t, visible, map[string]string{"check.sh": "controller", "paper.lock": "controller"})
	controller := &sourceHost{Host: hostexec.NewLocal(), visible: visible, root: visible}
	hosts := hostexec.Map{"controller": controller}
	origins := map[string]FleetOrigin{}
	w := &workAuthority{
		FleetInstallation: FleetInstallation{Store: epicTestStore(t), Controller: "controller", Hosts: hosts},
		origins:           func(_ context.Context, name, _ string) (FleetOrigin, error) { return origins[name], nil },
	}
	builder := w.sourceBuilder().PerExecution()
	builds := map[string]originBuild{}
	for _, name := range []string{"east", "west"} {
		host, o, b, source := originRepository(t, visible, name)
		hosts[name], origins[name] = host, o
		builds[name] = originExecution(t, w, host, b, source)
	}
	east := builds["east"]
	t.Run("same-path-and-comparison", func(t *testing.T) { east.check(t, builder) })
	t.Run("denied-material", func(t *testing.T) {
		for _, domain := range []string{"code", "comparison", "metadata", "edit", "portable"} {
			t.Run(domain, func(t *testing.T) {
				in := east
				denied := false
				in.access.Policy.AllowSource = func(_ context.Context, m ft.Material) error {
					use := string(m.Use)
					if m.Object.Kind == "tree" || m.Object.Kind == "commit" {
						use = "metadata"
					}
					if use == domain {
						denied = true
						return errors.New("denied")
					}
					return nil
				}
				if _, blobs, err := builder.Build(
					t.Context(),
					in.exec,
					in.access,
				); !denied || err == nil ||
					blobs != nil {
					t.Fatalf("denied=%t blobs=%v err=%v", denied, blobs, err)
				}
			})
		}
	})
	t.Run("concurrent-origins", func(t *testing.T) {
		for name, in := range builds {
			t.Run(name, func(t *testing.T) { t.Parallel(); in.check(t, builder) })
		}
	})
	t.Run("changed-portable-input", func(t *testing.T) {
		host, ok := hosts["east"].(*sourceHost)
		if !ok {
			t.Fatal("missing origin")
		}
		stepGitTestWrite(t, host.root, "sample", "changed")
		if _, blobs, err := builder.Build(t.Context(), east.exec, east.access); err == nil || blobs != nil {
			t.Fatal("stale portable input accepted")
		}
		stepGitTestWrite(t, host.root, "sample", "east portable")
	})
	t.Run("no-local-substitution", func(t *testing.T) {
		original := hosts["east"]
		hosts["east"] = hostexec.NewLocal()
		if _, blobs, err := builder.Build(
			t.Context(),
			east.exec,
			east.access,
		); !errors.Is(err, ErrFleetRoute) ||
			blobs != nil {
			t.Fatalf("local substitution: %v", err)
		}
		hosts["east"] = original
	})
	t.Run("changed-origin", func(t *testing.T) {
		origins["east"].Authority.Machine.Incarnation = "replacement"
		if _, blobs, err := builder.Build(
			t.Context(),
			east.exec,
			east.access,
		); !errors.Is(err, fleet.ErrStaleRuling) ||
			blobs != nil {
			t.Fatalf("changed origin: %v", err)
		}
		t.Log("refused changed origin incarnation")
	})
	if n := controller.reads.Load(); n != 0 {
		t.Fatalf("controller reads=%d", n)
	}
	t.Log("controller reads=0")
}
