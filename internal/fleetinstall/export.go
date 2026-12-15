package fleetinstall

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	pb "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

var _ Exports = (*Exporter)(nil)

// ToolMaterial separates disclosure of built bytes from source and input grants.
const ToolMaterial ft.MaterialUse = "tool"

// ErrExportUncertain requires reconciliation with the owner before further delivery.
var ErrExportUncertain = errors.New("export delivery uncertain")

var errExport = errors.New("unapproved locked export")

// BuildInputs comes from authenticated work and release policy. Store maps
// absolute store paths to independently approved SHA256 hashes of their NARs.
// Files names entry inputs relative to the selected tree, including the lock.
type BuildInputs struct {
	Files                        []string
	FileSHA256, Environment      map[string]string
	Requisites                   []string // additional approved runtime roots in Store
	lock, runnerSHA256           string
	Store                        map[string]string
	RegistrationSHA256           string
	registration                 string
	NixSHA256                    string // released nix-store executable
	Nix, Devenv, Bash, Coreutils string
}

// ExportServices runs under the eligible build identity. Root is private to
// that service. Exchange opens only the authenticated selected route and
// runs the callback once, and closes both ends on cancellation. Pair it
// with ServeExport on the owner. The expected pins travel independently.
type ExportServices struct {
	Root string
	Work interface {
		BindProfile(context.Context, fleet.Binding) (*pb.FleetRequest, fleet.Profile, error)
	}
	Snapshots    fleet.Snapshotter
	Runtime      VerifyRuntime
	Inputs       func(context.Context, *pb.FleetRequest, Runtime) (BuildInputs, error)
	Authority    ft.Authority
	Restrictions ft.Authority // destination restrictions before opening the data route
	Exchange     func(context.Context, ft.Execution, ft.Endpoint, func(io.ReadWriter) error) error
}

// Exporter implements the locked build and delivery ports.
type Exporter struct {
	ExportServices
	build func(context.Context, string, Runtime, BuildInputs) error
}

// NewExports binds the private build service without evaluating a project.
func NewExports(services ExportServices) (*Exporter, error) {
	if !filepath.IsAbs(services.Root) || services.Root == "/" || Missing(services.Work) ||
		Missing(services.Snapshots) || services.Runtime == nil ||
		services.Inputs == nil ||
		Missing(services.Authority) ||
		Missing(services.Restrictions) ||
		services.Exchange == nil {
		return nil, errExport
	}
	return &Exporter{services, buildDevenv}, nil
}

func sum(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// Prepare builds the exact approved entry and measures it before publication.
func (s Exporter) Prepare(
	ctx context.Context,
	binding fleet.Binding,
	release Runtime,
	policy ft.Policy,
) (result LockedExport, retErr error) {
	req, profile, err := s.Work.BindProfile(ctx, binding)
	if err != nil {
		return result, fmt.Errorf("bind build: %w", err)
	}
	cfg := policy.Tool
	if !approvedTool(req, cfg) || !validBuild(policy, release, req) {
		return result, errExport
	}
	current, err := s.Runtime(ctx, release.Commit)
	if err != nil || !sameRelease(current, release) || !privateBuildRoot(s.Root) {
		return result, errors.Join(errExport, err)
	}
	inputs, err := s.Inputs(ctx, req, release)
	if err != nil {
		return result, fmt.Errorf("authorize build inputs: %w", err)
	}
	dir, err := os.MkdirTemp(s.Root, ".build-")
	if err != nil {
		return result, fmt.Errorf("private build: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, removeBuild(dir)) }()
	if stageErr := s.stage(ctx, dir, binding, req, profile, policy, inputs.Files); stageErr != nil {
		return result, stageErr
	}
	if inputs.FileSHA256 != nil {
		for _, name := range inputs.Files {
			data, readErr := os.ReadFile(filepath.Clean(filepath.Join(dir, "work", name)))
			if readErr != nil || sum(data) != inputs.FileSHA256[name] {
				return result, errors.Join(errExport, readErr)
			}
		}
	}
	inputs.lock = profile.Toolchain.Lock
	if err = s.build(ctx, dir, release, inputs); err != nil {
		return result, fmt.Errorf("isolated devenv: %w", err)
	}
	return s.publish(ctx, dir, req, release.Commit, policy)
}

func (s Exporter) publish(
	ctx context.Context,
	dir string,
	req *pb.FleetRequest,
	commit string,
	policy ft.Policy,
) (LockedExport, error) {
	var result LockedExport
	cfg := policy.Tool
	cfg.LockedSource = filepath.Join(dir, "export")
	digest, err := ft.MeasureClosure(ctx, cfg.LockedSource, cfg)
	if err != nil || cfg.ClosureSHA256 != "" && digest != cfg.ClosureSHA256 {
		return result, errors.Join(errExport, err)
	}
	cfg.ClosureSHA256 = digest
	if authorizeTreeErr := authorizeTree(ctx, policy, req, cfg.LockedSource); authorizeTreeErr != nil {
		return result, authorizeTreeErr
	}
	cfg.CacheRoot = s.Root
	if err = ft.PublishExport(ctx, &cfg); err != nil {
		return result, fmt.Errorf("publish approved export: %w", err)
	}
	revision, err := exportRevision(req, commit, cfg)
	return LockedExport{Revision: revision, Tool: cfg}, err
}

func privateBuildRoot(path string) bool {
	actual, err := filepath.EvalSymlinks(path)
	if err != nil || actual != path {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir() && info.Mode().Perm() == privateDir
}

func sameRelease(left, right Runtime) bool {
	return left.Commit == right.Commit && left.Helper == right.Helper && left.Provisioner == right.Provisioner &&
		proto.Equal(left.Pins.Runner, right.Pins.Runner) && proto.Equal(left.Pins.Helper, right.Pins.Helper) &&
		proto.Equal(left.Pins.Policy, right.Pins.Policy) && proto.Equal(left.Pins.Capabilities, right.Pins.Capabilities)
}

func validBuild(policy ft.Policy, release Runtime, req *pb.FleetRequest) bool {
	return policy.AllowSource != nil && release.Commit != "" && proto.Equal(release.Pins.Runner, policy.Tool.Runner) &&
		proto.Equal(
			release.Pins.Capabilities,
			req.GetPins().GetCapabilities(),
		) && proto.Equal(release.Pins.Policy, req.GetPins().GetPolicy())
}

// Nix canonicalizes output directories to read-only. Only restore owner
// access in the disposable tree after all sandbox processes have drained.
func removeBuild(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open private build for cleanup: %w", err)
	}
	walkErr := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if modeErr := root.Chmod(name, privateDir); modeErr != nil {
				return fmt.Errorf("restore cleanup access: %w", modeErr)
			}
		}
		return nil
	})
	return errors.Join(walkErr, root.Close(), os.RemoveAll(dir))
}

