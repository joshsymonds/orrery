package fleetinstall

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// ApprovalRecord names an immutable record inside the service's private
// directory. Include the generation and occurrence (and, at the destination,
// attempt) in the key. Never substitute a record from a prior generation.
type ApprovalRecord struct {
	Root string
	Key  string
}

func (r ApprovalRecord) open() (*os.Root, error) {
	if !filepath.IsAbs(r.Root) || !lowerHex(r.Key, digestLength) {
		return nil, ErrApprovalAbsent
	}
	root, err := os.OpenRoot(r.Root)
	if err != nil {
		return nil, fmt.Errorf("open approval directory: %w", err)
	}
	info, err := root.Stat(".")
	if err != nil || !privateApproval(info) {
		return nil, errors.Join(ErrApprovalStale, root.Close())
	}
	return root, nil
}

func privateApproval(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && info.Mode().Perm()&0077 == 0
}

func (r ApprovalRecord) name() string { return "approval-" + r.Key + ".json" }

func (r ApprovalRecord) read(root *os.Root) (data []byte, result error) {
	file, err := root.OpenFile(r.name(), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open approval: %w", err)
	}
	defer func() { result = errors.Join(result, file.Close()) }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !privateApproval(info) {
		return nil, ErrApprovalStale
	}
	data, err = io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("read approval: %w", err)
	}
	return data, nil
}

// Read never promotes a partial or abandoned publication.
func (r ApprovalRecord) Read(dst any) (result error) {
	root, err := r.open()
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, root.Close()) }()
	data, err := r.read(root)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("decode approval: %w", err)
	}
	return nil
}

// Publish uses a no-replace link. A racing publication or an ambiguous
// acknowledgement is reconciled only by exact readback, never by overwriting.
func (r ApprovalRecord) Publish(ctx context.Context, value any) (result error) {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode approval: %w", err)
	}
	root, err := r.open()
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, root.Close()) }()
	tmp := ".approval-" + rand.Text()
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, privateFile)
	if err != nil {
		return fmt.Errorf("create approval: %w", err)
	}
	defer func() { result = errors.Join(result, root.Remove(tmp)) }()
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close(), ctx.Err()); err != nil {
		return fmt.Errorf("write approval: %w", err)
	}
	if err = root.Link(tmp, r.name()); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("link approval: %w", err)
	}
	current, err := r.read(root)
	if err != nil || !bytes.Equal(data, current) {
		return errors.Join(ErrApprovalStale, err)
	}
	dir, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("sync approval directory: %w", err)
	}
	return errors.Join(dir.Sync(), dir.Close(), ctx.Err())
}
