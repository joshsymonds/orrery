package publication

import (
	"context"
	"io"
)

// Store keeps verified executables by digest in one directory of this user.
type Store struct {
	// Dir is the absolute path of the directory, free of symlinks. It exists.
	Dir string
}

// Package returns where the Store keeps the content with digest. A Target with that Package verifies it on every use.
func (s Store) Package(digest string) string { return s.Dir + "/" + digest }

// Keep makes the Store hold the content with digest. Only when it does not yet, fill writes that content, once. What
// has another digest is not kept.
func (s Store) Keep(_ context.Context, _ string, _ func(context.Context, io.Writer) error) error {
	return errUnimplemented
}
