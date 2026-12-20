package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/joshsymonds/orrery/internal/stepmcp"
)

func TestBlueprintImageText(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	data := []byte("abc")
	result := stepmcp.ToolResult{Content: []stepmcp.Content{{Type: "image", MIMEType: "image/png", Data: data}}}
	var buf bytes.Buffer
	if err := printToolResult(&buf, result); err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Path, MIMEType, SHA256 string
		Size                   int
	}
	if json.Unmarshal(buf.Bytes(), &ref) != nil || bytes.Contains(buf.Bytes(), []byte("YWJj")) ||
		ref.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) ||
		ref.MIMEType != "image/png" ||
		ref.Size != len(data) {
		t.Fatalf("missing image pointer: %s", buf.String())
	}
	if err := writeReference(ref.Path, []byte("replace")); err == nil {
		t.Error("image was overwritten")
	}
	saved, err := os.ReadFile(ref.Path)
	if err != nil || !bytes.Equal(saved, data) {
		t.Fatal("image bytes lost")
	}
	info, err := os.Stat(ref.Path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("image not private")
	}
}
