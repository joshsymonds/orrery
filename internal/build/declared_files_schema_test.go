package build

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestDeclaredFilesSchemaAcceptsDeclaredFilesAndQuestion: the implementer's return may carry declared_files, a list of
// objects that each name a non-empty path and a non-empty reason, and a question. A declared file with no reason is
// refused, and parseImplementerReturn reads both fields back.
func TestDeclaredFilesSchemaAcceptsDeclaredFilesAndQuestion(t *testing.T) {
	t.Parallel()
	ret := `{"status":"done","summary":"built it","commit":"abc1234",` +
		`"declared_files":[{"path":"internal/enginehost/record.go","reason":"the gate reads the record it changes"}],` +
		`"question":"does the wake keep its order?"}`
	if err := implementerReturnError(t, ret); err != nil {
		t.Fatalf("schema refused a return with declared_files and question: %v", err)
	}
	for _, bad := range []string{
		`{"status":"done","summary":"built it","declared_files":[{"path":"a.go"}]}`,
		`{"status":"done","summary":"built it","declared_files":[{"path":"a.go","reason":""}]}`,
	} {
		if err := implementerReturnError(t, bad); err == nil {
			t.Errorf("schema accepted %s, want a refusal", bad)
		}
	}

	got, ok := parseImplementerReturn(ret)
	if !ok {
		t.Fatalf("parseImplementerReturn(%s) reports the return unreadable", ret)
	}
	wantFiles := []store.DeclaredFile{
		{Path: "internal/enginehost/record.go", Reason: "the gate reads the record it changes"},
	}
	if !reflect.DeepEqual(got.DeclaredFiles, wantFiles) {
		t.Errorf("declared files = %v, want %v", got.DeclaredFiles, wantFiles)
	}
	if want := "does the wake keep its order?"; got.Question != want {
		t.Errorf("question = %q, want %q", got.Question, want)
	}
}

// TestDeclaredFilesParseRefusesAValueThatIsNotAListOfFiles: a return whose declared_files is not a list of objects
// with a path and a reason is unreadable, as a malformed gate_changes is.
func TestDeclaredFilesParseRefusesAValueThatIsNotAListOfFiles(t *testing.T) {
	t.Parallel()
	for _, ret := range []string{
		`{"status":"done","summary":"built it","declared_files":"a.go"}`,
		`{"status":"done","summary":"built it","declared_files":["a.go"]}`,
	} {
		if _, ok := parseImplementerReturn(ret); ok {
			t.Errorf("parseImplementerReturn(%s) reads the return, want unreadable", ret)
		}
	}
}
