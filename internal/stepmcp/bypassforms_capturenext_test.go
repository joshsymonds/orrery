package stepmcp

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestBypassFormsGoneInCaptureNext checks that CaptureNext, the line evidence_capture's result gives after the capture
// id, names no removed `orrery evidence` form, nor the subcommand spelling of one, and that the doc comment of
// CaptureNext names none either: the comment is where the removed form was, so the check fails while it still names it.
func TestBypassFormsGoneInCaptureNext(t *testing.T) {
	t.Parallel()
	forms := []string{
		"orrery evidence", "evidence capture", "evidence attach", "evidence captures", "evidence leave", "evidence get",
	}
	doc := captureNextDoc(t)
	for _, form := range forms {
		if strings.Contains(CaptureNext, form) {
			t.Errorf("CaptureNext names the removed form %q: %q", form, CaptureNext)
		}
		if strings.Contains(doc, form) {
			t.Errorf("the doc comment of CaptureNext names the removed form %q: %q", form, doc)
		}
	}
}

// captureNextDoc returns the doc comment of the constant CaptureNext, as the source of evidencetools.go gives it.
func captureNextDoc(t *testing.T) string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "evidencetools.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse evidencetools.go: %v", err)
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || len(value.Names) != 1 || value.Names[0].Name != "CaptureNext" {
				continue
			}
			group := gen.Doc
			if value.Doc != nil {
				group = value.Doc
			}
			if group == nil {
				t.Fatal("CaptureNext has no doc comment")
			}
			return group.Text()
		}
	}
	t.Fatal("evidencetools.go declares no CaptureNext")
	return ""
}
