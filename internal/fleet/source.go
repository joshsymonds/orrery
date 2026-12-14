package fleet

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

const (
	projectSource   = fleetv1.FleetSource_FLEET_SOURCE_PROJECT
	installedSource = fleetv1.FleetSource_FLEET_SOURCE_INSTALLED
	originSource    = fleetv1.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY
)

// LocalResolver reads the controller's repository with an empty ambient
// environment by default. An authenticated origin can supply its own host.
type LocalResolver struct{ origin hostexec.Host }

// OnOrigin uses the authenticated repository host for both Git and file
// reads. Never interpret a remote checkout path on the controller.
func OnOrigin(host hostexec.Host) LocalResolver { return LocalResolver{origin: host} }

func (resolver LocalResolver) reader(common string) objectReader {
	host := resolver.origin
	if _, local := host.(*hostexec.Local); local || host == nil {
		host = &hostexec.Local{Environ: []string{}}
	}
	return objectReader{common: common, host: host}
}

// CheckWorktree verifies both sides of the Git registration. Checking only
// the common directory reported by a copied .git marker is insufficient.
func (resolver LocalResolver) CheckWorktree(ctx context.Context, root, common string) error {
	reader := resolver.reader(common)
	return reader.checkRepository(ctx, root)
}

type objectReader struct {
	host   hostexec.Host
	common string
}

// Resolve never searches other repositories, worktrees, refs or release data.
func (resolver LocalResolver) Resolve(ctx context.Context, sel Selection) (Resolution, error) {
	reader := resolver.reader(sel.CommonDir)
	if err := reader.checkRepository(ctx, sel.Repository); err != nil {
		return Resolution{}, err
	}
	code, err := reader.commitTree(ctx, sel.CodeCommit)
	if err != nil {
		return Resolution{}, err
	}
	files, err := reader.list(ctx, code.Tree, "")
	if err != nil {
		return Resolution{}, err
	}
	result, err := reader.declaration(ctx, sel, code, files)
	if err != nil {
		return Resolution{}, err
	}
	if sel.RequiredSource != 0 && sel.RequiredSource != result.Source {
		return Resolution{}, errors.New("missing required fleet source")
	}
	if profileErr := result.checkProfiles(sel, files); profileErr != nil {
		return Resolution{}, profileErr
	}
	code.Sha256, err = reader.inputDigest(ctx, files, sel.Edits, result.LockSHA256)
	if err != nil {
		return Resolution{}, err
	}
	if result.Manifest != nil {
		for _, profile := range result.Manifest.Profiles {
			observed := result.LockSHA256[path.Join(profile.Tree, profile.Toolchain.Lock)]
			if expected := profile.Toolchain.LockSHA256; expected != "" && expected != observed {
				return Resolution{}, errors.New("stale toolchain lock in code revision")
			}
		}
	}
	return result, nil
}

func (r *objectReader) git(ctx context.Context, dir string, input []byte, args ...string) ([]byte, error) {
	prefix := []string{"--no-lazy-fetch", "--no-replace-objects", "--literal-pathspecs", "-c", "core.fsmonitor=false"}
	out, err := r.host.Git(ctx, hostexec.GitCall{
		Dir:   dir,
		Args:  append(prefix, args...),
		Stdin: input,
		Env: []string{
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_ALLOW_PROTOCOL=",
			"GIT_OPTIONAL_LOCKS=0",
			"GIT_GRAFT_FILE=/dev/null",
		},
	})
	if err != nil {
		return nil, errors.New("local fleet Git lookup failed; check repository and pinned objects")
	}
	return out, nil
}

