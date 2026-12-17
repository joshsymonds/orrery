package hostexec

import (
	"context"
	"io/fs"
	"strings"
)

// RootedFile describes a regular file directly under a checked directory.
type RootedFile struct {
	Name string
	Size int64
}

// RootedBatchReader can return several exact files in order within one
// bounded reply. A peer without batch support returns nil, nil.
type RootedBatchReader interface {
	ReadRootedBatch(context.Context, string, []RootedFile) ([][]byte, error)
}

// Charge accounts for the request name, payload and framing together, so
// even empty files consume space in the existing fleet chunk budget.
func (f RootedFile) Charge() int64 {
	if f.Size < 0 || f.Size > RootedChunkSize || f.Name == "." || !fs.ValidPath(f.Name) ||
		strings.Contains(f.Name, "/") {
		return RootedChunkSize + 1
	}
	const framingBytes = 64
	return f.Size + int64(len(f.Name)) + framingBytes
}

// FitsRootedBatch validates the complete request before opening a file.
func FitsRootedBatch(files []RootedFile) bool {
	left := int64(RootedChunkSize)
	for _, f := range files {
		left -= f.Charge()
		if left < 0 {
			return false
		}
	}
	return len(files) > 1
}
