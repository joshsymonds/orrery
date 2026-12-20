package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Retain only the declared files, including available outputs of a failed
// command. The engine independently streams and verifies every cited file.
func (s *step) collect(root *os.Root, dir string, paths []string) {
	for _, path := range paths {
		out, err := measureFile(root, path)
		if err != nil {
			if s.State == observed {
				s.stop(missing, "required outputs")
			}
			s.Reason += fmt.Sprintf(" (%s: %v)", path, err)
			continue
		}
		out.Run, out.Name = s.req.AttemptID, dir+"/"+path
		s.Outputs = append(s.Outputs, out)
		s.obs.Outputs = append(s.obs.Outputs, out)
	}
}

func measureFile(root *os.Root, path string) (*v1.ProofRecord_Output, error) {
	if !fs.ValidPath(path) {
		return nil, fs.ErrInvalid
	}
	before, err := root.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("stat: %w", err)
	}
	stat, ok := before.Sys().(*syscall.Stat_t)
	if !before.Mode().IsRegular() || !ok || stat.Nlink != 1 {
		return nil, fmt.Errorf("expected a regular file with one link")
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return nil, fmt.Errorf("file replaced")
	}
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil || size != before.Size() {
		return nil, fmt.Errorf("incomplete output")
	}
	return &v1.ProofRecord_Output{
		Kind:      "artifact",
		Size:      &size,
		Sha256:    fmt.Sprintf("%x", h.Sum(nil)),
		Integrity: observed,
	}, nil
}