func (r *objectReader) checkRepository(ctx context.Context, repo string) error {
	for _, dir := range []string{repo, r.common} {
		resolved, err := r.host.EvalSymlinks(ctx, dir)
		if err != nil || !filepath.IsAbs(dir) || resolved != dir || strings.ContainsAny(dir, "\r\n") {
			return errors.New("missing or redirected fleet repository")
		}
	}
	marker := filepath.Join(repo, ".git")
	info, err := r.host.Lstat(ctx, marker)
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return errors.New("missing or redirected worktree marker")
	}
	out, err := r.git(
		ctx,
		repo,
		nil,
		"rev-parse",
		"--path-format=absolute",
		"--git-common-dir",
		"--show-toplevel",
		"--absolute-git-dir",
	)
	if err != nil {
		return err
	}
	gitDir, ok := strings.CutPrefix(strings.TrimSuffix(string(out), "\n"), r.common+"\n"+repo+"\n")
	if !ok || !r.registered(ctx, marker, gitDir) {
		return errors.New("repository and controller common directory do not match")
	}
	return r.checkStorage(ctx)
}

// A copied .git file does not register another worktree. Require the reverse
// pointer from Git's own per-worktree administrative directory too.
func (r *objectReader) registered(ctx context.Context, marker, gitDir string) bool {
	if gitDir == r.common {
		return marker == r.common
	}
	resolved, err := r.host.EvalSymlinks(ctx, gitDir)
	if err != nil || resolved != gitDir || filepath.Dir(gitDir) != filepath.Join(r.common, "worktrees") {
		return false
	}
	back, err := r.host.ReadRooted(ctx, gitDir, "gitdir")
	if err != nil {
		return false
	}
	name := strings.TrimSuffix(string(back), "\n")
	if !filepath.IsAbs(name) {
		name = filepath.Join(gitDir, name)
	}
	return name == marker
}

