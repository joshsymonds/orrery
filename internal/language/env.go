package language

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const direnvFile = ".envrc"

func environment(ctx context.Context, root, dir string) (string, map[string]string, error) {
	for {
		for _, file := range []string{direnvFile, "devenv.nix"} {
			if _, err := os.Stat(filepath.Join(dir, file)); err == nil {
				env, loadErr := load(ctx, dir, file)
				return dir, env, loadErr
			}
		}
		if dir == root {
			return "", nil, fmt.Errorf("no project direnv or devenv closure")
		}
		dir = filepath.Dir(dir)
	}
}

func entries(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for key, val := range env {
		out = append(out, key+"="+val)
	}
	return out
}

func load(ctx context.Context, dir, file string) (map[string]string, error) {
	env := map[string]string{}
	for _, key := range []string{"HOME", "USER", "LOGNAME", "TMPDIR", "LANG", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "SSL_CERT_FILE", "NIX_SSL_CERT_FILE", "NIX_PATH", "NIX_CONFIG"} {
		if v, ok := os.LookupEnv(key); ok {
			env[key] = v
		}
	}
	cmd := exec.CommandContext(ctx, "direnv", "export", "json")
	if file == "devenv.nix" {
		cmd = exec.CommandContext(ctx, "devenv", "print-dev-env", "--json")
	}
	cmd.Dir = dir
	cmd.Env = append(entries(env), "PATH="+os.Getenv("PATH"), "SHELL="+os.Getenv("SHELL"))
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", file, err)
	}
	vars, err := decodeEnv(file, data)
	if err != nil {
		return nil, err
	}
	for key, val := range vars {
		switch key {
		case "HOME", "USER", "LOGNAME", "TMPDIR", "TMP", "TEMP", "PWD", "OLDPWD", "PATH", "SHELL":
			continue
		}
		env[key] = val
	}
	var paths []string
	for _, entry := range filepath.SplitList(vars["PATH"]) {
		if file == direnvFile && slices.Contains(filepath.SplitList(os.Getenv("PATH")), entry) {
			continue
		}
		abs, resolveErr := filepath.EvalSymlinks(entry)
		if resolveErr == nil && filepath.IsAbs(abs) && (strings.HasPrefix(abs, "/nix/store/") || within(dir, abs)) {
			paths = append(paths, entry)
		}
	}
	env["PATH"] = strings.Join(paths, string(os.PathListSeparator))
	return env, nil
}

func decodeEnv(file string, data []byte) (map[string]string, error) {
	values := map[string]string{}
	if file == direnvFile {
		if len(data) > 0 {
			if err := json.Unmarshal(data, &values); err != nil {
				return nil, fmt.Errorf("direnv exports: %w", err)
			}
		}
		return values, nil
	}
	var shell struct {
		Variables map[string]struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
		} `json:"variables"`
	}
	if err := json.Unmarshal(data, &shell); err != nil {
		return nil, fmt.Errorf("devenv exports: %w", err)
	}
	for key, v := range shell.Variables {
		if s, ok := v.Value.(string); ok && v.Type == "exported" {
			values[key] = s
		}
	}
	return values, nil
}

func resolve(dir, path, name string) (string, error) {
	candidates := filepath.SplitList(path)
	if strings.ContainsRune(name, filepath.Separator) {
		candidates = []string{dir}
	}
	for _, base := range candidates {
		file := filepath.Join(base, name)
		if filepath.IsAbs(name) {
			file = name
		}
		bin, err := filepath.EvalSymlinks(file)
		if err != nil || !within(dir, bin) && !strings.HasPrefix(bin, "/nix/store/") {
			continue
		}
		if info, statErr := os.Stat(bin); statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return file, nil
		}
	}
	return "", fmt.Errorf("%s missing from project closure", name)
}
