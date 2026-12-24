package artifacts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// contentMode is the mode of stored content. Whoever installs it chooses the installed mode.
const contentMode = 0o444

// Directory is a content store in one local directory, with each content in a file named by its digest. It serves as
// trusted storage, as the controller's own holdings and as a destination.
type Directory struct{ root string }

// NewDirectory uses the existing directory at the absolute path root.
func NewDirectory(root string) (*Directory, error) {
	if err := existing(root); err != nil {
		return nil, err
	}
	return &Directory{root: root}, nil
}

func existing(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("artifacts: find directory: %w", err)
	}
	if !filepath.IsAbs(dir) || !info.IsDir() {
		return fmt.Errorf("artifacts: %q is not the absolute path of a directory", dir)
	}
	return nil
}

func (d *Directory) path(digest string) (string, error) {
	if err := (Blob{Digest: digest}).validate(); err != nil {
		return "", err
	}
	return filepath.Join(d.root, strings.TrimPrefix(digest, "sha256:")), nil
}

func (d *Directory) open(digest string) (*os.File, error) {
	name, err := d.path(digest)
	if err != nil {
		return nil, err
	}
	return openRegular(name)
}

// Open returns the content stored under digest without checking it.
func (d *Directory) Open(_ context.Context, digest string) (io.ReadCloser, error) {
	return d.open(digest)
}

// Verify reads the content back and compares it with blob.
func (d *Directory) Verify(ctx context.Context, blob Blob) error {
	file, err := d.verified(ctx, blob)
	if err != nil {
		return err
	}
	return closed(file)
}

// verified returns the open file whose content was just read and matched, at its start.
func (d *Directory) verified(ctx context.Context, blob Blob) (*os.File, error) {
	file, err := d.open(blob.Digest)
	if err != nil {
		return nil, err
	}
	found, err := identify(ctx, file)
	if err == nil && found != blob {
		err = fmt.Errorf("%w: %s holds %s (%d bytes), want %d bytes",
			ErrMismatch, file.Name(), found.Digest, found.Size, blob.Size)
	}
	if err != nil {
		return nil, errors.Join(err, closed(file))
	}
	return file, nil
}

// Receive stores content once all of it has been read and matched against blob. It replaces whatever was there in one
// step, and content that does not match changes nothing. A crash can leave a file named .receiving-*, which nothing reads.
func (d *Directory) Receive(ctx context.Context, blob Blob, content io.Reader) (err error) {
	if failure := blob.validate(); failure != nil {
		return failure
	}
	name, err := d.path(blob.Digest)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(d.root, ".receiving-*")
	if err != nil {
		return fmt.Errorf("artifacts: create content: %w", err)
	}
	placed := false
	defer func() {
		if !placed {
			err = errors.Join(err, file.Close(), os.Remove(file.Name()))
		}
	}()
	sum := sha256.New()
	// One byte more than promised is enough to refuse the content.
	size, err := io.Copy(io.MultiWriter(file, sum), io.LimitReader(contextReader{ctx, content}, blob.Size+1))
	if err != nil {
		return fmt.Errorf("artifacts: receive %s: %w", blob.Digest, err)
	}
	if found := digestText(sum.Sum(nil)); found != blob.Digest || size != blob.Size {
		return fmt.Errorf("%w: received %s (%d bytes or more), want %s (%d bytes)",
			ErrMismatch, found, size, blob.Digest, blob.Size)
	}
	if err = errors.Join(file.Chmod(contentMode), file.Sync()); err != nil {
		return fmt.Errorf("artifacts: store %s: %w", blob.Digest, err)
	}
	if err = os.Rename(file.Name(), name); err != nil {
		return fmt.Errorf("artifacts: store %s: %w", blob.Digest, err)
	}
	placed = true
	return errors.Join(closed(file), syncDirectory(d.root))
}

// openRegular opens the regular file at name, which must not be a symlink.
func openRegular(name string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Clean(name), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrMissing, name)
	}
	if err != nil {
		return nil, fmt.Errorf("artifacts: open content: %w", err)
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%w: %s is not a regular file", ErrMismatch, name)
	}
	if err != nil {
		return nil, errors.Join(err, closed(file))
	}
	return file, nil
}

// identify reads file from its start and leaves it there.
func identify(ctx context.Context, file *os.File) (Blob, error) {
	sum := sha256.New()
	size, err := io.Copy(sum, contextReader{ctx, file})
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		return Blob{}, fmt.Errorf("artifacts: read %s: %w", file.Name(), err)
	}
	return Blob{Digest: digestText(sum.Sum(nil)), Size: size}, nil
}

func digestText(sum []byte) string { return "sha256:" + hex.EncodeToString(sum) }

func syncDirectory(dir string) error {
	file, err := os.Open(filepath.Clean(dir))
	if err != nil {
		return fmt.Errorf("artifacts: open directory: %w", err)
	}
	if err = errors.Join(file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("artifacts: sync directory: %w", err)
	}
	return nil
}

func closed(file io.Closer) error {
	if err := file.Close(); err != nil {
		return fmt.Errorf("artifacts: close content: %w", err)
	}
	return nil
}

// contextReader stops a long read when its caller is gone.
type contextReader struct {
	ctx  context.Context //nolint:containedctx // it lives for one copy
	from io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, fmt.Errorf("artifacts: interrupted: %w", context.Cause(r.ctx))
	}
	return r.from.Read(p) //nolint:wrapcheck // io.EOF must stay as it is
}
