package fleettransport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	// reviewedSinkFile is the private result of one reviewed attempt. It is
	// created exclusively, so a leftover from another attempt is never reused.
	reviewedSinkFile = "result.private"
	// reviewedSealFile records the digest of every collected output. Its
	// presence is the only evidence that the attempt finished and verified.
	reviewedSealFile = "sealed.json"
	// reviewedSinkMode is owner-only: the sink and its seal hold reporter output.
	reviewedSinkMode fs.FileMode = 0o600
)

// reviewedSink is the supervisor-owned durable result of one reviewed attempt.
// Writes past limit are refused and kept out of the file.
type reviewedSink struct {
	dir   string
	file  *os.File
	limit int64
	size  int64
}

// sealDigest is the exact size and SHA-256 of one collected output.
type sealDigest struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// sealRecord maps each approved output path to its verified digest.
type sealRecord struct {
	Outputs map[string]sealDigest `json:"outputs"`
}

// openReviewedSink creates the private result file in a private directory. The
// directory must be physical and owner-only; anything else is refused.
func openReviewedSink(dir string, limit int64) (*reviewedSink, error) {
	if !physicalDirectory(dir) {
		return nil, errIsolation
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm()&0o077 != 0 {
		return nil, errIsolation
	}
	file, err := openInRoot(dir, reviewedSinkFile, os.O_CREATE|os.O_EXCL|os.O_RDWR, reviewedSinkMode)
	if err != nil {
		return nil, errIsolation
	}
	return &reviewedSink{dir: dir, file: file, limit: limit}, nil
}

// openInRoot opens name inside dir through an os.Root, so a symlink that leads
// out of dir is refused. The root is closed here; the file outlives it.
func openInRoot(dir, name string, flag int, perm fs.FileMode) (*os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open reviewed sink directory: %w", err)
	}
	file, err := root.OpenFile(name, flag, perm)
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	if closeErr := root.Close(); closeErr != nil {
		return nil, errors.Join(closeErr, file.Close())
	}
	return file, nil
}

// readInRoot reads name inside dir through an os.Root, refusing any symlink
// that leads out of dir.
func readInRoot(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open reviewed sink directory: %w", err)
	}
	data, err := root.ReadFile(name)
	return data, errors.Join(err, root.Close())
}

// Write appends to the private file. Bytes past the limit are refused before
// anything is written, and the copy loop drains the pipe.
func (s *reviewedSink) Write(p []byte) (int, error) {
	if s.size+int64(len(p)) > s.limit {
		return 0, errReturn
	}
	n, err := s.file.Write(p)
	s.size += int64(n)
	if err != nil {
		return n, fmt.Errorf("write reviewed result: %w", err)
	}
	return n, nil
}

// result returns the bytes written so far, read through the open descriptor.
func (s *reviewedSink) result() ([]byte, error) {
	data, err := io.ReadAll(io.NewSectionReader(s.file, 0, s.size))
	if err != nil {
		return nil, fmt.Errorf("read reviewed result: %w", err)
	}
	return data, nil
}

// Close drops the handle. The file stays until fenced cleanup removes the directory.
func (s *reviewedSink) Close() error {
	if err := s.file.Close(); err != nil {
		return fmt.Errorf("close reviewed result: %w", err)
	}
	return nil
}

// finishReviewed makes the result durable, verifies every output with the
// approved layout and limits, and seals their digests before returning.
func finishReviewed(
	installed Installed,
	binding *ReviewedBinding,
	sink *reviewedSink,
	secrets [][]byte,
) (map[string][]byte, error) {
	result, err := sink.result()
	if err != nil {
		return nil, errReturn
	}
	if err = sink.file.Sync(); err != nil {
		return nil, errReturn
	}
	files, err := collectReviewed(installed, binding, result, secrets)
	if err != nil {
		return nil, err
	}
	if sealErr := writeReviewedSeal(sink.dir, digestOutputs(files)); sealErr != nil {
		return nil, sealErr
	}
	return files, nil
}

// reopenReviewed verifies a sealed sink without any launch. Missing, unsealed,
// or mismatched outputs are refused, never reconstructed.
func reopenReviewed(
	installed Installed,
	binding *ReviewedBinding,
	dir string,
	secrets [][]byte,
) (map[string][]byte, error) {
	seal, err := readReviewedSeal(dir)
	if err != nil {
		return nil, err
	}
	result, err := readInRoot(dir, reviewedSinkFile)
	if err != nil {
		return nil, errReturn
	}
	files, err := collectReviewed(installed, binding, result, secrets)
	if err != nil {
		return nil, err
	}
	digests := digestOutputs(files)
	if len(digests) != len(seal.Outputs) {
		return nil, errReturn
	}
	for path, digest := range digests {
		if seal.Outputs[path] != digest {
			return nil, errReturn
		}
	}
	return files, nil
}

func digestOutputs(files map[string][]byte) map[string]sealDigest {
	digests := make(map[string]sealDigest, len(files))
	for path, data := range files {
		digests[path] = sealDigest{Size: int64(len(data)), SHA256: sourceHash(data)}
	}
	return digests
}

// writeReviewedSeal publishes the seal atomically and durably. An existing seal
// is refused, so a finished attempt cannot be re-sealed with different outputs.
func writeReviewedSeal(dir string, outputs map[string]sealDigest) error {
	if _, err := os.Lstat(filepath.Join(dir, reviewedSealFile)); !errors.Is(err, fs.ErrNotExist) {
		return errReturn
	}
	data, err := json.Marshal(sealRecord{Outputs: outputs})
	if err != nil {
		return errReturn
	}
	return publishDurable(dir, reviewedSealFile, data)
}

// publishDurable writes name beside its temporary file, fsyncs it, renames it
// into place, and fsyncs the directory so the publication survives a crash.
func publishDurable(dir, name string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errReturn
	}
	return errors.Join(writeDurable(root, name, data), root.Close())
}

// writeDurable is publishDurable inside an open root, so the temporary file,
// the rename and the directory fsync all stay within the sink directory.
func writeDurable(root *os.Root, name string, data []byte) error {
	tmp := name + ".tmp"
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, reviewedSinkMode)
	if err != nil {
		return errReturn
	}
	_, err = file.Write(data)
	err = errors.Join(err, file.Sync(), file.Close())
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		return errors.Join(errReturn, root.Remove(tmp))
	}
	parent, err := root.Open(".")
	if err != nil {
		return errReturn
	}
	return errors.Join(parent.Sync(), parent.Close())
}

// readReviewedSeal loads the seal, refusing it when it is absent or not a regular file.
func readReviewedSeal(dir string) (sealRecord, error) {
	info, err := os.Lstat(filepath.Join(dir, reviewedSealFile))
	if err != nil || !info.Mode().IsRegular() {
		return sealRecord{}, errReturn
	}
	data, err := readInRoot(dir, reviewedSealFile)
	if err != nil {
		return sealRecord{}, errReturn
	}
	var seal sealRecord
	if err = json.Unmarshal(data, &seal); err != nil || seal.Outputs == nil {
		return sealRecord{}, errReturn
	}
	return seal, nil
}