func approvedTool(req *pb.FleetRequest, cfg ft.ToolConfig) bool {
	pins := req.GetPins()
	return req.GetRequestId() != "" && pins.GetCodeRevision().GetCommit() != "" && pins.GetProfile() != "" &&
		cfg.Project != "" && cfg.TrustDomain != "" && cfg.Entry == lockedToolEntry && pins.GetToolEntry() == cfg.Entry &&
		cfg.LockSHA256 != "" && pins.GetLockSha256() == cfg.LockSHA256 && cfg.Runner.GetSha256() != "" && proto.Equal(pins.GetRunner(), cfg.Runner)
}

func exportRevision(req *pb.FleetRequest, commit string, cfg ft.ToolConfig) (string, error) {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("pin request: %w", err)
	}
	key, err := json.Marshal([]string{commit, sum(data), cfg.Project, cfg.TrustDomain, cfg.ClosureSHA256})
	if err != nil {
		return "", fmt.Errorf("pin export: %w", err)
	}
	return commit + "." + sum(key), nil
}

func (s Exporter) stage(
	ctx context.Context,
	dir string,
	binding fleet.Binding,
	req *pb.FleetRequest,
	profile fleet.Profile,
	policy ft.Policy,
	names []string,
) error {
	sel := binding.Selection
	sel.RequiredProfile = req.Pins.Profile
	snap, err := s.Snapshots.Snapshot(ctx, fleet.SnapshotRequest{Selection: sel, Tree: profile.Tree,
		Approve: func(ctx context.Context, obj fleet.SnapshotObject) error {
			return policy.AllowSource(ctx, ft.Material{Use: ft.Code, Object: obj})
		}})
	if err != nil || !proto.Equal(snap.Code, req.Pins.CodeRevision) ||
		!proto.Equal(snap.Declaration, req.Pins.Declaration) ||
		!reflect.DeepEqual(snap.Profile, profile) {
		return errors.Join(errExport, err)
	}
	files := make(map[string]fleet.SnapshotObject)
	for _, obj := range snap.Files {
		name, relErr := filepath.Rel(profile.Tree, obj.Path)
		if relErr != nil {
			return fmt.Errorf("resolve entry: %w", relErr)
		}
		files[name] = obj
	}
	if !slices.Contains(names, profile.Toolchain.Lock) || profile.Toolchain.Entry != policy.Tool.Entry ||
		filepath.Join(profile.Tree, profile.Toolchain.Lock) != req.Pins.LockPath {
		return errExport
	}
	return writeInputs(dir, sel.CodeCommit, profile.Toolchain.Lock, policy.Tool.LockSHA256, names, files)
}

func writeInputs(dir, commit, lock, digest string, names []string, files map[string]fleet.SnapshotObject) error {
	for _, name := range names {
		obj, ok := files[name]
		if !ok || !fs.ValidPath(name) || name == "." || obj.Commit != commit || obj.Kind != "blob" ||
			name == lock && sum(obj.Data) != digest {
			return errExport
		}
		if name == lock {
			if err := os.WriteFile(filepath.Join(dir, "entry-lock"), obj.Data, privateFile); err != nil {
				return fmt.Errorf("protect lock: %w", err)
			}
		}
		target := filepath.Join(dir, "work", name)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return fmt.Errorf("stage entry parent: %w", err)
		}
		if err := os.WriteFile(target, obj.Data, privateFile|fs.FileMode(obj.Mode&execBits)); err != nil {
			return fmt.Errorf("stage entry: %w", err)
		}
	}
	return nil
}

