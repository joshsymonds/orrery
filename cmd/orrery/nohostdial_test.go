package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// nohostdialRepo is the repository root, relative to this package's directory, which go test runs in.
const nohostdialRepo = "../.."

// nohostdialClientName reports whether name is one of the controller-side node client's names, which a package outside
// internal/node must not use as node.name.
func nohostdialClientName(name string) bool {
	switch name {
	case "NewClient", "Client", "NewRemoteHost", "ClientConfig":
		return true
	}
	return false
}

// nohostdialDialName reports whether name is a call that opens a connection.
func nohostdialDialName(name string) bool {
	switch name {
	case "Dial", "DialContext", "DialTimeout":
		return true
	}
	return false
}

// nohostdialListenName reports whether name is a call that binds a listener or serves one.
func nohostdialListenName(name string) bool {
	switch name {
	case "Listen", "ListenTCP", "ListenUnix", "ListenPacket", "Serve", "ServeTLS":
		return true
	}
	return false
}

// nohostdialFinding is one construct that a scan of the sources reports: its kind, and where it is.
type nohostdialFinding struct {
	kind string
	at   string
}

// nohostdialScan returns the findings of file: each reference to the controller-side node client, each dial whose
// arguments name an Address, which is a hosts.toml host's agent address, and each call that binds or serves a listener.
func nohostdialScan(fset *token.FileSet, file *ast.File) []nohostdialFinding {
	var out []nohostdialFinding
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if ident, ok := x.X.(*ast.Ident); ok && ident.Name == "node" && nohostdialClientName(x.Sel.Name) {
				out = append(out, nohostdialFinding{kind: "node client", at: fset.Position(x.Pos()).String()})
			}
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if nohostdialDialName(sel.Sel.Name) && argsNameAddress(x.Args) {
				out = append(out, nohostdialFinding{kind: "agent dial", at: fset.Position(x.Pos()).String()})
			}
			if nohostdialListenName(sel.Sel.Name) {
				out = append(out, nohostdialFinding{kind: "listener", at: fset.Position(x.Pos()).String()})
			}
		}
		return true
	})
	return out
}

// argsNameAddress reports whether one of args, or an expression within one, selects a field named Address.
func argsNameAddress(args []ast.Expr) bool {
	found := false
	for _, arg := range args {
		ast.Inspect(arg, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Address" {
				found = true
			}
			return !found
		})
	}
	return found
}

// nohostdialGoFiles returns the non-test Go files under each of dirs. A walk does not enter excluded, when it is not
// empty.
func nohostdialGoFiles(t *testing.T, dirs []string, excluded string) []string {
	t.Helper()
	var paths []string
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if excluded != "" && path == excluded {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				paths = append(paths, path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	return paths
}

// nohostdialParse parses the Go file at path, and fails the test when it does not parse.
func nohostdialParse(t *testing.T, fset *token.FileSet, path string) *ast.File {
	t.Helper()
	file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return file
}

// nohostdialSnippet parses src as a Go file, and returns its findings. A test runs it on source it knows to hold each
// construct, so that a scan which finds nothing is shown to find nothing because nothing is there.
func nohostdialSnippet(t *testing.T, src string) []nohostdialFinding {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "snippet.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse snippet: %v", err)
	}
	return nohostdialScan(fset, file)
}

// nohostdialKinds returns the kinds of findings, each once.
func nohostdialKinds(findings []nohostdialFinding) map[string]bool {
	kinds := make(map[string]bool)
	for _, f := range findings {
		kinds[f.kind] = true
	}
	return kinds
}

// TestNoHostDialSourcesHaveNoControllerClientOrAgentDial scans every non-test Go file under cmd/ and internal/, outside
// internal/node, for a reference to the controller-side node client and for a dial whose arguments name a hosts.toml
// host's agent Address. The controller reaches a host through the host's inbox, so no package outside the node's agent
// side calls a host. The scan first finds each of the two in a snippet, so that its empty result is a real one.
func TestNoHostDialSourcesHaveNoControllerClientOrAgentDial(t *testing.T) {
	kinds := nohostdialKinds(nohostdialSnippet(t, `package p

func f() {
	_ = node.NewClient(cfg)
	_, _ = d.DialContext(ctx, "tcp", host.Address)
}
`))
	if !kinds["node client"] || !kinds["agent dial"] {
		t.Fatalf("the scan finds %v in a snippet that names the node client and dials an Address, want both kinds",
			kinds)
	}

	fset := token.NewFileSet()
	dirs := []string{filepath.Join(nohostdialRepo, "cmd"), filepath.Join(nohostdialRepo, "internal")}
	excluded := filepath.Join(nohostdialRepo, "internal", "node")
	paths := nohostdialGoFiles(t, dirs, excluded)
	if len(paths) == 0 {
		t.Fatal("the scan found no Go files under cmd/ and internal/")
	}
	for _, path := range paths {
		for _, f := range nohostdialScan(fset, nohostdialParse(t, fset, path)) {
			if f.kind == "node client" || f.kind == "agent dial" {
				t.Errorf("%s: %s at %s, want the controller to reach a host only through its inbox", f.kind, path, f.at)
			}
		}
	}
}

