package enginehost

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Only reviewed exchanges use this path. The declared digest binds chunks
// across file opens. The result itself is parsed from the exact bytes staged
// here, so no second host read can replace the report after validation.
func (c evidenceCapture) keepProjectFile(
	ctx context.Context,
	root, path string,
	want *v1.ProofRecord_Output,
	decode func(io.Reader) error,
) (store.EvidenceArtifact, error) {
	var zero store.EvidenceArtifact
	info, ok := artifactFile(ctx, c.host, root, root, path)
	if !ok || info.Size() < 0 {
		return zero, fmt.Errorf("%w: %s is not a rooted regular file", proof.ErrIntegrity, path)
	}
	size := info.Size()
	if want != nil && (want.Size == nil || want.GetSize() != size || want.Sha256 == "") {
		return zero, fmt.Errorf(
			"%w: %s has %d bytes, declared %d, expected a size and digest",
			proof.ErrIntegrity,
			path,
			size,
			want.GetSize(),
		)
	}
	hash, name, err := c.blobs.putStream(evidenceExt(path), size, func(tmp io.ReadWriteSeeker) (string, error) {
		digest, copyErr := c.copyProjectFile(ctx, root, path, size, tmp)
		if copyErr != nil {
			return "", copyErr
		}
		if want != nil && digest != want.Sha256 {
			return "", fmt.Errorf("%w: SHA-256 %s, expected %s", proof.ErrIntegrity, digest, want.Sha256)
		}
		if decode != nil {
			if err := c.decodeProjectFile(ctx, root, path, info, tmp, decode); err != nil {
				return "", err
			}
		}
		if cancelErr := ctx.Err(); cancelErr != nil {
			return "", fmt.Errorf("publish: %w", cancelErr)
		}
		return digest, nil
	})
	if err != nil {
		return zero, fmt.Errorf("stage %s (%d bytes): %w", path, size, err)
	}
	return store.EvidenceArtifact{Path: path, State: artifactKept, Hash: hash, Blob: name, Size: size}, nil
}

func (c evidenceCapture) decodeProjectFile(
	ctx context.Context,
	root, path string,
	info fs.FileInfo,
	tmp io.ReadSeeker,
	decode func(io.Reader) error,
) error {
	after, stable := artifactFile(ctx, c.host, root, root, path)
	if !stable || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return fmt.Errorf("%w: result changed during transfer", proof.ErrIntegrity)
	}
	if _, seekErr := tmp.Seek(0, io.SeekStart); seekErr != nil {
		return fmt.Errorf("rewind: %w", seekErr)
	}
	return decode(tmp)
}

func (c evidenceCapture) copyProjectFile(
	ctx context.Context,
	root, path string,
	size int64,
	tmp io.Writer,
) (string, error) {
	h := sha256.New()
	sink := io.MultiWriter(tmp, h)
	// A zero-byte file must also pass the rooted open and exact size check.
	for offset := int64(0); ; {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("read at %d: %w", offset, err)
		}
		data, err := c.host.ReadRootedChunk(ctx, root, path, offset, size)
		if err != nil {
			return "", fmt.Errorf("read at %d: %w", offset, err)
		}
		if int64(len(data)) != min(size-offset, int64(hostexec.RootedChunkSize)) {
			return "", fmt.Errorf("%w: unexpected chunk of %d bytes at %d", proof.ErrIntegrity, len(data), offset)
		}
		if _, err = sink.Write(data); err != nil {
			return "", fmt.Errorf("write at %d: %w", offset, err)
		}
		offset += int64(len(data))
		if offset == size {
			break
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