func authorizeTree(ctx context.Context, policy ft.Policy, req *pb.FleetRequest, root string) (retErr error) {
	if policy.AllowSource == nil {
		return errExport
	}
	tree, openErr := os.OpenRoot(root)
	if openErr != nil {
		return fmt.Errorf("open export: %w", openErr)
	}
	defer func() { retErr = errors.Join(retErr, tree.Close()) }()
	err := fs.WalkDir(tree.FS(), ".", func(path string, member fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		info, err := member.Info()
		if err != nil {
			return fmt.Errorf("inspect disclosure: %w", err)
		}
		obj := fleet.SnapshotObject{
			Commit: req.Pins.CodeRevision.Commit,
			Path:   path,
			Kind:   "tool",
			Mode:   uint32(info.Mode()),
		}
		switch {
		case member.IsDir():
		case member.Type() == os.ModeSymlink:
			var link string
			link, err = tree.Readlink(path)
			obj.Data = []byte(link)
		case member.Type().IsRegular():
			obj.Data, err = tree.ReadFile(path)
		default:
			return errExport
		}
		if err != nil {
			return fmt.Errorf("read disclosure: %w", err)
		}
		return policy.AllowSource(ctx, ft.Material{Use: ToolMaterial, Object: obj})
	})
	if err != nil {
		return fmt.Errorf("tool disclosure: %w", err)
	}
	return nil
}

// Deliver rechecks the grant and each member before opening the selected route.
func (s Exporter) Deliver(
	ctx context.Context,
	execution ft.Execution,
	access ft.Access,
	prepared LockedExport,
) (ft.ToolConfig, error) {
	var empty ft.ToolConfig
	req, _, err := s.Work.BindProfile(ctx, execution.Binding)
	cfg := prepared.Tool
	commit, _, ok := strings.Cut(prepared.Revision, ".")
	if err != nil || !ok || !proto.Equal(req, execution.Grant.Request) || !approvedTool(req, cfg) {
		return empty, errors.Join(errExport, err)
	}
	revision, err := exportRevision(req, commit, cfg)
	if err != nil || revision != prepared.Revision || cfg.CacheRoot != s.Root || !ft.PublishedExport(cfg) {
		return empty, errExport
	}
	digest, err := ft.MeasureClosure(ctx, cfg.LockedSource, cfg)
	if err != nil || digest != cfg.ClosureSHA256 {
		return empty, errors.Join(errExport, err)
	}
	current, err := s.current(ctx, execution, access, cfg, commit)
	if err != nil {
		return empty, err
	}
	if authorizeTreeErr := authorizeTree(ctx, current.Policy, req, cfg.LockedSource); authorizeTreeErr != nil {
		return empty, authorizeTreeErr
	}
	current, err = s.current(ctx, execution, access, cfg, commit)
	if err != nil {
		return empty, err
	}
	return s.transfer(ctx, execution, current.Endpoint, cfg)
}

func (s Exporter) transfer(
	ctx context.Context,
	execution ft.Execution,
	endpoint ft.Endpoint,
	cfg ft.ToolConfig,
) (ft.ToolConfig, error) {
	var dest ft.ToolConfig
	err := s.Exchange(ctx, execution, endpoint, func(stream io.ReadWriter) error {
		if Missing(stream) {
			return errExport
		}
		decoder := json.NewDecoder(io.LimitReader(stream, ft.MaxFrameBytes))
		decoder.DisallowUnknownFields()
		var reply exportReply
		if err := decoder.Decode(&reply); err != nil {
			return fmt.Errorf("read destination: %w", err)
		}
		if !reply.matches(cfg) {
			return errExport
		}
		if reply.Need {
			if err := writeExport(ctx, stream, cfg.LockedSource); err != nil {
				return err
			}
			reply = exportReply{}
			if err := decoder.Decode(&reply); err != nil {
				return fmt.Errorf("read publication receipt: %w", err)
			}
		}
		if reply.Need || !reply.matches(cfg) || !filepath.IsAbs(reply.CacheRoot) || !filepath.IsAbs(reply.Source) ||
			!filepath.IsAbs(reply.Provisioner) {
			return errExport
		}
		dest = cfg
		dest.CacheRoot = reply.CacheRoot
		dest.LockedSource = reply.Source
		dest.Provisioner = reply.Provisioner
		return nil
	})
	if err != nil || dest.LockedSource == "" || ctx.Err() != nil {
		return ft.ToolConfig{}, errors.Join(ErrExportUncertain, err, ctx.Err())
	}
	return dest, nil
}

// Only the owner sends control records. It either asks for a matching
// archive or acknowledges a remeasured generation on the private stream.
type exportReply struct {
	Need        bool   `json:"need"`
	Digest      string `json:"digest"`
	Project     string `json:"project"`
	Domain      string `json:"domain"`
	Source      string `json:"source"`
	CacheRoot   string `json:"cacheRoot"`
	Provisioner string `json:"provisioner"`
}

