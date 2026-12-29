package transport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// SnapshotPrefix begins the name of the directory in which a snapshot works, beside its pack. It holds the content of the
// edits. A process that ends during a snapshot leaves it, and whoever owns the pack's directory has to remove it.
const SnapshotPrefix = ".snapshot-"

// Snapshot packs revision, the full ID of the commit the worktree dir is at, with the edits declared by path. It writes
// the new file pack and returns what the pack holds. Every uncommitted change must be declared, so nothing is left out or
// taken along silently, and each edit is read once: a later write to the worktree does not change the pack. An ignored
// file is not source. Send a private one in a Binding.
//
// Keep the Source and its pack together. Packing the same source again can give another pack, and so another Job.
func Snapshot(ctx context.Context, dir, revision string, declared []string, pack string) (Source, error) {
	return Select(ctx, dir, revision, declared, pack, false, "")
}

// Select pins either the whole workspace or only the named edits. Only the controller selects a comparison revision.
func Select(
	ctx context.Context,
	dir, revision string,
	declared []string,
	pack string,
	selected bool,
	comparison string,
) (Source, error) {
	return Workspace{Root: dir}.Select(ctx, revision, declared, pack, selected, comparison)
}

// Select reads the declared inputs using the same Git directories as Head.
func (w Workspace) Select(
	ctx context.Context, revision string, declared []string, pack string, selected bool, comparison string,
) (Source, error) {
	repo := w.repository()
	head, err := repo.text(ctx, "rev-parse", "--verify", "--end-of-options", "HEAD^{commit}")
	if err != nil {
		return Source{}, fmt.Errorf("%w: read the worktree: %w", ErrInvalid, err)
	}
	if head != revision {
		return Source{}, fmt.Errorf("%w: the worktree is at %s, not %q", ErrInvalid, head, revision)
	}
	repo, err = repo.withoutFilters(ctx)
	if err != nil {
		return Source{}, err
	}
	var excluded int64
	edits, err := checkDeclared(ctx, repo, declared, selected, &excluded)
	if err != nil {
		return Source{}, err
	}
	src, err := snapshot(ctx, repo, revision, edits, pack, comparison)
	src.Excluded = excluded
	return src, err
}

// SnapshotCommit packs revision, a full commit ID in the repository repo, whatever its worktree holds.
func SnapshotCommit(ctx context.Context, repo, revision, pack string) (Source, error) {
	return snapshot(ctx, sourceRepository(repo), revision, nil, pack, "")
}

type workspaceEdit struct {
	name    string
	deleted bool
}

// checkDeclared refuses a declaration that differs from the uncommitted changes in either direction.
func checkDeclared(
	ctx context.Context,
	repo repository,
	declared []string,
	selected bool,
	excluded *int64,
) ([]workspaceEdit, error) {
	for i, name := range declared {
		if !localPath(name) || slices.Contains(declared[:i], name) {
			return nil, fmt.Errorf("%w: declared edit %q", ErrInvalid, name)
		}
	}
	hidden, err := repo.hiddenPaths(ctx)
	if err != nil {
		return nil, err
	}
	for _, name := range hidden {
		if !selected || slices.Contains(declared, name) {
			return nil, fmt.Errorf("%w: git is told to ignore changes to %q", ErrUndeclared, name)
		}
	}
	status, err := repo.records(ctx,
		"status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--ignore-submodules=none")
	if err != nil {
		return nil, err
	}
	return declaredEdits(status, declared, selected, excluded)
}

