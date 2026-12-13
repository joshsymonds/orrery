package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// The default State keeps one atomic record per key, including tombstones.
// Protobuf bytes preserve oneofs and presence. Nothing here lives in a mount
// made available to the workload. The directory lock serializes CAS across
// supervisors; it is not the lifetime lock on an attempt directory.
type ownershipFiles struct{ root string }

type ownerRecord struct {
	Revision    uint64 `json:"revision"`
	Owner       string `json:"owner"`
	Root        string `json:"root"`
	Spool       string `json:"spool"`
	Busy        string `json:"busy"`
	ScopeID     string `json:"scopeId"`
	Incarnation string `json:"incarnation"`
	Fence       []byte `json:"fence"`
	Manifest    []byte `json:"manifest"`
	Status      []byte `json:"status"`
	Receipt     []byte `json:"receipt"`
	Collection  []byte `json:"collection"`
	Cleanup     []byte `json:"cleanup"`
}

func ownerKey(fence *wire.Fence) Key {
	return Key{RequestID: fence.GetRequestId(), AttemptID: fence.GetAttemptId()}
}

func (s ownershipFiles) path(key Key) string {
	return filepath.Join(
		s.root,
		fmt.Sprintf("ownership-%x", sha256.Sum256([]byte(fmt.Sprintf("%q:%q", key.RequestID, key.AttemptID)))),
	)
}

func (receipt *ownerRecord) decode() (Ownership, error) {
	recorded := Ownership{
		Owner:     receipt.Owner,
		Root:      receipt.Root,
		SpoolRoot: receipt.Spool,
		BusyID:    receipt.Busy,
		Plan:      Plan{Fence: new(wire.Fence), Manifest: new(wire.Manifest)},
		Status:    new(wire.Status),
	}
	if len(receipt.Receipt) > 0 {
		recorded.Receipt = new(wire.Receipt)
	}
	if len(receipt.Collection) > 0 {
		recorded.Collection = new(wire.CollectionAck)
	}
	if len(receipt.Cleanup) > 0 {
		recorded.Cleanup = new(wire.CleanupReceipt)
	}
	for field, data := range receipt.fields(recorded) {
		if field.ProtoReflect().IsValid() {
			if err := proto.Unmarshal(*data, field); err != nil {
				return Ownership{}, ErrFrame
			}
		}
	}
	if receipt.ScopeID != "" {
		recorded.Scope = Scope{ID: receipt.ScopeID, Incarnation: receipt.Incarnation, Fence: recorded.Plan.Fence}
	}
	return recorded, nil
}

func (receipt *ownerRecord) fields(recorded Ownership) map[proto.Message]*[]byte {
	return map[proto.Message]*[]byte{
		recorded.Plan.Fence:    &receipt.Fence,
		recorded.Plan.Manifest: &receipt.Manifest,
		recorded.Status:        &receipt.Status,
		recorded.Receipt:       &receipt.Receipt,
		recorded.Collection:    &receipt.Collection,
		recorded.Cleanup:       &receipt.Cleanup,
	}
}

// Validate the retained return and its disposition before reattaching. A
// tombstone must prove the entire cleanup for this owner, not just exist.
func validCheckpoint(recorded Ownership) bool {
	if recorded.Receipt != nil {
		digest, err := ReceiptSHA256(recorded.Plan.Fence, recorded.Receipt)
		if err != nil || digest != recorded.Status.ReceiptSha256 || !boundReceipt(recorded.Plan, recorded.Receipt) {
			return false
		}
	} else if recorded.Status.ReceiptSha256 != "" {
		return false
	}
	if recorded.Collection != nil && !validDisposition(recorded.Collection, recorded) {
		return false
	}
	return validCleanup(recorded)
}

func validCleanup(recorded Ownership) bool {
	proof := recorded.Cleanup
	if proof == nil {
		return recorded.Status.Phase != wire.Phase_PHASE_CLEANED
	}
	return recorded.Status.Phase == wire.Phase_PHASE_CLEANED && proof.CleanupId == recorded.Owner &&
		proof.ScopeEmpty && proof.WorkspaceRemoved && proof.SpoolRemoved && proof.BusyReleased &&
		proof.Completed.IsValid() && (recorded.Receipt == nil || recorded.Collection != nil) && proto.Equal(proof.Collection, recorded.Collection)
}

func readOwnership(path string) (Ownership, uint64, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return Ownership{}, 0, fmt.Errorf("read ownership: %w", err)
	}
	var record ownerRecord
	if json.Unmarshal(data, &record) != nil || record.Revision == 0 {
		return Ownership{}, 0, ErrFrame
	}
	recorded, err := record.decode()
	return recorded, record.Revision, err
}

func (s ownershipFiles) Load(_ context.Context, key Key) (Ownership, uint64, error) {
	recorded, revision, err := readOwnership(s.path(key))
	if err == nil && ownerKey(recorded.Plan.Fence) != key {
		return Ownership{}, 0, ErrFrame
	}
	return recorded, revision, err
}