func (reply exportReply) matches(cfg ft.ToolConfig) bool {
	return reply.Digest == cfg.ClosureSHA256 && reply.Project == cfg.Project && reply.Domain == cfg.TrustDomain
}

// ServeExport handles one authenticated stream for the independent local grant.
// The route owner closes the stream on return, disconnect or cancellation.
func ServeExport(ctx context.Context, site ft.Authority, execution ft.Execution, stream io.ReadWriter) error {
	if Missing(stream) || Missing(site) {
		return errExport
	}
	cfg, err := receiveExport(ctx, site, execution, stream)
	if err != nil {
		return err
	}
	return sendReply(stream, cfg, false)
}

func sendReply(stream io.Writer, cfg ft.ToolConfig, need bool) error {
	reply := exportReply{Digest: cfg.ClosureSHA256, Project: cfg.Project, Domain: cfg.TrustDomain, Need: need}
	if !need {
		reply.Source = cfg.LockedSource
		reply.CacheRoot = cfg.CacheRoot
		reply.Provisioner = cfg.Provisioner
	}
	if err := json.NewEncoder(stream).Encode(reply); err != nil {
		return fmt.Errorf("send export receipt: %w", err)
	}
	return nil
}

func sameTool(cfg, other ft.ToolConfig) bool {
	return cfg.Project == other.Project && cfg.TrustDomain == other.TrustDomain && cfg.Entry == other.Entry &&
		cfg.LockSHA256 == other.LockSHA256 &&
		cfg.ClosureSHA256 == other.ClosureSHA256 &&
		proto.Equal(cfg.Runner, other.Runner) &&
		maps.Equal(cfg.Environment, other.Environment)
}

func (s Exporter) current(
	ctx context.Context,
	execution ft.Execution,
	access ft.Access,
	cfg ft.ToolConfig,
	commit string,
) (ft.Access, error) {
	release, err := s.Runtime(ctx, commit)
	if err != nil || release.Commit != commit || !proto.Equal(release.Pins.Runner, cfg.Runner) {
		return ft.Access{}, errors.Join(errExport, err)
	}
	now, err := s.Authority.Current(ctx, execution.Grant, execution.Route)
	if err != nil || !sameTool(cfg, now.Policy.Tool) || !validBuild(now.Policy, release, execution.Grant.Request) ||
		!fleetinventory.SameBinding(access.Endpoint.Worker, now.Endpoint.Worker) ||
		access.Endpoint.Local != now.Endpoint.Local ||
		access.Endpoint.SSHHost != now.Endpoint.SSHHost ||
		!proto.Equal(access.Endpoint.Helper, now.Endpoint.Helper) ||
		!routeMatches(execution, now) {
		return ft.Access{}, errors.Join(errExport, err)
	}
	return s.restricted(ctx, execution, now)
}

func (s Exporter) restricted(ctx context.Context, execution ft.Execution, now ft.Access) (ft.Access, error) {
	site, err := s.Restrictions.Current(ctx, execution.Grant, execution.Route)
	if err != nil || !fleetinventory.SameBinding(site.Endpoint.Worker, now.Endpoint.Worker) ||
		!sameTool(
			site.Policy.Tool,
			now.Policy.Tool,
		) || site.Policy.AllowSource == nil || !routeMatches(execution, site) {
		return ft.Access{}, errors.Join(errExport, err)
	}
	allow := now.Policy.AllowSource
	now.Policy.AllowSource = func(ctx context.Context, m ft.Material) error {
		if grantErr := allow(ctx, m); grantErr != nil {
			return fmt.Errorf("grant disclosure: %w", grantErr)
		}
		if siteErr := site.Policy.AllowSource(ctx, m); siteErr != nil {
			return fmt.Errorf("destination disclosure: %w", siteErr)
		}
		return nil
	}
	return now, nil
}

func writeExport(ctx context.Context, out io.Writer, root string) (retErr error) {
	tw := tar.NewWriter(out)
	tree, openErr := os.OpenRoot(root)
	if openErr != nil {
		return fmt.Errorf("open export: %w", openErr)
	}
	defer func() { retErr = errors.Join(retErr, tree.Close()) }()
	err := fs.WalkDir(tree.FS(), ".", func(path string, member fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		if err = ctx.Err(); err != nil {
			return fmt.Errorf("pack export: %w", err)
		}
		info, err := member.Info()
		if err != nil {
			return fmt.Errorf("inspect export: %w", err)
		}
		header := &tar.Header{Name: path, Mode: int64(info.Mode().Perm())}
		switch {
		case member.IsDir():
			header.Typeflag = tar.TypeDir
		case member.Type() == os.ModeSymlink:
			header.Typeflag = tar.TypeSymlink
			header.Linkname, err = tree.Readlink(path)
			if err != nil {
				return fmt.Errorf("read export link: %w", err)
			}
		case member.Type().IsRegular():
			header.Typeflag = tar.TypeReg
			header.Size = info.Size()
		default:
			return errExport
		}
		if err = tw.WriteHeader(header); err != nil {
			return fmt.Errorf("pack member: %w", err)
		}
		if header.Typeflag != tar.TypeReg {
			return nil
		}
		return packFile(tree, path, tw)
	})
	return errors.Join(err, tw.Close())
}

