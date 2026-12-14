package fleetinstall

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	pb "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

type exportRig struct {
	*Exporter
	req                        *pb.FleetRequest
	profile                    fleet.Profile
	work                       ft.Execution
	access                     ft.Access
	site                       exportSite
	release                    Runtime
	builds, contacts, received int
	deny, alter, cut, lostAck  bool
}
type exportSite struct{ access ft.Access }

func (s *exportSite) Current(context.Context, ft.Grant, fleet.Route) (ft.Access, error) {
	return s.access, nil
}
func (f *exportRig) Current(context.Context, ft.Grant, fleet.Route) (ft.Access, error) {
	return f.access, nil
}
func (f *exportRig) BindProfile(context.Context, fleet.Binding) (*pb.FleetRequest, fleet.Profile, error) {
	return f.req, f.profile, nil
}
func (f *exportRig) Snapshot(ctx context.Context, r fleet.SnapshotRequest) (fleet.Snapshot, error) {
	snap := fleet.Snapshot{Profile: f.profile, Code: f.req.Pins.CodeRevision}
	for name, data := range map[string]string{"devenv.lock": "locked", "devenv.nix": "module", "unselected": "excluded"} {
		obj := fleet.SnapshotObject{Commit: r.Selection.CodeCommit, Kind: "blob", Path: name, Data: []byte(data)}
		if err := r.Approve(ctx, obj); err != nil {
			return fleet.Snapshot{}, err
		}
		snap.Files = append(snap.Files, obj)
	}
	return snap, nil
}

func (f *exportRig) buildFixture(_ context.Context, dir string, _ Runtime, i BuildInputs) error {
	f.builds++
	module, err := os.ReadFile(filepath.Join(dir, "work/devenv.nix"))
	if err != nil || string(module) != "module" {
		return errors.New("missing approved module")
	}
	if _, err = os.Stat(filepath.Join(dir, "work/unselected")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("unexpected input")
	}
	path := filepath.Join(dir, "nix/store/bash/bin")
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	for _, name := range []string{"bash", "mv", "env", "cat"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte("approved executable"), 0700); err != nil {
			return err
		}
	}
	if err := os.Chmod(path, 0555); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), 0555); err != nil {
		return err
	}
	if err := evaluate(dir, i, func(_ io.Reader, argv ...string) ([]byte, error) {
		switch strings.Join(argv, " ") {
		case "/bin/devenv --offline --no-eval-cache print-dev-env":
			return []byte("export PATH\nPATH='/nix/store/bash/bin'\nout='/nix/store/bash'\n"), nil
		case "/bin/nix-store --query --requisites /nix/store/bash /nix/store/bash /nix/store/bash":
			return []byte(i.Bash), nil
		default:
			return nil, errors.New("unexpected evaluation")
		}
	}); err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(dir, "export", i.Bash))
	if err != nil {
		return err
	}
	if info.Mode().Perm() != 0555 {
		return errors.New("requisite mode changed during isolation")
	}
	return nil
}

func (f *exportRig) exchange(
	ctx context.Context,
	e ft.Execution,
	ep ft.Endpoint,
	send func(io.ReadWriter) error,
) error {
	f.contacts++
	if ep.SSHHost != "approved" {
		return errExport
	}
	client, server := net.Pipe()
	done := make(chan error, 1)
	go func() {
		err := ServeExport(ctx, &f.site, e, server)
		done <- errors.Join(err, server.Close())
	}()
	err := send(&exportLink{Conn: client, rig: f})
	return errors.Join(err, client.Close(), <-done)
}

type exportLink struct {
	net.Conn
	rig *exportRig
}

