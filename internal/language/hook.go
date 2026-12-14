// Package language supplies workspace diagnostics to native harness edit hooks.
package language

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

type server struct {
	SettleMillis          int            `toml:"settleMillis"`
	Language              string         `toml:"language"`
	Command               []string       `toml:"command"`
	Settings              map[string]any `toml:"settings"`
	InitializationOptions map[string]any `toml:"initializationOptions"`
}

type event struct {
	Tool struct {
		File    string `json:"file_path"` //nolint:tagliatelle // Harness protocol.
		Command string `json:"command"`
	} `json:"tool_input"` //nolint:tagliatelle // Harness protocol.
}

func files(input io.Reader) ([]string, error) {
	var evt event
	if err := json.NewDecoder(input).Decode(&evt); err != nil {
		return nil, fmt.Errorf("edit event: %w", err)
	}
	if evt.Tool.File != "" {
		return []string{evt.Tool.File}, nil
	}
	var paths []string
	for line := range strings.SplitSeq(evt.Tool.Command, "\n") {
		for _, prefix := range []string{"*** Update File: ", "*** Add File: ", "*** Move to: "} {
			if path, ok := strings.CutPrefix(line, prefix); ok {
				paths = append(paths, strings.TrimSpace(path))
			}
		}
	}
	return paths, nil
}

// Hook runs in a separate process. Missing feedback never certifies a successful check.
func Hook(ctx context.Context, root string, input io.Reader, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	paths, err := files(input)
	if err != nil {
		return err
	}
	var notes []string
	for _, path := range paths {
		msg, checkErr := check(ctx, root, path)
		if checkErr != nil {
			msg = "diagnostics unavailable: " + checkErr.Error()
		}
		if msg != "" {
			notes = append(notes, path+": "+msg)
		}
	}
	if len(notes) == 0 {
		return nil
	}
	result := map[string]any{
		"hookSpecificOutput": map[string]string{
			"hookEventName":     "PostToolUse",
			"additionalContext": strings.Join(notes, "\n"),
		},
	}
	if err = json.NewEncoder(out).Encode(result); err != nil {
		return fmt.Errorf("write feedback: %w", err)
	}
	return nil
}

func check(ctx context.Context, root, path string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("missing project directory")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve edit: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil || !within(root, path) {
		return "", fmt.Errorf("edit outside project")
	}
	spec, err := lookup(root, filepath.Ext(path))
	if err != nil || len(spec.Command) == 0 {
		return "", err
	}
	work, env, err := environment(ctx, root, filepath.Dir(path))
	if err != nil {
		return "", err
	}
	bin, err := resolve(work, env["PATH"], spec.Command[0])
	if err != nil {
		return "", err
	}
	return diagnose(ctx, work, env, bin, spec, path)
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func lookup(root, ext string) (server, error) {
	var config map[string]server
	file := filepath.Join(root, ".orrery", "languages.toml")
	if _, err := toml.DecodeFile(file, &config); err != nil && !os.IsNotExist(err) {
		return server{}, fmt.Errorf("language config: %w", err)
	}
	suffix := strings.TrimPrefix(strings.ToLower(ext), ".")
	if spec, ok := config[suffix]; ok {
		spec.Language = cmp.Or(spec.Language, suffix)
		return spec, nil
	}
	const rustStartup = 3000
	const stdio = "--stdio"
	const tsServer = "typescript-language-server"
	defaults := map[string]server{
		"go":  {Language: "go", Command: []string{"gopls"}},
		"rs":  {SettleMillis: rustStartup, Language: "rust", Command: []string{"rust-analyzer"}},
		"cs":  {Language: "csharp", Command: []string{"csharp-ls"}},
		"ts":  {Language: "typescript", Command: []string{tsServer, stdio}},
		"tsx": {Language: "typescriptreact", Command: []string{tsServer, stdio}},
		"js":  {Language: "javascript", Command: []string{tsServer, stdio}},
		"py":  {Language: "python", Command: []string{"pyright-langserver", stdio}},
		"nix": {Language: "nix", Command: []string{"nixd"}},
	}

	return defaults[suffix], nil
}