func routeMatches(execution ft.Execution, access ft.Access) bool {
	return !access.Endpoint.Worker.Controller && access.Endpoint.Worker.Worker &&
		access.Candidate.Route == execution.Route && access.Candidate.RequestID == execution.Grant.Request.GetRequestId() &&
		proto.Equal(access.Candidate.Destination, access.Endpoint.Worker.Machine)
}

func localTool(execution ft.Execution, access ft.Access) bool {
	cfg := access.Policy.Tool
	return approvedTool(execution.Grant.Request, cfg) && cfg.ClosureSHA256 != "" && filepath.IsAbs(cfg.CacheRoot) &&
		routeMatches(execution, access)
}

// The site supplies independent pins
// and private paths from its current grant, never from the incoming archive.
func receiveExport(
	ctx context.Context,
	site ft.Authority,
	execution ft.Execution,
	in io.ReadWriter,
) (result ft.ToolConfig, retErr error) {
	access, err := site.Current(ctx, execution.Grant, execution.Route)
	cfg := access.Policy.Tool
	if err != nil || !localTool(execution, access) {
		return result, errors.Join(errExport, err)
	}
	cfg.LockedSource = ""
	hit, err := ft.CachedExport(ctx, &cfg)
	if err != nil {
		return result, fmt.Errorf("verify existing generation: %w", err)
	}
	if hit {
		if authorizeTreeErr := authorizeTree(
			ctx,
			access.Policy,
			execution.Grant.Request,
			cfg.LockedSource,
		); authorizeTreeErr != nil {
			return result, authorizeTreeErr
		}
		return cfg, nil
	}
	if sendErr := sendReply(in, cfg, true); sendErr != nil {
		return result, sendErr
	}
	return receiveCold(ctx, site, execution, in, access)
}

