package conversation

import (
	"bytes"
	"os"
	"testing"
)

// writeFile replaces the file at path with data.
func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
}

// appendText appends data to the file at path.
func appendText(t *testing.T, path, data string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("open for append: %v", err)
	}
	if _, err := file.WriteString(data); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close after append: %v", err)
	}
}

// overwriteInPlace replaces the bytes old in the file at path with replacement, at the same offset.
func overwriteInPlace(t *testing.T, path, old, replacement string) {
	t.Helper()
	if len(old) != len(replacement) {
		t.Fatalf("overwrite lengths differ: %d and %d", len(old), len(replacement))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	at := bytes.Index(data, []byte(old))
	if at < 0 {
		t.Fatalf("%q not found in file", old)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open for overwrite: %v", err)
	}
	if _, err := file.WriteAt([]byte(replacement), int64(at)); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close after overwrite: %v", err)
	}
}
