package artifacts

import (
	"context"
	"errors"
	"io"
)

var errUnbuilt = errors.New("artifacts: not implemented")

// Directory is a content store in one local directory. It serves as trusted storage, as the controller's own
// holdings and as a destination.
type Directory struct{ root string }

// NewDirectory uses the existing directory at the absolute path root.
func NewDirectory(root string) (*Directory, error) { return &Directory{root: root}, nil }

// Open returns the content named by digest without checking it.
func (d *Directory) Open(_ context.Context, _ string) (io.ReadCloser, error) { return nil, errUnbuilt }

// Verify reads the content back and compares it with blob.
func (d *Directory) Verify(_ context.Context, _ Blob) error { return errUnbuilt }

// Receive stores content once it has been checked against blob.
func (d *Directory) Receive(_ context.Context, _ Blob, _ io.Reader) error { return errUnbuilt }