func (s ownershipFiles) List(context.Context) ([]Key, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, fmt.Errorf("list ownership: %w", err)
	}
	var keys []Key
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "ownership-") {
			continue
		}
		path := filepath.Join(s.root, entry.Name())
		recorded, _, loadErr := readOwnership(path)
		key := ownerKey(recorded.Plan.Fence)
		if loadErr != nil || path != s.path(key) {
			return nil, errors.Join(ErrFrame, loadErr)
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func (s ownershipFiles) Save(
	ctx context.Context,
	key Key,
	expected uint64,
	next Ownership,
) (revision uint64, err error) {
	dir, err := os.Open(filepath.Clean(s.root))
	if err != nil {
		return 0, fmt.Errorf("open ownership root: %w", err)
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	if opErr := unix.Flock(int(dir.Fd()), unix.LOCK_EX); opErr != nil {
		return 0, fmt.Errorf("lock ownership: %w", opErr)
	}
	prev, current, err := s.Load(ctx, key)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	if expected != current || ownerKey(next.Plan.Fence) != key ||
		current != 0 &&
			(prev.Owner != next.Owner || !proto.Equal(prev.Plan.Fence, next.Plan.Fence) || prev.Cleanup != nil) {
		return 0, ErrFrame
	}
	record := ownerRecord{
		Revision:    current + 1,
		Owner:       next.Owner,
		Root:        next.Root,
		Spool:       next.SpoolRoot,
		Busy:        next.BusyID,
		ScopeID:     next.Scope.ID,
		Incarnation: next.Scope.Incarnation,
	}
	for field, data := range record.fields(next) {
		if *data, err = proto.Marshal(field); err != nil {
			return 0, ErrFrame
		}
	}
	if opErr := publishPrivate(dir, s.path(key), record); opErr != nil {
		return 0, opErr
	}
	return record.Revision, nil
}

func publishPrivate(dir *os.File, path string, value any) (err error) {
	// A single writer holds the directory lock. Reuse its scratch file on
	// recovery if the previous process died before rename.
	tmp := filepath.Join(dir.Name(), ".pending")
	file, err := os.OpenFile(filepath.Clean(tmp), os.O_WRONLY|os.O_CREATE|os.O_TRUNC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("create checkpoint: %w", err)
	}
	if opErr := errors.Join(json.NewEncoder(file).Encode(value), file.Sync(), file.Close()); opErr != nil {
		return opErr
	}
	if opErr := os.Rename(tmp, path); opErr != nil {
		return fmt.Errorf("publish checkpoint: %w", opErr)
	}
	if opErr := dir.Sync(); opErr != nil {
		return fmt.Errorf("sync checkpoint: %w", opErr)
	}
	return nil
}

// uploadSet lives outside the install root. Only manifest digests can be
// opened; no path from a peer is interpreted as a local name.
type uploadSet struct {
	root  string
	sizes map[string]int64
}

func uploadsFor(recorded Ownership) (uploadSet, error) {
	uploads := uploadSet{root: filepath.Join(filepath.Dir(recorded.Root), "upload"), sizes: make(map[string]int64)}
	manifest := recorded.Plan.Manifest
	var blobs []*wire.Blob
	for _, files := range [][]*wire.File{manifest.Code, manifest.PortableInputs, manifest.Comparison.GetBaseFiles()} {
		for _, file := range files {
			blobs = append(blobs, file.GetContent())
		}
	}
	for _, obj := range manifest.Comparison.GetObjects() {
		blobs = append(blobs, obj.GetContent())
	}
	for _, edit := range manifest.Edits {
		if edit.GetDelete() == nil {
			blobs = append(blobs, edit.GetWrite().GetContent())
		}
	}
	for _, blob := range blobs {
		if !validSHA256(blob.GetSha256()) || blob.SizeBytes < 0 {
			return uploadSet{}, ErrFrame
		}
		if size, ok := uploads.sizes[blob.Sha256]; ok && size != blob.SizeBytes {
			return uploadSet{}, ErrFrame
		}
		uploads.sizes[blob.Sha256] = blob.SizeBytes
	}
	return uploads, nil
}

func (uploads uploadSet) put(chunk *wire.Chunk) (err error) {
	size, ok := uploads.sizes[chunk.Sha256]
	if !ok || chunk.Offset < 0 || len(chunk.Data) == 0 || int64(len(chunk.Data)) > size-chunk.Offset {
		return ErrFrame
	}
	file, err := os.OpenFile(filepath.Join(uploads.root, chunk.Sha256), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("open upload: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	stat, err := file.Stat()
	if err != nil || chunk.Offset > stat.Size() {
		return errors.Join(err, ErrFrame)
	}
	if chunk.Offset < stat.Size() {
		prior := make([]byte, len(chunk.Data))
		if _, err = file.ReadAt(prior, chunk.Offset); err != nil || !bytes.Equal(prior, chunk.Data) {
			return ErrFrame
		}
		return nil
	}
	_, err = file.WriteAt(chunk.Data, chunk.Offset)
	return errors.Join(err, file.Sync())
}

func (uploads uploadSet) Open(_ context.Context, digest string) (io.ReadCloser, error) {
	size, ok := uploads.sizes[digest]
	if !ok {
		return nil, ErrFrame
	}
	if size == 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	file, err := os.OpenFile(filepath.Clean(filepath.Join(uploads.root, digest)), os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("read upload: %w", err)
	}
	return file, nil
}

func (uploadSet) Close() error { return nil }

func (uploads uploadSet) verify(ctx context.Context) error {
	for digest, size := range uploads.sizes {
		file, err := uploads.Open(ctx, digest)
		if err != nil {
			return err
		}
		hash := sha256.New()
		n, err := io.Copy(hash, file)
		if opErr := errors.Join(err, file.Close()); opErr != nil {
			return opErr
		}
		if n != size || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
			return ErrFrame
		}
	}
	return nil
}
