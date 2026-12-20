package witness

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ReadPNG opens the private file returned by the peer's CLI inside the
// isolated world. Both plan_get and proof_get must keep bytes out of stdout.
func ReadPNG(stdout []byte) ([]byte, error) {
	var file struct {
		Path     string `json:"path"`
		SHA256   string `json:"sha256"`
		MIMEType string `json:"mimeType"`
		Size     int    `json:"size"`
	}
	decoder := json.NewDecoder(bytes.NewReader(stdout))
	decoder.DisallowUnknownFields()
	if !json.Valid(stdout) || decoder.Decode(&file) != nil || file.MIMEType != "image/png" {
		return nil, errors.New("expected a single PNG file description")
	}
	dir := filepath.Dir(file.Path)
	parent, err := os.Lstat(dir)
	if err != nil || !parent.IsDir() || parent.Mode().Perm() != 0o700 || filepath.Dir(dir) != os.TempDir() {
		return nil, errors.New("PNG outside a private temporary directory")
	}
	info, err := os.Lstat(file.Path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return nil, errors.New("expected a private PNG file")
	}
	data, err := os.ReadFile(file.Path)
	if err != nil || len(data) != file.Size || fmt.Sprintf("%x", sha256.Sum256(data)) != file.SHA256 {
		return nil, errors.New("PNG file differs from CLI metadata")
	}
	return data, nil
}
