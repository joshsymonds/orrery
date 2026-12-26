package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const (
	private     = 0o700
	privateFile = 0o600
	// The commands of open file description locks. A child that holds the same description keeps the lock, so a lock
	// that can be taken proves that the last writer and everything it started have ended. They are Linux's own numbers.
	queryLock = 36
	takeLock  = 37
)

func (h *host) path(parts ...string) string {
	return filepath.Join(append([]string{h.State}, parts...)...)
}

func (h *host) record(kind, id string) string { return h.path(kind, id+".json") }

// digest identifies a request, so that a repeated ID with another content is noticed.
func digest(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode the request: %w", err)
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// save makes a record durable before it returns.
func save(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode a record: %w", err)
	}
	dir := filepath.Dir(path)
	err = os.MkdirAll(dir, private)
	if err != nil {
		return fmt.Errorf("make the record's directory: %w", err)
	}
	file, err := os.CreateTemp(dir, ".new-")
	if err != nil {
		return fmt.Errorf("write a record: %w", err)
	}
	defer os.Remove(file.Name()) //nolint:errcheck // It is gone once it was renamed.
	_, err = file.Write(append(data, '\n'))
	err = errors.Join(err, file.Sync(), file.Close())
	if err == nil {
		err = os.Rename(file.Name(), path)
	}
	if err == nil {
		err = syncDir(dir)
	}
	if err != nil {
		return fmt.Errorf("write a record: %w", err)
	}
	return nil
}

func syncDir(path string) error {
	dir, err := os.Open(path) //nolint:gosec // A directory of this helper's own state.
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// load reads a record and reports whether there is one.
func load(path string, into any) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // A record of this helper's own state.
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err == nil {
		err = json.Unmarshal(data, into)
	}
	if err != nil {
		return false, fmt.Errorf("read the record %s: %w", path, err)
	}
	return true, nil
}

func openLock(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), private); err != nil {
		return nil, fmt.Errorf("make the lock's directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, privateFile) //nolint:gosec // A lock of this helper's state.
	if err != nil {
		return nil, fmt.Errorf("open a lock: %w", err)
	}
	return file, nil
}

// claim takes a lock and holds it until the file closes. It returns nil without an error when another process has it.
func claim(path string) (*os.File, error) {
	file, err := openLock(path)
	if err != nil {
		return nil, err
	}
	err = syscall.FcntlFlock(file.Fd(), takeLock, &syscall.Flock_t{Type: syscall.F_WRLCK})
	if err == nil {
		return file, nil
	}
	err = errors.Join(err, file.Close())
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
		return nil, nil //nolint:nilnil // The documented answer for a lock that is taken.
	}
	return nil, fmt.Errorf("take a lock: %w", err)
}

// claimed reports whether a process holds a lock, without taking it.
func claimed(path string) (bool, error) {
	file, err := openLock(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	lock := syscall.Flock_t{Type: syscall.F_WRLCK}
	err = syscall.FcntlFlock(file.Fd(), queryLock, &lock)
	if err != nil {
		return false, fmt.Errorf("read a lock: %w", err)
	}
	return lock.Type != syscall.F_UNLCK, nil
}

func (h *host) lockPath(kind, id string) string { return h.path(kind, id+".lock") }

// hold stops every later write on this host, whoever asked for it.
func (h *host) hold(id string) (any, error) {
	if err := save(h.path("holds", id), verdict{Outcome: outcomeHeld}); err != nil {
		return nil, err
	}
	return verdict{Outcome: outcomeHeld}, nil
}

func (h *host) unhold(id string) (any, error) {
	err := os.Remove(h.path("holds", id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("release the hold: %w", err)
	}
	return verdict{Outcome: "released"}, nil
}

func (h *host) held() error {
	entries, err := os.ReadDir(h.path("holds"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read the holds: %w", err)
	}
	for _, entry := range entries {
		return refuse("the hold %s stops every write on %s", entry.Name(), h.name)
	}
	return nil
}
