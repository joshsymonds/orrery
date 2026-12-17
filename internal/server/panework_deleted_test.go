package server_test

import (
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// nodeImportPath is the import path of the internal/node package, which panehosts.go must not import.
const nodeImportPath = "github.com/joshsymonds/orrery/internal/node"

// inboxRow is one row of a host's inbox, as the store file holds it: the item's id and the name of its kind, the
// marshaled Result of the item, nil until one settles it, and the time the item settled, which is NULL until then.
type inboxRow struct {
	id      int64
	kind    string
	result  []byte
	settled sql.NullInt64
}

// inboxRows returns every row of host's inbox, settled or not, in id order. It reads the store's file, as inboxKinds
// does, since the store offers no read of settled items.
func (r *paneWorkRig) inboxRows(t *testing.T, host string) []inboxRow {
	t.Helper()
	db, err := pgtest.Open(t, r.path)
	if err != nil {
		t.Fatalf("open store for the inbox: %v", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close store for the inbox: %v", closeErr)
		}
	}()
	rows, err := db.QueryContext(
		t.Context(), "SELECT id, kind, result, settled FROM host_inbox WHERE host = $1 ORDER BY id", host,
	)
	if err != nil {
		t.Fatalf("read the inbox of %s: %v", host, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			t.Errorf("close the inbox rows: %v", closeErr)
		}
	}()
	var out []inboxRow
	for rows.Next() {
		var row inboxRow
		var kind int64
		if err = rows.Scan(&row.id, &kind, &row.result, &row.settled); err != nil {
			t.Fatalf("read the inbox of %s: %v", host, err)
		}
		row.kind = kindNameOf(kind)
		out = append(out, row)
	}
	if err = rows.Err(); err != nil {
		t.Fatalf("read the inbox of %s: %v", host, err)
	}
	return out
}

// settledAnswer returns the answer that a Result carries: the orrery.v1 message set in its answer oneof. It fails the
// test when no answer is set.
func settledAnswer(t *testing.T, result *fleetv1.Result) proto.Message {
	t.Helper()
	msg := result.ProtoReflect()
	field := msg.WhichOneof(msg.Descriptor().Oneofs().ByName("answer"))
	if field == nil {
		t.Fatalf("the Result carries no answer")
	}
	return msg.Get(field).Message().Interface()
}

// TestPaneWorkRemoteCallsAnswerFromTheResult runs each of the eight Panes calls that act on a pane, in turn, on the
// pane of routingHost through the controller. After each call the inbox of routingHost holds one item more, of the
// call's kind, and a Result settles that item with ok set and the answer the call returned. The fake agent is dialed by
// none of the calls.
func TestPaneWorkRemoteCallsAnswerFromTheResult(t *testing.T) {
	t.Parallel()
	panes, rig, _, remote := pairedPaneWork(t)
	for _, call := range paneWorkCalls() {
		before := len(rig.inboxRows(t, routingHost))
		msg, err := call.call(t, panes, routingHost, routingPane, remote)
		if err != nil {
			t.Fatalf("%s on %s: %v", call.name, routingHost, err)
		}
		rows := rig.inboxRows(t, routingHost)
		if len(rows) != before+1 {
			t.Fatalf("%s on %s left the inbox with %d items, want %d", call.name, routingHost, len(rows), before+1)
		}
		item := rows[before]
		if item.kind != call.kind {
			t.Fatalf("%s on %s queued a %s item, want a %s item", call.name, routingHost, item.kind, call.kind)
		}
		if !item.settled.Valid || item.result == nil {
			t.Fatalf("item %d of %s is not settled by a Result", item.id, routingHost)
		}
		var result fleetv1.Result
		if err = proto.Unmarshal(item.result, &result); err != nil {
			t.Fatalf("read the Result of item %d of %s: %v", item.id, routingHost, err)
		}
		if !result.GetOk() {
			t.Fatalf("the Result of item %d of %s failed: %s", item.id, routingHost, result.GetDetail())
		}
		if answer := settledAnswer(t, &result); !proto.Equal(answer, msg) {
			t.Fatalf("%s on %s answered %v, want the answer its Result carries, %v",
				call.name, routingHost, msg, answer)
		}
		t.Logf("%s on %s queued item %d (%s); its Result answered the call", call.name, routingHost, item.id, item.kind)
	}
	dials := rig.dials.Load()
	if dials != 0 {
		t.Fatalf("the fake agent of %s was dialed %d times across the eight calls, want none", routingHost, dials)
	}
	t.Logf("the fake agent of %s was dialed %d times across the eight calls", routingHost, dials)
}

// namesIdent reports whether file holds an identifier named name. A comment or a string does not count.
func namesIdent(file *ast.File, name string) bool {
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		if ident, ok := n.(*ast.Ident); ok && ident.Name == name {
			found = true
		}
		return !found
	})
	return found
}

// clientMethodNames returns the names of the methods that the Go files of dir declare on the type Client, including
// the files of its tests. A method is declared on Client when its receiver names Client, through a pointer or not.
func clientMethodNames(t *testing.T, dir string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	fset := token.NewFileSet()
	methods := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".go" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		file, parseErr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", path, parseErr)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
				continue
			}
			if receiverTypeName(fn.Recv.List[0].Type) == "Client" {
				methods[fn.Name.Name] = true
			}
		}
	}
	return methods
}

// receiverTypeName returns the name of the type that a method receiver names, through one pointer, or "" when the
// receiver names no plain type.
func receiverTypeName(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

// TestPaneWorkSourceHoldsNoAgentCalls parses the source of panehosts.go and of the node package with go/parser. It
// requires that panehosts.go imports no internal/node and names no agents map, and that the Client of internal/node
// declares no Panes, HTTPClient or Folder method. Each check that passes is logged.
func TestPaneWorkSourceHoldsNoAgentCalls(t *testing.T) {
	t.Parallel()
	router, err := parser.ParseFile(token.NewFileSet(), "panehosts.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse panehosts.go: %v", err)
	}
	for _, imp := range router.Imports {
		path, unquoteErr := strconv.Unquote(imp.Path.Value)
		if unquoteErr != nil {
			t.Fatalf("read the import %s of panehosts.go: %v", imp.Path.Value, unquoteErr)
		}
		if path == nodeImportPath {
			t.Fatalf("panehosts.go imports %s, want no import of internal/node", path)
		}
	}
	t.Logf("panehosts.go imports no internal/node: checked its %d imports", len(router.Imports))
	if namesIdent(router, "agents") {
		t.Fatalf("panehosts.go names an agents identifier, want no agents map")
	}
	t.Logf("panehosts.go declares no agents map: no identifier in it is named agents")

	methods := clientMethodNames(t, "../node")
	for _, name := range []string{"Panes", "HTTPClient", "Folder"} {
		if methods[name] {
			t.Fatalf("internal/node's Client declares a %s method, want none", name)
		}
		t.Logf("internal/node's Client declares no %s method", name)
	}
}