func receiveCold(
	ctx context.Context,
	site ft.Authority,
	execution ft.Execution,
	in io.Reader,
	access ft.Access,
) (result ft.ToolConfig, retErr error) {
	cfg := access.Policy.Tool
	stage, err := os.MkdirTemp(cfg.CacheRoot, ".receive-")
	if err != nil {
		return result, fmt.Errorf("stage delivery: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	if unpackErr := unpack(ctx, stage, in); unpackErr != nil {
		return result, unpackErr
	}
	cfg.LockedSource = stage
	digest, err := ft.MeasureClosure(ctx, stage, cfg)
	if err != nil || digest != cfg.ClosureSHA256 {
		return result, errors.Join(errExport, err)
	}
	fresh, err := site.Current(ctx, execution.Grant, execution.Route)
	if err != nil || !localTool(execution, fresh) || !sameTool(cfg, fresh.Policy.Tool) ||
		cfg.CacheRoot != fresh.Policy.Tool.CacheRoot ||
		!fleetinventory.SameBinding(access.Endpoint.Worker, fresh.Endpoint.Worker) {
		return result, errors.Join(errExport, err)
	}
	if authorizeTreeErr := authorizeTree(ctx, fresh.Policy, execution.Grant.Request, stage); authorizeTreeErr != nil {
		return result, authorizeTreeErr
	}
	if err = ft.PublishExport(ctx, &cfg); err != nil {
		return result, fmt.Errorf("install delivery: %w", err)
	}
	return cfg, nil
}

func unpack(ctx context.Context, stage string, in io.Reader) (retErr error) {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return fmt.Errorf("open stage: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	tr := tar.NewReader(in)
	for {
		header, readErr := tr.Next()
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("receive member: %w", readErr)
		}
		if !fs.ValidPath(header.Name) || header.Name == "." || ctx.Err() != nil {
			return errExport
		}
		if unpackMemberErr := unpackMember(root, header, tr); unpackMemberErr != nil {
			return fmt.Errorf("receive bytes: %w", unpackMemberErr)
		}
	}
}

func unpackMember(root *os.Root, header *tar.Header, reader io.Reader) error {
	switch header.Typeflag {
	case tar.TypeDir:
		if err := root.Mkdir(header.Name, privateDir); err != nil {
			return fmt.Errorf("receive directory: %w", err)
		}
		return nil
	case tar.TypeSymlink:
		if err := root.Symlink(header.Linkname, header.Name); err != nil {
			return fmt.Errorf("receive link: %w", err)
		}
		return nil
	case tar.TypeReg:
		file, err := root.OpenFile(
			header.Name,
			os.O_CREATE|os.O_EXCL|os.O_WRONLY,
			privateFile|fs.FileMode(header.Mode&execBits),
		)
		if err != nil {
			return fmt.Errorf("create member: %w", err)
		}
		_, err = io.CopyN(file, reader, header.Size)
		if err == nil {
			err = file.Chmod(fs.FileMode(header.Mode & int64(fs.ModePerm)))
		}
		return errors.Join(err, file.Close())
	default:
		return errExport
	}
}

const (
	lockedToolEntry = "devenv"
	execBits        = 0o111
	privateDir      = 0o700
	privateFile     = 0o600
	setEnv          = "--setenv"
	shellFile       = "devenv-env"
)

func storeName(path string) bool {
	return filepath.Dir(path) == "/nix/store" && filepath.Clean(path) == path && !strings.ContainsAny(path, " \r\n\t:")
}

func buildDevenv(ctx context.Context, dir string, release Runtime, seed BuildInputs) error {
	if os.Geteuid() == 0 {
		return errors.New("refuse privileged evaluation")
	}
	seed.runnerSHA256 = release.Pins.Runner.GetSha256()
	for _, path := range slices.Concat([]string{seed.Nix, seed.Bash, seed.Coreutils, seed.Devenv}, seed.Requisites) {
		if !storeName(path) || seed.Store[path] == "" {
			return errExport
		}
	}
	seed.registration = filepath.Join(filepath.Dir(filepath.Dir(release.Helper)), "share/orrery/fleet-registration")
	db, err := seedStore(ctx, dir, seed)
	if err != nil {
		return err
	}
	run := func(stdin io.Reader, args ...string) ([]byte, error) {
		return privateNix(ctx, dir, release.Provisioner, seed, stdin, args...)
	}
	nix := seed.Nix + "/bin/nix-store"
	if _, err = run(bytes.NewReader(db), nix, "--load-db"); err != nil {
		return err
	}
	return evaluate(dir, seed, run)
}

func evaluate(dir string, seed BuildInputs, run func(io.Reader, ...string) ([]byte, error)) error {
	snapshot, err := run(nil, seed.Devenv+"/bin/devenv", "--offline", "--no-eval-cache", "print-dev-env")
	if err != nil {
		return err
	}
	if !bytes.Contains(snapshot, []byte("\nPATH='")) {
		return errors.New("missing locked shell PATH")
	}
	_, tail, ok := strings.Cut(string(snapshot), "\nout='")
	output, _, end := strings.Cut(tail, "'\n")
	if !ok || !end || !storeName(output) {
		return errors.New("missing shell output")
	}
	query := []string{seed.Nix + "/bin/nix-store", "--query", "--requisites", output, seed.Bash, seed.Coreutils}
	if len(seed.Environment) > 0 {
		// Never export the raw shell (hooks, temporary paths, ambient variables)
		// or a project-selected output. Require the pinned projection to be
		// present in the evaluated shell and query only its approved roots.
		snapshot, err = projectShell(snapshot, seed.Environment)
		if err != nil {
			return err
		}
		query = []string{seed.Nix + "/bin/nix-store", "--query", "--requisites", seed.Bash, seed.Coreutils}
	}
	paths, err := run(nil, slices.Concat(query, seed.Requisites)...)
	if err != nil {
		return err
	}
	return restrictStore(dir, seed, snapshot, strings.Fields(string(paths)))
}

func projectShell(snapshot []byte, environment map[string]string) ([]byte, error) {
	if environment["PATH"] == "" {
		return nil, errExport
	}
	lines := strings.Split(string(snapshot), "\n")
	var result strings.Builder
	for _, key := range slices.Sorted(maps.Keys(environment)) {
		value := environment[key]
		if strings.ContainsAny(value, "'\n") || key == "" || strings.ContainsAny(key, " =\n") {
			return nil, errExport
		}
		assignment := key + "='" + value + "'"
		if key == "PATH" {
			if !containsTools(lines, value) {
				return nil, errExport
			}
		} else if !slices.Contains(lines, assignment) {
			return nil, errExport
		}
		result.WriteString(assignment + "\nexport " + key + "\n")
	}
	return []byte(result.String()), nil
}

func containsTools(lines []string, paths string) bool {
	for _, line := range lines {
		if len(line) > 6 && strings.HasPrefix(line, "PATH='") && strings.HasSuffix(line, "'") {
			actual := strings.Split(line[6:len(line)-1], ":")
			for _, path := range strings.Split(paths, ":") {
				if !slices.Contains(actual, path) {
					return false
				}
			}
			return true
		}
	}
	return false
}

func verifyCopiedNAR(ctx context.Context, dir, nix, nixDigest, target, expected string) error {
	hash := sha256.New()
	cmd, openErr := pinnedCommand(ctx, nix, nixDigest, []string{"--dump", target})
	if openErr != nil {
		return openErr
	}
	cmd.Dir = dir
	cmd.Env = []string{
		"HOME=" + dir,
		"NIX_REMOTE=local",
		"NIX_STATE_DIR=" + filepath.Join(dir, "state"),
		"NIX_CONF_DIR=" + dir,
	}
	cmd.Stdout = hash
	if err := runSeed(cmd); err != nil {
		return fmt.Errorf("measure NAR %s: %w", target, err)
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != expected {
		return fmt.Errorf("unapproved NAR %s: %w", target, errExport)
	}
	return nil
}

func seedStore(ctx context.Context, dir string, seed BuildInputs) ([]byte, error) {
	store := filepath.Join(dir, "nix/store")
	if err := os.MkdirAll(store, 0700); err != nil {
		return nil, fmt.Errorf("private store: %w", err)
	}
	paths := slices.Sorted(maps.Keys(seed.Store))
	nix := seed.Nix + "/bin/nix-store"
	for _, path := range paths {
		if !storeName(path) {
			return nil, errExport
		}
		target := filepath.Join(store, filepath.Base(path))
		if err := copyObject(path, target); err != nil {
			return nil, err
		}
		if err := verifyCopiedNAR(ctx, dir, nix, seed.NixSHA256, target, seed.Store[path]); err != nil {
			return nil, err
		}
	}
	if !immutableFile(seed.registration, false) {
		return nil, errExport
	}
	db, err := os.ReadFile(filepath.Clean(seed.registration))
	if err != nil || sum(db) != seed.RegistrationSHA256 {
		return nil, errors.Join(errExport, err)
	}
	return db, nil
}

func copyObject(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("inspect seed: %w", err)
	}
	if info.IsDir() {
		if err = os.CopyFS(dst, os.DirFS(src)); err != nil {
			return fmt.Errorf("copy seed: %w", err)
		}
		return nil
	}
	if info.Mode().Type() == os.ModeSymlink {
		target, readErr := os.Readlink(src)
		if readErr != nil {
			return fmt.Errorf("read seed link: %w", readErr)
		}
		if linkErr := os.Symlink(target, dst); linkErr != nil {
			return fmt.Errorf("stage seed link: %w", linkErr)
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return errExport
	}
	in, err := os.Open(filepath.Clean(src))
	if err != nil {
		return fmt.Errorf("read seed: %w", err)
	}
	defer in.Close()
	out, err := os.OpenFile(filepath.Clean(dst), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|info.Mode()&0111)
	if err != nil {
		return fmt.Errorf("stage seed: %w", err)
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func privateNix(
	ctx context.Context,
	dir, runner string,
	seed BuildInputs,
	stdin io.Reader,
	argv ...string,
) ([]byte, error) {
	path := strings.Join(
		[]string{seed.Nix + "/bin", seed.Bash + "/bin", seed.Coreutils + "/bin", seed.Devenv + "/bin"},
		":",
	)
	args := []string{
		"--unshare-all", "--unshare-net", "--unshare-pid",
		"--unshare-user",
		"--disable-userns",
		"--die-with-parent",
		"--new-session",
		"--cap-drop",
		"ALL",
		"--clearenv",
		"--dev",
		"/dev",
		"--proc",
		"/proc",
		"--tmpfs",
		"/tmp",
		"--dir",
		"/home/attempt",
		"--dir",
		"/run",
		"--bind",
		filepath.Join(dir, "nix"),
		"/nix",
		"--bind",
		filepath.Join(dir, "work"),
		"/work",
		"--ro-bind",
		filepath.Join(dir, "entry-lock"),
		"/work/" + seed.lock,
		"--symlink",
		seed.Bash + "/bin/bash",
		"/bin/sh",
		setEnv,
		"PATH",
		path,
		setEnv,
		"HOME",
		"/home/attempt",
		setEnv,
		"USER",
		"attempt",
		setEnv,
		"NIX_REMOTE",
		"local",
		setEnv,
		"NIX_CONFIG",
		"experimental-features = nix-command flakes\nsandbox = false\nbuild-users-group =\n",
		"--chdir",
		"/work",
		"--",
	}
	cmd, openErr := pinnedCommand(ctx, runner, seed.runnerSHA256, slices.Concat(args, argv))
	if openErr != nil {
		return nil, openErr
	}
	defer cmd.ExtraFiles[0].Close()
	cmd.Env = []string{}
	cmd.Stdin = stdin
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("private %s: %w", argv[0], err)
	}
	return out, nil
}

// Moving a directory between parents updates its ".." entry. Give the
// private builder write access only for the move, before measuring the tree.
func moveRequisite(src, dst string) (retErr error) {
	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("inspect requisite: %w", err)
	}
	const ownerWrite = 0200
	if info.IsDir() && info.Mode().Perm()&ownerWrite == 0 {
		dir, openErr := os.Open(filepath.Clean(src))
		if openErr != nil {
			return fmt.Errorf("open requisite: %w", openErr)
		}
		defer func() { retErr = errors.Join(retErr, dir.Close()) }()
		if err = dir.Chmod(info.Mode().Perm() | ownerWrite); err != nil {
			return fmt.Errorf("allow requisite move: %w", err)
		}
		defer func() { retErr = errors.Join(retErr, dir.Chmod(info.Mode().Perm())) }()
	}
	if err = os.Rename(src, dst); err != nil {
		return fmt.Errorf("move requisite: %w", err)
	}
	return nil
}

func restrictStore(dir string, seed BuildInputs, snapshot []byte, paths []string) error {
	root := filepath.Join(dir, "export")
	bin := filepath.Join(root, "bin")
	store := filepath.Join(root, "nix/store")
	if err := os.MkdirAll(bin, 0700); err != nil {
		return fmt.Errorf("prepare bin: %w", err)
	}
	if err := os.MkdirAll(store, 0700); err != nil {
		return fmt.Errorf("prepare store: %w", err)
	}
	src := filepath.Join(dir, "nix/store")
	actual, err := filepath.EvalSymlinks(src)
	if err != nil || actual != src || len(paths) == 0 {
		return errExport
	}
	for _, path := range paths {
		if !storeName(path) {
			return errExport
		}
		name := filepath.Base(path)
		if err = moveRequisite(filepath.Join(src, name), filepath.Join(store, name)); err != nil {
			return fmt.Errorf("isolate requisite: %w", err)
		}
	}
	for name, target := range map[string]string{"bash": seed.Bash + "/bin/bash", "mv": seed.Coreutils + "/bin/mv", "env": seed.Coreutils + "/bin/env", "cat": seed.Coreutils + "/bin/cat"} {
		if err = os.Symlink(target, filepath.Join(bin, name)); err != nil {
			return fmt.Errorf("entry command: %w", err)
		}
	}
	if err = os.WriteFile(filepath.Join(root, shellFile), snapshot, 0600); err != nil {
		return fmt.Errorf("write snapshot: %w", err)
	}
	const offline = "#!/bin/sh\n[ \"$#\" = 1 ] && [ \"$1\" = print-dev-env ] || exit 1\nexec /tool/bin/cat /tool/devenv-env\n"
	if err = os.WriteFile(filepath.Join(bin, "devenv"), []byte(offline), privateDir); err != nil {
		return fmt.Errorf("offline entry: %w", err)
	}
	return nil
}

func packFile(tree *os.Root, path string, tw *tar.Writer) error {
	f, err := tree.Open(path)
	if err != nil {
		return fmt.Errorf("open member: %w", err)
	}
	defer f.Close()
	if _, err = io.Copy(tw, f); err != nil {
		return fmt.Errorf("pack bytes: %w", err)
	}
	return nil
}

func pinnedCommand(ctx context.Context, path, digest string, args []string) (*exec.Cmd, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errExport
	}
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("open approved executable: %w", err)
	}
	hash := sha256.New()
	if _, hashErr := io.Copy(hash, file); hashErr != nil || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
		return nil, errors.Join(errExport, hashErr, file.Close())
	}
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3")
	cmd.Dir = "/"
	cmd.Args = append([]string{path}, args...)
	cmd.ExtraFiles = []*os.File{file}
	return cmd, nil
}

