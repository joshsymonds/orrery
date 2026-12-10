package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// storeImages is the store file the tests start from, made once per test binary on first use. Migrating a fresh store
// costs about 0.4 s under the race detector, and copying a migrated one costs milliseconds.
//
// migrated is a store file that Open created and fully migrated, for tests that only need an open store.
//
//nolint:gochecknoglobals // one image per test binary, made on first use and read by every test
var storeImages = struct {
	migrated func() ([]byte, error)
}{migrated: sync.OnceValues(migrateImage)}

// migrateImage returns the bytes of a store file that Open created and fully migrated.
func migrateImage() ([]byte, error) {
	dir, err := os.MkdirTemp("", "orrery-store-image-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "orrery.db")
	s, err := Open(context.Background(), path, noSync())
	if err != nil {
		return nil, err
	}
	if closeErr := s.Close(); closeErr != nil {
		return nil, closeErr
	}
	// Closing the last connection checkpoints the WAL into the file and removes it, so the file alone is the store.
	if _, err = os.Stat(path + "-wal"); !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("store image: the WAL outlived Close")
	}
	return os.ReadFile(path)
}

// noSync is the Open option this package's test stores open with: synchronous OFF, so their commits and checkpoints
// skip the fsyncs a throwaway file does not need.
func noSync() Option {
	return WithSynchronous(SynchronousOff)
}

// seedMigrated writes a copy of the migrated store image at path, mode 0600, in a directory it creates 0700, unless a
// file is already there. Open on the path then finds every migration applied and runs none.
func seedMigrated(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		return
	} else if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat %s: %v", path, err)
	}
	image, err := storeImages.migrated()
	if err != nil {
		t.Fatalf("make migrated store image: %v", err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("make store directory: %v", err)
	}
	if err = os.WriteFile(path, image, 0o600); err != nil {
		t.Fatalf("write migrated store: %v", err)
	}
}