func declaredEdits(status, declared []string, selected bool, excluded *int64) ([]workspaceEdit, error) {
	changed := make(map[string]workspaceEdit, len(declared))
	for _, entry := range status {
		const prefix = 3
		name := entry[prefix:]
		if !slices.Contains(declared, name) {
			if selected {
				*excluded++
				continue
			}
			return nil, fmt.Errorf("%w: %q", ErrUndeclared, name)
		}
		// A staged deletion can leave an ignored copy on disk. Only a separate
		// untracked record makes a replacement visible, in either record order.
		if _, seen := changed[name]; !seen || entry[:2] == "??" {
			// For unmerged paths (UD, DD), D describes one side of the
			// conflict. Read the worktree resolution as for any other edit.
			edit := workspaceEdit{name: name}
			switch entry[:2] {
			case "D ", " D", "MD", "TD", "AD":
				edit.deleted = true
			}
			changed[name] = edit
		}
	}
	edits := make([]workspaceEdit, 0, len(declared))
	for _, name := range declared {
		edit, ok := changed[name]
		if !ok {
			return nil, fmt.Errorf("%w: declared edit %q is ignored or unchanged", ErrInvalid, name)
		}
		edits = append(edits, edit)
	}
	return edits, nil
}

func snapshot(
	ctx context.Context,
	repo repository,
	revision string,
	declared []workspaceEdit,
	pack, comparison string,
) (Source, error) {
	s := Source{Revision: revision, Comparison: comparison}
	facts, err := repo.text(ctx, "rev-parse", "--path-format=absolute", "--show-object-format", "--git-path", "objects")
	format, objects, ok := strings.Cut(facts, "\n")
	if err != nil || !ok {
		return Source{}, fmt.Errorf("%w: read the source repository: %w", ErrInvalid, err)
	}
	s.Format = format
	if !objectID(revision, format) || comparison != "" && !objectID(comparison, format) {
		return Source{}, fmt.Errorf("%w: %q is not a full commit ID", ErrInvalid, revision)
	}
	s.Base, err = repo.text(ctx, "rev-parse", "--verify", "--end-of-options", revision+"^{commit}^{tree}")
	if err != nil {
		return Source{}, fmt.Errorf("%w: find the revision: %w", ErrInvalid, err)
	}
	parents, err := repo.text(ctx, "show", "-s", "--format=%P", revision)
	if err != nil {
		return Source{}, err
	}
	s.Root = parents == ""

	// New objects go to a scratch store, so a snapshot writes nothing into the owner's repository.
	scratch, err := os.MkdirTemp(scratchParent(pack), SnapshotPrefix+"*")
	if err != nil {
		return Source{}, fmt.Errorf("make snapshot scratch: %w", err)
	}
	defer os.RemoveAll(scratch) //nolint:errcheck // leftover scratch holds only source content beside its pack
	repo = repo.with("GIT_INDEX_FILE="+filepath.Join(scratch, "index"), "GIT_OBJECT_DIRECTORY="+scratch,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES="+objects)
	if s.Tree, err = editedTree(ctx, repo, revision, declared); err != nil {
		return Source{}, err
	}
	if s.Edits, err = repo.edits(ctx, s.Base, s.Tree); err != nil {
		return Source{}, err
	}
	if failure := checkPortable(ctx, repo, s.Tree); failure != nil {
		return Source{}, failure
	}
	if pack != "" {
		s.Pack, s.Size, err = writePack(ctx, repo, s, pack)
	}
	return s, err
}

// editedTree returns the tree of revision with the declared paths as the worktree has them now.
func editedTree(ctx context.Context, repo repository, revision string, declared []workspaceEdit) (string, error) {
	if _, err := repo.text(ctx, "read-tree", revision); err != nil {
		return "", err
	}
	var removed, added bytes.Buffer
	for _, edit := range declared {
		name := edit.name
		id, mode, err := storeEdit(ctx, repo, edit)
		if err != nil {
			return "", err
		}
		if id == "" {
			fmt.Fprintf(&removed, "0 %s\t%s\x00", strings.Repeat("0", len(revision)), name)
		} else {
			fmt.Fprintf(&added, "%s %s\t%s\x00", mode, id, name)
		}
	}
	// A file can replace a directory whose files are declared as deleted, so deletions go first.
	err := repo.pipe(ctx, io.MultiReader(&removed, &added), io.Discard, "update-index", "-z", "--index-info")
	if err != nil {
		return "", err
	}
	return repo.text(ctx, "write-tree")
}

// storeEdit stores one declared path as git add would. An empty ID removes the old index entry.
// A replacement directory has its own declared children. A replacement file hides the old children.
func storeEdit(ctx context.Context, repo repository, edit workspaceEdit) (id, mode string, err error) {
	if edit.deleted {
		return "", "", nil
	}
	name := edit.name
	root, err := os.OpenRoot(repo.dir)
	if err != nil {
		return "", "", fmt.Errorf("edit root: %w", err)
	}
	defer func() {
		if failure := root.Close(); failure != nil {
			err = errors.Join(err, failure)
		}
	}()
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || err == nil && info.IsDir() {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("read declared edit: %w", err)
	}
	var content io.Reader
	args := []string{"hash-object", "-w", "--stdin"}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		mode = "120000"
		link, linkErr := root.Readlink(name)
		if linkErr != nil {
			return "", "", fmt.Errorf("read declared edit: %w", linkErr)
		}
		content = strings.NewReader(link)
	case info.Mode().IsRegular():
		mode = "100644"
		if info.Mode()&0o100 != 0 {
			mode = "100755"
		}
		f, openErr := root.Open(name)
		if openErr != nil {
			return "", "", fmt.Errorf("read declared edit: %w", openErr)
		}
		defer f.Close()
		content = f
		args = append(args, "--path", name)
	default:
		return "", "", fmt.Errorf("%w: declared edit %q is not a file", ErrNonportable, name)
	}
	var out bytes.Buffer
	err = repo.pipe(ctx, content, &out, args...)
	return strings.TrimSpace(out.String()), mode, err
}

