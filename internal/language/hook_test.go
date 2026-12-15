package language

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHookProjectOnly(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write("a.rs", "broken")
	write("b.cs", "broken")
	write(".envrc", "")
	write("rust-analyzer", "#!/bin/sh\ntouch "+dir+"/unsafe")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	write("direnv", "#!/bin/sh\necho '{}'\n")
	for _, input := range []string{
		`{"tool_input":{"file_path":"a.rs"}}`,
		`{"tool_input":{"command":"*** Begin Patch\n*** Update File: b.cs\n*** End Patch"}}`,
	} {
		var out strings.Builder
		err := Hook(context.Background(), dir, strings.NewReader(input), &out)
		if err != nil || !strings.Contains(out.String(), "additionalContext") ||
			!strings.Contains(out.String(), "unavailable") {
			t.Errorf("%v %s", err, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "unsafe")); !os.IsNotExist(err) {
		t.Fatal("ran ambient tool")
	}
}

// The fixture is a compiled peer. Only the closure provider is on the harness PATH.
func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "direnv":
		cwd, _ := os.Getwd()
		fmt.Printf(`{"PATH":%q,"PROJECT_FLAG":"direnv"}`, filepath.Join(cwd, "tools"))
	case "devenv":
		cwd, _ := os.Getwd()
		fmt.Printf(
			`{"variables":{"PATH":{"type":"exported","value":%q},"PROJECT_FLAG":{"type":"exported","value":"devenv"}}}`,
			filepath.Join(cwd, "tools"),
		)
	case "rust-analyzer", "game-lsp":
		peer()
	default:
		os.Exit(m.Run())
	}
}

func peer() {
	input := bufio.NewReader(os.Stdin)
	c := client{in: input, out: os.Stdout}
	for {
		msg, err := c.read()
		if err != nil {
			return
		}
		switch msg.Method {
		case "initialize":
			_ = c.send(rpc{"id": 1, "result": rpc{"capabilities": rpc{"diagnosticProvider": rpc{}}}})
		case "textDocument/diagnostic":
			note := strings.Join(
				[]string{
					os.Getenv("PROJECT_FLAG"),
					filepath.Base(os.Args[0]),
					strings.Join(os.Args[1:], " "),
					os.Getenv("PROVIDER_SECRET"),
				},
				" ",
			)
			_ = c.send(rpc{"id": 2, "result": rpc{"items": []rpc{{"message": note}}}})
			return
		}
	}
}

func TestCompiledWorkspaceServers(t *testing.T) {
	for _, fixture := range []struct{ provider, file, config, server, edit, expect string }{
		{"direnv", ".envrc", "", "rust-analyzer", `{"tool_input":{"file_path":"src.rs"}}`, "direnv rust-analyzer"},
		{"devenv", "devenv.nix", "[cs]\nlanguage='csharp'\ncommand=['./tools/game-lsp','--stdio']", "game-lsp", `{"tool_input":{"command":"*** Update File: main.cs\n"}}`, "devenv game-lsp --stdio"},
	} {
		t.Run(fixture.provider, func(t *testing.T) {
			root := t.TempDir()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			binary, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string][]byte{fixture.file: nil, "src.rs": nil, "main.cs": nil, ".orrery/languages.toml": []byte(fixture.config), "bootstrap/" + fixture.provider: binary, "tools/" + fixture.server: binary} {
				file := filepath.Join(root, name)
				if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(file, data, 0700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PROVIDER_SECRET", "private")
			t.Setenv("PATH", filepath.Join(root, "bootstrap"))
			var output strings.Builder
			err = Hook(t.Context(), root, strings.NewReader(fixture.edit), &output)
			if err != nil || !strings.Contains(output.String(), fixture.expect) ||
				strings.Contains(output.String(), "private") {
				t.Fatalf("%v %s", err, output.String())
			}
		})
	}
}

func TestWorkspaceLoading(t *testing.T) {
	t.Parallel()
	spec, err := lookup(t.TempDir(), ".rs")
	if err != nil {
		t.Fatal(err)
	}
	const uri = "file:///work/a.rs"
	var wire, requests strings.Builder
	server := client{out: &wire}
	for _, msg := range []rpc{
		{"id": 1, "result": rpc{"capabilities": rpc{"diagnosticProvider": rpc{}}}},
		{"id": 2, "result": rpc{"items": []rpc{}}},
		{"method": "textDocument/publishDiagnostics", "params": rpc{"uri": uri, "diagnostics": []rpc{{"message": "type mismatch"}}}},
	} {
		if err = server.send(msg); err != nil {
			t.Fatal(err)
		}
	}
	c := client{in: bufio.NewReader(strings.NewReader(wire.String())), out: &requests, spec: spec, uri: uri}
	feedback, err := c.run("file:///work", "let a:i32=true;")
	if err != nil || !strings.Contains(feedback, "type mismatch") {
		t.Fatalf("lost diagnostics after empty initial pull: %s %v", feedback, err)
	}
}