// TestNoHostDialAgentServesNoListener scans every non-test Go file of internal/node for a call that binds a listener or
// serves one. The agent has no address to listen on: the controller reaches it through the host's inbox, and the node
// dials out through its sessions socket. The scan first finds each construct in a snippet.
func TestNoHostDialAgentServesNoListener(t *testing.T) {
	kinds := nohostdialKinds(nohostdialSnippet(t, `package p

func f() {
	ln, _ := net.Listen("tcp", addr)
	_ = srv.Serve(ln)
}
`))
	if !kinds["listener"] {
		t.Fatalf("the scan finds %v in a snippet that listens and serves, want a listener", kinds)
	}

	fset := token.NewFileSet()
	paths := nohostdialGoFiles(t, []string{filepath.Join(nohostdialRepo, "internal", "node")}, "")
	if len(paths) == 0 {
		t.Fatal("the scan found no Go files under internal/node")
	}
	for _, path := range paths {
		for _, f := range nohostdialScan(fset, nohostdialParse(t, fset, path)) {
			if f.kind == "listener" {
				t.Errorf("listener call at %s, want the agent to serve no listener", f.at)
			}
		}
	}
}

// TestNoHostDialNodeRefusesListen runs orrery node with every flag it needs and with --listen. The flag is an unknown
// flag, so the node is refused as a usage error that names it, and nothing starts.
func TestNoHostDialNodeRefusesListen(t *testing.T) {
	secret := nodeAgentSecretFile(t, nodeAgentSecret)
	args := []string{
		"node",
		"--controller", nodeAgentController, "--relay", nodeAgentRelay, "--secret-file", secret,
		"--listen", "127.0.0.1:0",
	}
	var stdout, stderr bytes.Buffer
	code := run(args, nil, &stdout, &stderr, envFrom(nil))
	if code != exitUsage || !strings.Contains(stderr.String(), "-listen") {
		t.Fatalf("orrery node --listen: exit %d, stderr %q; want exit %d and an unknown-flag error that names -listen",
			code, stderr.String(), exitUsage)
	}
}

// TestNoHostDialNodeUnitPassesNoListen reads the orrery-node unit of the home-manager module. Its ExecStart passes no
// --listen, and the module still declares each fleet option that the base declares, with its type. A nix-config that uses
// the module is not evaluated here.
func TestNoHostDialNodeUnitPassesNoListen(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(nohostdialRepo, "nix", "home-manager.nix"))
	if err != nil {
		t.Fatalf("read the home-manager module: %v", err)
	}
	src := string(raw)

	_, rest, ok := strings.Cut(src, "ExecStart = lib.escapeShellArgs (")
	if !ok {
		t.Fatal("the module has no ExecStart of the orrery-node unit")
	}
	unit, _, ok := strings.Cut(rest, "Restart = ")
	if !ok {
		t.Fatal("the module's ExecStart is not followed by Restart")
	}
	if strings.Contains(unit, "--listen") {
		t.Errorf("the orrery-node ExecStart passes --listen, want the node to take no listen address")
	}

	start := strings.Index(src, "options.programs.orrery.node = {")
	if start < 0 {
		t.Fatal("the module declares no fleet options under programs.orrery.node")
	}
	fleet, _, ok := strings.Cut(src[start:], "config = lib.mkIf cfg.node.enable")
	if !ok {
		t.Fatal("the fleet options are not followed by the orrery-node config")
	}
	if !regexp.MustCompile(`enable = lib\.mkEnableOption `).MatchString(fleet) {
		t.Error("the fleet options lack enable, declared with lib.mkEnableOption")
	}
	for name, typ := range map[string]string{
		"controller":    "lib.types.str",
		"host":          "lib.types.str",
		"sessionSocket": "lib.types.nullOr lib.types.str",
		"addresses":     "lib.types.nullOr (lib.types.attrsOf lib.types.str)",
		"relayPort":     "lib.types.nullOr lib.types.port",
		"agentPort":     "lib.types.nullOr lib.types.port",
		"roots":         "lib.types.listOf lib.types.str",
		"holderScope":   "lib.types.str",
		"secretFile":    "lib.types.nullOr lib.types.str",
		"environment":   "lib.types.listOf lib.types.str",
	} {
		declared := regexp.MustCompile(`\b` + name + ` = lib\.mkOption \{\s*type = ` + regexp.QuoteMeta(typ) + `;`)
		if !declared.MatchString(fleet) {
			t.Errorf("the fleet option %s is not declared with type %s", name, typ)
		}
	}
}