// checkPortable refuses a tree whose content depends on another repository or on a program of the source host.
func checkPortable(ctx context.Context, repo repository, tree string) error {
	entries, err := repo.records(ctx, "ls-tree", "-r", "-z", tree)
	if err != nil {
		return err
	}
	var names bytes.Buffer
	for _, entry := range entries {
		about, name, _ := strings.Cut(entry, "\t")
		if strings.HasPrefix(about, "160000 ") {
			return fmt.Errorf("%w: %q is a submodule", ErrNonportable, name)
		}
		fmt.Fprintf(&names, "%s\x00", name)
	}
	var out bytes.Buffer
	if failure := repo.pipe(ctx, &names, &out, "check-attr", "--cached", "-z", "--stdin", "filter"); failure != nil {
		return failure
	}
	const fields = 3
	for attr := range slices.Chunk(strings.Split(strings.TrimSuffix(out.String(), "\x00"), "\x00"), fields) {
		if len(attr) == fields && attr[2] != "unspecified" && attr[2] != "unset" {
			return fmt.Errorf("%w: %q needs the content filter %q", ErrNonportable, attr[0], attr[2])
		}
	}
	return nil
}

func scratchParent(pack string) string {
	if pack == "" {
		return ""
	}
	return filepath.Dir(pack)
}

// Commit pins a committed tree without serializing its contents until dispatch.
func Commit(ctx context.Context, repo, revision, comparison, pack string) (Source, error) {
	return snapshot(ctx, sourceRepository(repo), revision, nil, pack, comparison)
}

// writePack includes only the selected commit, tree and approved comparison.
func writePack(ctx context.Context, repo repository, s Source, path string) (sum string, size int64, err error) {
	var objects bytes.Buffer
	args := []string{"rev-list", "--objects", "--no-walk", s.Revision, s.Tree}
	if s.Comparison != "" {
		args = append(args, s.Comparison)
	}
	if failure := repo.pipe(ctx, nil, &objects, args...); failure != nil {
		return "", 0, failure
	}
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, privateFile)
	if err != nil {
		return "", 0, fmt.Errorf("create source pack: %w", err)
	}
	hash := sha256.New()
	err = repo.pipe(ctx, &objects, io.MultiWriter(f, hash), "pack-objects", "--stdout", "-q")
	info, statErr := f.Stat()
	if err = errors.Join(err, statErr, f.Sync(), f.Close()); err != nil {
		return "", 0, fmt.Errorf("write source pack: %w", errors.Join(err, os.Remove(path)))
	}
	return hex.EncodeToString(hash.Sum(nil)), info.Size(), nil
}

