package publication

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // G505: Git names the objects of a SHA-1 repository by SHA-1.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/childproc"
)

// executableMode is the mode Git records for an executable file.
const executableMode = "100755"

// artifact is an executable as its source records it.
type artifact struct {
	// object is the name Git gave a tracked executable. A package has none.
	object string
	size   int64
	digest string
}

// resolve finds the artifact in the revision and reads its content once, to check it and to learn its digest.
func (t Target) resolve(ctx context.Context) (artifact, error) {
	if err := t.validate(); err != nil {
		return artifact{}, err
	}
	if t.Package != "" {
		return t.resolvePackage()
	}
	kind, err := t.gitText(ctx, "cat-file", "-t", t.Revision)
	if err != nil {
		return artifact{}, err
	}
	if kind != "commit\n" {
		return artifact{}, fmt.Errorf(
			"publication: revision %s is a %s, not a commit",
			t.Revision,
			strings.TrimSpace(kind),
		)
	}
	listing, err := t.gitText(ctx, "ls-tree", "-z", "-l", "--full-tree", t.Revision, "--", t.Artifact)
	if err != nil {
		return artifact{}, err
	}
	entry, name, _ := strings.Cut(strings.TrimSuffix(listing, "\x00"), "\t")
	fields := strings.Fields(entry)
	if name != t.Artifact || len(fields) != len([]string{"mode", "type", "object", "size"}) {
		return artifact{}, fmt.Errorf("publication: revision %s has no file %q", t.Revision, t.Artifact)
	}
	if fields[0] != executableMode {
		return artifact{}, fmt.Errorf("publication: %q is not an executable file in revision %s: Git records mode %s",
			t.Artifact, t.Revision, fields[0])
	}
	size, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil {
		return artifact{}, fmt.Errorf("publication: size of %q in revision %s: %w", t.Artifact, t.Revision, err)
	}
	program := artifact{object: fields[2], size: size}
	program.digest, err = t.copyBlob(ctx, program, io.Discard)
	if err == nil && t.Digest != "" && t.Digest != program.digest {
		return artifact{}, fmt.Errorf("publication: %q in revision %s has digest %s, not the accepted %s",
			t.Artifact, t.Revision, program.digest, t.Digest)
	}
	return program, err
}

// resolvePackage reads the package once to check it.
func (t Target) resolvePackage() (artifact, error) {
	program := artifact{digest: t.Digest}
	var err error
	program.size, err = t.copyPackage(io.Discard)
	return program, err
}

// Copy writes the executable to out after checking it. An error means that what was written must not be used.
func (t Target) Copy(ctx context.Context, out io.Writer) error {
	program, err := t.resolve(ctx)
	if err != nil {
		return err
	}
	return t.copyTo(ctx, program, out)
}

// copyTo writes program to out. It fails when what it wrote is not program.
func (t Target) copyTo(ctx context.Context, program artifact, out io.Writer) error {
	if t.Package != "" {
		_, err := t.copyPackage(out)
		return err
	}
	digest, err := t.copyBlob(ctx, program, out)
	if err == nil && digest != program.digest {
		err = fmt.Errorf("publication: object %s changed while it was read", program.object)
	}
	return err
}

// copyPackage writes the package to out and returns its size. It fails when the content does not have the digest.
func (t Target) copyPackage(out io.Writer) (int64, error) {
	fd, err := unix.Open(t.Package, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, fmt.Errorf("publication: open package %s: %w", t.Package, err)
	}
	file := os.NewFile(uintptr(fd), t.Package)
	defer file.Close()
	content := sha256.New()
	size, err := io.Copy(io.MultiWriter(out, content), file)
	if err != nil {
		return 0, fmt.Errorf("publication: read package %s: %w", t.Package, err)
	}
	if digest := digestText(content); digest != t.Digest {
		return 0, fmt.Errorf("publication: package %s has digest %s, not the accepted %s", t.Package, digest, t.Digest)
	}
	return size, nil
}

// copyBlob writes program's content to out and returns its digest. It fails when the content is not what the object's
// name promises, which git's own read does not check.
func (t Target) copyBlob(ctx context.Context, program artifact, out io.Writer) (string, error) {
	var object hash.Hash
	if len(program.object) == hex.EncodedLen(sha256.Size) {
		object = sha256.New()
	} else {
		object = sha1.New() //nolint:gosec // G401: this recomputes the name Git gave the object.
	}
	content := sha256.New()
	if _, err := fmt.Fprintf(object, "blob %d\x00", program.size); err != nil {
		return "", fmt.Errorf("publication: hash object %s: %w", program.object, err)
	}
	if err := t.git(ctx, io.MultiWriter(out, object, content), "cat-file", "blob", program.object); err != nil {
		return "", err
	}
	if hex.EncodeToString(object.Sum(nil)) != program.object {
		return "", fmt.Errorf("publication: object %s of %s is corrupt", program.object, t.Repository)
	}
	return digestText(content), nil
}

// digestText returns a content hash in the form a Receipt carries.
func digestText(content hash.Hash) string {
	return "sha256:" + hex.EncodeToString(content.Sum(nil))
}

// gitText runs git and returns what it printed.
func (t Target) gitText(ctx context.Context, args ...string) (string, error) {
	var out bytes.Buffer
	err := t.git(ctx, &out, args...)
	return out.String(), err
}

// git runs a reading git command in the repository. The caller's own GIT_ variables, which can name another repository
// or object store, do not reach it. Git also searches no directory above the repository, puts no replacement object in
// the place of a named one, fetches nothing, and reads a path as written.
func (t Target) git(ctx context.Context, out io.Writer, args ...string) error {
	// #nosec G204 -- fixed git subcommands with a validated object id and path, and no shell.
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", t.Repository}, args...)...)
	cmd.Env = append(
		slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "GIT_") }),
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(t.Repository),
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_LITERAL_PATHSPECS=1",
	)
	cmd.Stdout = out
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := childproc.Run(cmd); err != nil {
		return fmt.Errorf(
			"publication: git %s in %s: %w: %s",
			args[0],
			t.Repository,
			errors.Join(context.Cause(ctx), err),
			bytes.TrimSpace(stderr.Bytes()),
		)
	}
	return nil
}