func runSeed(cmd *exec.Cmd) error {
	defer cmd.ExtraFiles[0].Close()
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("dump seed: %w", err)
	}
	return nil
}

// Stage is the fixed builder's delivery handler. The controller supplies a
// one-use stream to the selected owner. Source paths stay on the builder.
func (s Exporter) Stage(ctx context.Context, in ft.Intent, access ft.Access) error {
	cfg := access.Policy.Tool
	if access.OpenExport == nil || !ft.MatchesGrant(in.Plan.Fence, in.Grant) ||
		in.Plan.Manifest.GetTool().GetClosureSha256() != cfg.ClosureSHA256 || in.CancelRequested ||
		!proto.Equal(in.Plan.Manifest.GetPins(), in.Grant.Request.GetPins()) {
		return errExport
	}
	cfg.CacheRoot = s.Root
	cfg.LockedSource = ""
	hit, err := ft.CachedExport(ctx, &cfg)
	if err != nil || !hit {
		return errors.Join(errExport, err)
	}
	runtime, err := s.Runtime(ctx, access.ReleaseCommit)
	if err != nil {
		return errors.Join(errExport, err)
	}
	revision, err := exportRevision(in.Grant.Request, runtime.Commit, cfg)
	if err != nil {
		return err
	}
	s.Exchange = func(_ context.Context, _ ft.Execution, _ ft.Endpoint, send func(io.ReadWriter) error) error {
		return access.OpenExport(send)
	}
	exec := ft.Execution{Binding: in.Binding, Grant: in.Grant, Route: in.Route}
	dest, err := s.Deliver(ctx, exec, access, LockedExport{Revision: revision, Tool: cfg})
	if err != nil {
		return err
	}
	return s.checkGeneration(ctx, exec, access, dest)
}

func (s Exporter) checkGeneration(ctx context.Context, exec ft.Execution, access ft.Access, dest ft.ToolConfig) error {
	site, err := s.Restrictions.Current(ctx, exec.Grant, exec.Route)
	if err != nil || !sameTool(dest, site.Policy.Tool) || !ft.GenerationMatches(dest) ||
		dest.CacheRoot != site.Policy.Tool.CacheRoot || dest.Provisioner != site.Policy.Tool.Provisioner ||
		!fleetinventory.SameBinding(site.Endpoint.Worker, access.Endpoint.Worker) || !routeMatches(exec, site) {
		return errExport
	}
	return nil
}