// Checkout realizes and verifies the pinned workspace with no other history.
func Checkout(ctx context.Context, dir, path string, s Source) error {
	if err := s.check(); err != nil {
		return err
	}
	repo := realizedRepository(dir)
	if err := os.Mkdir(repo.dir, privateDir); err != nil {
		return fmt.Errorf("make the workspace: %w", err)
	}
	if _, err := repo.text(
		ctx,
		"init",
		"-q",
		"--template=",
		"--object-format="+s.Format,
		"-b",
		"workspace",
	); err != nil {
		return err
	}
	if !s.Root || s.Comparison != "" {
		if err := os.WriteFile(
			filepath.Join(repo.dir, ".git", "shallow"),
			[]byte(strings.Join(strings.Fields(s.Revision+" "+s.Comparison), "\n")+"\n"),
			privateFile,
		); err != nil {
			return fmt.Errorf("mark the commit shallow: %w", err)
		}
	}
	if err := repo.index(ctx, path, s); err != nil {
		return err
	}
	return repo.realize(ctx, s)
}
func (repo repository) index(ctx context.Context, path string, s Source) error {
	pack, err := os.Open(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("open the source: %w", err)
	}
	defer pack.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, pack)
	if err != nil || n != s.Size || hex.EncodeToString(hash.Sum(nil)) != s.Pack {
		return fmt.Errorf("%w: changed source pack", ErrInvalid)
	}
	if _, err = pack.Seek(0, 0); err != nil {
		return fmt.Errorf("rewind pack: %w", err)
	}
	// Git names each object by the hash of what arrived, so finding the approved IDs verifies their content.
	return repo.pipe(ctx, pack, io.Discard, "index-pack", "--stdin")
}
func (repo repository) realize(ctx context.Context, s Source) error {
	base, err := repo.text(ctx, "rev-parse", "--verify", s.Revision+"^{commit}^{tree}")
	if err != nil {
		return err
	}
	edits, err := repo.edits(ctx, base, s.Tree)
	if err != nil {
		return err
	}
	declared := slices.SortedFunc(
		slices.Values(s.Edits),
		func(a, b Edit) int { return strings.Compare(a.Path, b.Path) },
	)
	if base != s.Base || !slices.Equal(edits, declared) {
		return fmt.Errorf("%w: the source is not the declared commit and edits", ErrInvalid)
	}
	for _, args := range [][]string{
		{"update-ref", "--no-deref", "HEAD", s.Revision},
		{"read-tree", "--reset", "-u", s.Tree},
	} {
		if _, err = repo.text(ctx, args...); err != nil {
			return err
		}
	}
	return Verify(ctx, repo.dir, s, false)
}

// Verify checks that the workspace still holds the approved source. Only a preparation may add files, and only
// ignored ones.
func Verify(ctx context.Context, dir string, s Source, ignored bool) error {
	repo := realizedRepository(dir)
	head, err := repo.text(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	tree, err := repo.text(ctx, "write-tree")
	if err != nil {
		return err
	}
	if head != s.Revision || tree != s.Tree {
		return fmt.Errorf("%w: the workspace is at another commit or tree", ErrInvalid)
	}
	hidden, err := repo.hiddenPaths(ctx)
	if err != nil {
		return err
	}
	if len(hidden) != 0 {
		return fmt.Errorf("%w: git is told to ignore changes to %q", ErrInvalid, hidden[0])
	}
	list := []string{"ls-files", "-z", "--others"}
	if ignored {
		list = append(list, "--exclude-standard")
	}
	extra, err := repo.records(ctx, list...)
	if err != nil {
		return err
	}
	changed, err := repo.records(ctx, "diff", "--no-ext-diff", "--no-textconv", "--name-only", "-z")
	if err != nil {
		return err
	}
	if names := slices.Concat(changed, extra); len(names) > 0 {
		return fmt.Errorf("%w: the workspace differs from the approved source at %q", ErrInvalid, names[0])
	}
	return nil
}