func (link *exportLink) Read(buf []byte) (int, error) {
	n, err := link.Conn.Read(buf)
	if link.rig.lostAck && link.rig.received > 0 && n > 0 {
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}

func (link *exportLink) Write(data []byte) (int, error) {
	if link.rig.cut && link.rig.received > 0 {
		return 0, io.ErrUnexpectedEOF
	}
	if link.rig.alter {
		data = bytes.ReplaceAll(data, []byte("approved executable"), []byte("tampered executable"))
	}
	n, err := link.Conn.Write(data)
	link.rig.received += n
	return n, err
}

func exportOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newExportRig(t *testing.T) *exportRig {
	t.Helper()
	runner := &pb.FleetComponent{Version: "v1", Sha256: sum([]byte("runner"))}
	machine := &pb.FleetMachine{MachineId: "worker", Incarnation: "boot"}
	cfg := ft.ToolConfig{
		Entry:       "devenv",
		Project:     "paper",
		TrustDomain: "private",
		LockSHA256:  sum([]byte("locked")),
		Runner:      runner,
		Environment: map[string]string{"APPROVED": "yes"},
	}
	f := &exportRig{}
	f.req = &pb.FleetRequest{
		RequestId: "job",
		Argv:      []string{"just", "check"},
		Pins: &pb.FleetPins{
			Profile:      "check",
			Runner:       runner,
			ToolEntry:    cfg.Entry,
			LockPath:     "devenv.lock",
			LockSha256:   cfg.LockSHA256,
			CodeRevision: &pb.FleetRevision{Commit: "source"},
		},
	}
	f.profile = fleet.Profile{Tree: ".", Toolchain: fleet.Toolchain{Entry: cfg.Entry, Lock: "devenv.lock"}}
	f.work = ft.Execution{
		Grant:   ft.Grant{Request: f.req},
		Binding: fleet.Binding{RequestID: "job", Selection: fleet.Selection{CodeCommit: "source"}},
		Route:   fleet.Route{Class: "home", Name: "fixed"},
	}
	f.access = ft.Access{
		Candidate: fleet.Candidate{RequestID: "job", Route: f.work.Route, Destination: machine},
		Endpoint: ft.Endpoint{
			SSHHost: "approved",
			Worker: fleet.Authority{
				Name:    "worker",
				Worker:  true,
				Machine: machine,
				Mapping: "mapping",
				BootID:  "boot",
			},
		},
		Policy: ft.Policy{Tool: cfg, AllowSource: func(_ context.Context, m ft.Material) error {
			if f.deny && m.Use == "tool" && string(m.Object.Data) == "approved executable" {
				return errExport
			}
			return nil
		}},
	}
	f.site.access = f.access
	f.site.access.Policy.Tool.CacheRoot = filepath.Join(t.TempDir(), "cache")
	f.site.access.Policy.Tool.Provisioner = filepath.Join(t.TempDir(), "runner")
	exportOK(t, os.WriteFile(f.site.access.Policy.Tool.Provisioner, []byte("runner"), 0700))
	f.release = Runtime{Commit: "release", Pins: fleet.ExecutionPins{Runner: runner}}
	root := t.TempDir()
	exportOK(t, os.Chmod(root, 0700))
	service, err := NewExports(
		ExportServices{Root: root, Work: f, Snapshots: f, Authority: f, Restrictions: &f.site, Exchange: f.exchange,
			Runtime: func(context.Context, string) (Runtime, error) { return f.release, nil },
			Inputs: func(context.Context, *pb.FleetRequest, Runtime) (BuildInputs, error) {
				return BuildInputs{
					Files:     []string{"devenv.lock", "devenv.nix"},
					Bash:      "/nix/store/bash",
					Coreutils: "/nix/store/bash",
				}, nil
			}},
	)
	exportOK(t, err)
	f.Exporter = service
	f.build = f.buildFixture
	return f
}

func (f *exportRig) prepare(t *testing.T) LockedExport {
	t.Helper()
	x, err := f.Prepare(t.Context(), f.work.Binding, f.release, f.access.Policy)
	exportOK(t, err)
	f.access.Policy.Tool.ClosureSHA256 = x.Tool.ClosureSHA256
	f.site.access.Policy.Tool.ClosureSHA256 = x.Tool.ClosureSHA256
	return x
}

func (f *exportRig) deliver(t *testing.T, x LockedExport) ft.ToolConfig {
	t.Helper()
	c, err := f.Deliver(t.Context(), f.work, f.access, x)
	exportOK(t, err)
	approved, err := ft.MeasureClosure(t.Context(), x.Tool.LockedSource, x.Tool)
	exportOK(t, err)
	dest, err := ft.MeasureClosure(t.Context(), c.LockedSource, c)
	exportOK(t, err)
	if approved != dest || dest != x.Tool.ClosureSHA256 || c.LockedSource == x.Tool.LockedSource ||
		c.CacheRoot != f.site.access.Policy.Tool.CacheRoot {
		t.Fatal("mismatched destination")
	}
	t.Logf(
		"approved=%s destination=%s contacts=%d received=%d cache=%s",
		approved,
		dest,
		f.contacts,
		f.received,
		filepath.Base(c.LockedSource),
	)
	return c
}

func TestFleetR9_LockedExport(t *testing.T) {
	t.Run("cold", func(t *testing.T) {
		f := newExportRig(t)
		x := f.prepare(t)
		f.deliver(t, x)
		if f.received == 0 || f.builds != 1 || f.contacts != 1 {
			t.Fatal("cold delivery bypassed")
		}
	})
	t.Run("reuse", func(t *testing.T) {
		f := newExportRig(t)
		x := f.prepare(t)
		c := f.deliver(t, x)
		f.received = 0
		hit := f.deliver(t, x)
		if f.received != 0 || hit.LockedSource != c.LockedSource || f.builds != 1 {
			t.Fatal("cache miss")
		}
	})
	for _, name := range []string{"wrong-lock", "wrong-entry"} {
		t.Run(name, func(t *testing.T) {
			f := newExportRig(t)
			if name == "wrong-lock" {
				f.req.Pins.LockSha256 = sum([]byte("other"))
				f.access.Policy.Tool.LockSHA256 = f.req.Pins.LockSha256
			} else {
				f.req.Pins.ToolEntry = "other"
			}
			_, err := f.Prepare(t.Context(), f.work.Binding, f.release, f.access.Policy)
			if err == nil || f.builds != 0 || f.contacts != 0 {
				t.Fatalf("unapproved build: %v", err)
			}
			t.Logf("denied builds=%d contacts=%d", f.builds, f.contacts)
		})
	}
	t.Run("altered-cache", func(t *testing.T) {
		f := newExportRig(t)
		x := f.prepare(t)
		c := f.deliver(t, x)
		exportOK(t, os.WriteFile(filepath.Join(c.LockedSource, shellFile), []byte("tampered"), 0600))
		bad, err := ft.MeasureClosure(t.Context(), c.LockedSource, c)
		exportOK(t, err)
		f.received = 0
		_, err = f.Deliver(t.Context(), f.work, f.access, x)
		if err == nil || bad == c.ClosureSHA256 || f.received != 0 {
			t.Fatal("altered cache reused or replaced")
		}
		t.Logf("rejected destination=%s cache bytes transferred=%d", bad, f.received)
	})
	t.Run("revoked-route", func(t *testing.T) {
		f := newExportRig(t)
		x := f.prepare(t)
		selected := f.access
		f.access.Endpoint.SSHHost = "different"
		_, err := f.Deliver(t.Context(), f.work, selected, x)
		if err == nil || f.contacts != 0 {
			t.Fatalf("changed destination contacts=%d", f.contacts)
		}
		t.Logf("revoked route contacts=%d", f.contacts)
	})
	t.Run("destination-denial", func(t *testing.T) {
		f := newExportRig(t)
		x := f.prepare(t)
		f.site.access.Policy.AllowSource = func(context.Context, ft.Material) error { return errExport }
		_, err := f.Deliver(t.Context(), f.work, f.access, x)
		if !errors.Is(err, errExport) || f.contacts != 0 {
			t.Fatal("destination denial bypassed")
		}
		t.Logf("destination denied contacts=%d", f.contacts)
	})
	t.Run("denied-content", func(t *testing.T) {
		f := newExportRig(t)
		x := f.prepare(t)
		f.deny = true
		_, err := f.Deliver(t.Context(), f.work, f.access, x)
		if !errors.Is(err, errExport) || f.contacts != 0 {
			t.Fatal("disclosed revoked member")
		}
		t.Logf("denied contacts=%d", f.contacts)
	})
	for _, name := range []string{"altered-transfer", "interrupted-recovery"} {
		t.Run(name, func(t *testing.T) {
			f := newExportRig(t)
			x := f.prepare(t)
			f.cut = name == "interrupted-recovery"
			f.alter = !f.cut
			_, err := f.Deliver(t.Context(), f.work, f.access, x)
			if err == nil || !errors.Is(err, ErrExportUncertain) || f.contacts != 1 {
				t.Fatalf("failed transfer: %v", err)
			}
			entries, err := os.ReadDir(f.site.access.Policy.Tool.CacheRoot)
			exportOK(t, err)
			if len(entries) != 0 {
				t.Fatal("partial generation")
			}
			t.Logf("cache after rejection=%d contacts=%d", len(entries), f.contacts)
			if f.cut {
				f.cut = false
				f.deliver(t, x)
			}
		})
	}
	t.Run("changed-destination-pin", func(t *testing.T) {
		f := newExportRig(t)
		x := f.prepare(t)
		before := f.site
		f.Restrictions = &before
		f.site.access.Policy.Tool.ClosureSHA256 = sum([]byte("different authorized digest"))
		_, err := f.Deliver(t.Context(), f.work, f.access, x)
		if !errors.Is(err, errExport) || f.contacts != 1 || f.received != 0 {
			t.Fatalf("disclosed to conflicting receiver: %v", err)
		}
		t.Logf("contacts=%d denied transfer bytes=%d", f.contacts, f.received)
	})
	t.Run("lost-acknowledgement", func(t *testing.T) {
		f := newExportRig(t)
		x := f.prepare(t)
		f.lostAck = true
		_, err := f.Deliver(t.Context(), f.work, f.access, x)
		if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, ErrExportUncertain) || f.contacts != 1 ||
			f.received == 0 {
			t.Fatalf("lost acknowledgement: %v contacts=%d", err, f.contacts)
		}
		f.received = 0
		f.lostAck = false
		f.deliver(t, x)
		if f.received != 0 || f.contacts != 2 {
			t.Fatal("published generation transferred again")
		}
	})
	t.Run("private-writes", func(t *testing.T) {
		f := newExportRig(t)
		x := f.prepare(t)
		c := f.deliver(t, x)
		first := f.attempt(t, c, "one")
		second := f.attempt(t, c, "two")
		exportOK(t, os.WriteFile(filepath.Join(first.Cache, "private"), []byte("attempt"), 0600))
		if _, err := os.Stat(
			filepath.Join(second.Cache, "private"),
		); !errors.Is(err, os.ErrNotExist) || first.Mounts[0] != second.Mounts[0] ||
			first.Mounts[0] != c.LockedSource {
			t.Fatal("attempt isolation failed")
		}
		t.Logf(
			"cache shared read-only=%s private writes=%t",
			filepath.Base(c.LockedSource),
			first.Cache != second.Cache,
		)
	})
}