func (r *objectReader) checkStorage(ctx context.Context) error {
	for _, name := range []string{"commondir", "objects/info/alternates"} {
		if _, err := r.host.Lstat(ctx, filepath.Join(r.common, name)); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("redirected common directory or alternate Git objects")
		}
	}
	for _, name := range []string{"objects", "objects/info", "objects/pack", "packed-refs", "refs", "refs/orrery", "refs/orrery/fleet", InstalledRef} {
		info, err := r.host.Lstat(ctx, filepath.Join(r.common, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || info.Mode()&fs.ModeSymlink != 0 {
			return errors.New("unavailable or redirected Git storage")
		}
	}
	packs, err := r.host.ReadDir(ctx, filepath.Join(r.common, "objects/pack"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.New("unavailable Git packs")
	}
	for _, entry := range packs {
		if entry.Type()&fs.ModeSymlink != 0 {
			return errors.New("redirected Git pack")
		}
	}
	return nil
}

func (r *objectReader) checkObject(ctx context.Context, oid string) error {
	const fanout = 2
	const sha1Hex = 40
	if (len(oid) != sha1Hex && len(oid) != sha256.Size*2) || strings.Trim(oid, "0123456789abcdef") != "" {
		return errors.New("expected immutable full Git object ID")
	}
	bucket := filepath.Join(r.common, "objects", oid[:fanout])
	for _, name := range []string{bucket, filepath.Join(bucket, oid[fanout:])} {
		info, err := r.host.Lstat(ctx, name)
		if errors.Is(err, fs.ErrNotExist) {
			break // packed or missing; Git must still return the object
		}
		if err != nil || info.Mode()&fs.ModeSymlink != 0 {
			return errors.New("redirected Git object")
		}
	}
	return nil
}

func (r *objectReader) commitTree(ctx context.Context, commit string) (*fleetv1.FleetRevision, error) {
	if err := r.checkObject(ctx, commit); err != nil {
		return nil, err
	}
	kind, err := r.git(ctx, r.common, nil, "cat-file", "-t", commit)
	if err != nil || string(kind) != "commit\n" {
		return nil, errors.New("missing or non-commit fleet pin")
	}
	data, err := r.git(ctx, r.common, nil, "cat-file", "commit", commit)
	if err != nil {
		return nil, err
	}
	line, _, _ := bytes.Cut(data, []byte("\n"))
	tree, ok := strings.CutPrefix(string(line), "tree ")
	if !ok || len(tree) != len(commit) {
		return nil, errors.New("invalid pinned commit tree")
	}
	if treeErr := r.checkObject(ctx, tree); treeErr != nil {
		return nil, treeErr
	}
	return &fleetv1.FleetRevision{Commit: commit, Tree: tree}, nil
}

func (r *objectReader) installed(ctx context.Context, pin string) (*fleetv1.FleetRevision, error) {
	out, err := r.git(ctx, r.common, nil, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", InstalledRef)
	if err != nil || len(out) == 0 {
		return nil, errors.New("missing installed fleet ref")
	}
	if string(out) != InstalledRef+" "+pin+" \n" {
		return nil, errors.New("stale, ambiguous or symbolic installed fleet ref")
	}
	return r.commitTree(ctx, pin)
}

type treeFile struct {
	mode, oid string
	size      int64
}

func (f treeFile) regular() bool { return f.mode == "100644" || f.mode == "100755" }

type fileIndex map[string]treeFile

func (r *objectReader) list(ctx context.Context, tree, only string) (fileIndex, error) {
	args := []string{"ls-tree", "-rtzl", "--full-tree", tree, "--"}
	if only != "" {
		args = append(args, only)
	}
	out, err := r.git(ctx, r.common, nil, args...)
	if err != nil {
		return nil, err
	}
	files := make(fileIndex)
	for _, line := range bytes.Split(bytes.TrimSuffix(out, []byte{0}), []byte{0}) {
		if len(line) == 0 {
			continue
		}
		meta, raw, ok := bytes.Cut(line, []byte{'\t'})
		fields := strings.Fields(string(meta))
		const columns = 4
		if !ok || len(fields) != columns || files[string(raw)].mode != "" {
			return nil, errors.New("invalid or ambiguous pinned tree")
		}
		file := treeFile{mode: fields[0], oid: fields[2]}
		if objectErr := r.checkObject(ctx, file.oid); objectErr != nil {
			return nil, objectErr
		}
		if file.mode != "040000" {
			file.size, err = strconv.ParseInt(fields[3], 10, 64)
			if err != nil || file.size < 0 {
				return nil, errors.New("missing or unsupported Git object in tree")
			}
		}
		files[string(raw)] = file
	}
	return files, nil
}

func (r *objectReader) declaration(
	ctx context.Context,
	sel Selection,
	code *fleetv1.FleetRevision,
	files fileIndex,
) (Resolution, error) {
	result := Resolution{Source: projectSource, Code: code, LockSHA256: make(map[string]string)}
	if parent := files[".orrery"]; parent.mode != "" && parent.mode != "040000" {
		return Resolution{}, errors.New("redirected project declaration directory")
	}
	revision := code
	if sel.InstalledCommit != "" {
		if _, exists := files[DeclarationPath]; exists {
			return Resolution{}, errors.New("ambiguous project and installed fleet sources")
		}
		installed, err := r.installed(ctx, sel.InstalledCommit)
		if err != nil {
			return Resolution{}, err
		}
		revision = installed
		result.Source = installedSource
		files, err = r.list(ctx, revision.Tree, DeclarationPath)
		if err != nil {
			return Resolution{}, err
		}
	}
	file, found := files[DeclarationPath]
	if !found && result.Source == projectSource {
		result.Source = originSource
		return result, nil
	}
	if !file.regular() {
		return Resolution{}, errors.New("missing or non-regular fleet declaration")
	}
	data, err := r.git(ctx, r.common, nil, "cat-file", "blob", file.oid)
	if err != nil {
		return Resolution{}, err
	}
	doc, err := (TOMLParser{}).Parse(data)
	if err != nil {
		return Resolution{}, err
	}
	result.Manifest = &doc
	result.Declaration = &fleetv1.FleetRevision{
		Commit: revision.Commit,
		Tree:   revision.Tree,
		Blob:   file.oid,
		Sha256: digest(data),
	}
	return result, nil
}

func (r Resolution) checkProfiles(sel Selection, files fileIndex) error {
	if r.Manifest == nil {
		if sel.RequiredProfile != "" || len(sel.Edits) != 0 {
			return errors.New("missing required profile or edit policy")
		}
		return nil
	}
	if _, ok := r.Manifest.Profiles[sel.RequiredProfile]; !ok && sel.RequiredProfile != "" {
		return errors.New("missing required fleet profile")
	}
	allowed := false
	for name, profile := range r.Manifest.Profiles {
		lock := path.Join(profile.Tree, profile.Toolchain.Lock)
		if !files[lock].regular() {
			return errors.New("missing or non-regular lock in code tree")
		}
		r.LockSHA256[lock] = ""
		if err := files.checkTree(profile); err != nil {
			return err
		}
		if (name == sel.RequiredProfile || sel.RequiredProfile == "") && allowsEdits(profile, sel.Edits) {
			allowed = true
		}
	}
	if !allowed {
		return errors.New("edits outside profile policy")
	}
	return nil
}

func (files fileIndex) checkTree(profile Profile) error {
	prefix := ""
	if profile.Tree != "." {
		if files[profile.Tree].mode != "040000" {
			return errors.New("missing profile tree")
		}
		prefix = profile.Tree + "/"
	}
	for name, file := range files {
		if strings.HasPrefix(name, prefix) && (!canonicalPath(name) || (!file.regular() && file.mode != "040000")) {
			return errors.New("unsafe path or link in profile tree")
		}
	}
	for _, name := range slices.Concat(profile.Edits, profile.Outputs.Paths) {
		if files[prefix+name].mode == "040000" {
			return errors.New("directory in regular file policy")
		}
	}
	for _, name := range slices.Concat(profile.Edits, profile.Outputs.Paths, profile.Inputs.Portable, profile.Inputs.SiteBound) {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if files[prefix+parent].regular() {
				return errors.New("file blocks profile path")
			}
		}
	}
	return nil
}

func (files fileIndex) batch(names []string) ([]byte, int) {
	const batchBytes = 8 << 20
	var input bytes.Buffer
	var size int64
	count := 0
	for _, name := range names {
		file := files[name]
		if count > 0 && file.size > batchBytes-size {
			break
		}
		input.WriteString(file.oid + "\n")
		size += file.size
		count++
	}
	return input.Bytes(), count
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Hash the content, not a checkout or archive (filters, export-ignore and
// export-subst must not apply). Batch small blobs to avoid a process per file.
func (r *objectReader) inputDigest(
	ctx context.Context,
	files fileIndex,
	edits []Edit,
	locks map[string]string,
) (string, error) {
	names := make([]string, 0, len(files))
	for name, file := range files {
		if file.mode != "040000" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	hash := sha256.New()
	for len(names) != 0 {
		input, count := files.batch(names)
		data, err := r.git(ctx, r.common, input, "cat-file", "--batch")
		if err != nil {
			return "", err
		}
		for _, name := range names[:count] {
			file := files[name]
			header, body, ok := bytes.Cut(data, []byte{'\n'})
			if !ok || string(header) != fmt.Sprintf("%s blob %d", file.oid, file.size) ||
				int64(len(body)) <= file.size {
				return "", errors.New("unavailable pinned code blob")
			}
			sum := digest(body[:file.size])
			if _, lock := locks[name]; lock {
				locks[name] = sum
			}
			fmt.Fprintf(hash, "%s\x00%s\x00%s\n", file.mode, name, sum)
			data = body[file.size+1:]
		}
		names = names[count:]
	}
	for _, edit := range edits {
		fmt.Fprintf(hash, "edit\x00%s\x00%t\x00%s\n", edit.Path, edit.Deleted, edit.SHA256)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