func (f *exportRig) attempt(t *testing.T, c ft.ToolConfig, id string) ft.Environment {
	t.Helper()
	m := &wire.Manifest{
		Pins:                f.req.Pins,
		Tree:                ".",
		InstalledTreeSha256: sum([]byte("installed")),
		Tool:                &wire.Tool{ClosureSha256: c.ClosureSHA256, Cache: wire.Cache_CACHE_ATTEMPT},
		Gate:                &wire.Gate{StepBase: "base"},
		Comparison:          &wire.Comparison{Base: &pb.FleetRevision{Commit: "base"}},
	}
	digest, err := ft.ManifestSHA256(m)
	exportOK(t, err)
	fence := &wire.Fence{
		Machine:         f.access.Endpoint.Worker.Machine,
		BoardGeneration: proto.Uint64(1),
		RequestId:       "job",
		BoardId:         "board",
		RulingId:        "rule",
		GrantId:         "grant",
		LeaseId:         "lease",
		HolderId:        "holder",
		AttemptId:       id,
		ManifestSha256:  digest,
	}
	root := t.TempDir()
	mkdir := func(name string) string {
		path := filepath.Join(root, name)
		exportOK(t, os.Mkdir(path, 0700))
		return path
	}
	installed := ft.Installed{
		Workspace:  ft.Workspace{Root: root, Plan: ft.Plan{Manifest: m, Fence: fence}, Policy: ft.Policy{Tool: c}},
		TreeSHA256: m.InstalledTreeSha256,
		Home:       mkdir("home"),
		Temp:       mkdir("tmp"),
		Reports:    mkdir("reports"),
		Tree:       mkdir("tree"),
	}
	exportOK(t, os.WriteFile(filepath.Join(installed.Tree, "devenv.lock"), []byte("locked"), 0600))
	env, err := ft.NewTools(ft.Hooks{}).Resolve(t.Context(), installed)
	exportOK(t, err)
	if env.Variables["APPROVED"] != "yes" || env.Variables["ORRERY_GATE_BASE"] != "base" {
		t.Fatal("lost approved environment")
	}
	return env
}
