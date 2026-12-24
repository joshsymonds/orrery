package holderhost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/roles"
)

func TestCodexLocalLaunch(t *testing.T) {
	dir := t.TempDir()
	script, err := filepath.Abs("testdata/codex.py")
	if err != nil {
		t.Fatal(err)
	}
	exectest.WriteFile(
		t,
		filepath.Join(dir, "codex"),
		[]byte("#!/bin/sh\nexec python3 -I \""+script+"\" \"$@\"\n"),
		0o700,
	)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	local := testLocal(t, fakeClaude(t), false)
	personal := t.TempDir()
	exectest.WriteFile(t, filepath.Join(personal, "auth.json"), []byte(`{"OPENAI_API_KEY":"example-secret"}`), 0o600)
	exectest.WriteFile(
		t,
		filepath.Join(personal, "config.toml"),
		[]byte("[mcp_servers.unwanted]\ncommand='unwanted'\n"),
		0o600,
	)
	const socket = `/run/example/sock"et`
	local.cfg.Environ = append(
		local.cfg.Environ,
		"CODEX_HOME="+personal,
		"ORRERY_SOCKET="+socket,
		"TMUX=stale",
		"ORRERY_SUMMARIZER=yes",
		"ORRERY_SESSION=stale",
		"ANTHROPIC_API_KEY=example-secret",
		"OPENAI_API_KEY=example-secret",
	)
	var trust string
	for _, name := range []string{"step", "conversation", "writer", "resume"} {
		t.Run(name, func(t *testing.T) {
			spec := Spec{
				Session:            name,
				Dir:                t.TempDir(),
				Harness:            roles.HarnessCodex,
				Step:               name == "step" || name == "writer",
				ReadOnly:           name == "step",
				Model:              "example-model",
				Effort:             "high",
				AppendSystemPrompt: "review",
			}
			if name == "resume" {
				spec.Resume = "example-thread"
				spec.ReconcileHistory = true
			}
			t.Cleanup(func() {
				if err := local.Clear(context.Background(), spec.Session); err != nil {
					t.Error(err)
				}
			})
			sess, err := local.Launch(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Detach()
			if name == "resume" && (!sess.Applied("carried") || sess.Applied("new")) {
				t.Fatal("missing or spurious native write receipt")
			}
			if sess.Harness != roles.HarnessCodex {
				t.Fatalf("started %q instead of Codex", sess.Harness)
			}
			data, err := os.ReadFile(filepath.Join(spec.Dir, "launches"))
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Argv    []string `json:"argv"`
				Home    string   `json:"home"`
				Session string   `json:"session"`
				Leaked  []string `json:"leaked"`
			}
			if err = json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if got.Home == personal || got.Session != spec.Session || len(got.Leaked) != 0 ||
				strings.Contains(string(data), "example-secret") {
				t.Fatal("session environment or credentials leaked")
			}
			if file, err := os.Readlink(
				filepath.Join(got.Home, "auth.json"),
			); err != nil ||
				file != filepath.Join(personal, "auth.json") {
				t.Fatalf("native sign-in reference: %q, %v", file, err)
			}
			if info, err := os.Stat(got.Home); err != nil || info.Mode().Perm() != 0o700 {
				t.Fatalf("Codex home mode: %v, %v", info, err)
			}
			// Codex 0.177.4 persists project trust on thread/start, before the next launch.
			settings := filepath.Join(got.Home, "config.toml")
			if trust != "" {
				if saved, readErr := os.ReadFile(settings); readErr != nil || string(saved) != trust {
					t.Fatalf("lost existing project trust: %q, %v", saved, readErr)
				}
			}
			trust += `[projects."` + spec.Dir + "\"]\ntrust_level = \"trusted\"\n"
			exectest.WriteFile(t, settings, []byte(trust), 0o600)
			if len(got.Argv) < 2 || got.Argv[0] != "app-server" || got.Argv[1] != "--stdio" {
				t.Fatalf("not a native app-server: %q", got.Argv)
			}
			orrery, err := holder.Binary("")
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"--socket", socket, "mcp"}
			if spec.Step {
				args = append(args, "--step")
			}
			mcp, _ := json.Marshal(args)
			sandbox := `sandbox_mode="read-only"`
			hooks := "features.hooks=false"
			if name != "step" {
				sandbox = `sandbox_mode="danger-full-access"`
				hooks = "features.hooks=true"
				if !strings.Contains(strings.Join(got.Argv, " "), "language-hook") {
					t.Error("missing language hook")
				}
			}
			for _, want := range []string{
				`model_reasoning_effort="high"`,
				`agents.enabled=false`, `features.multi_agent_v2=false`, `features.apps=false`, `features.goals=false`,
				`features.plugins=false`, hooks, `approval_policy="never"`, sandbox,
				`project_doc_fallback_filenames=["CLAUDE.md"]`, `mcp_servers.orrery.command="` + orrery + `"`,
				`mcp_servers.orrery.env_vars=["ORRERY_SESSION"]`, `mcp_servers.orrery.required=true`,
				`mcp_servers.orrery.default_tools_approval_mode="approve"`,
				`mcp_servers.orrery.args=` + string(mcp),
			} {
				if !slices.Contains(got.Argv, want) {
					t.Errorf("missing %q in %q", want, got.Argv)
				}
			}
		})
	}
}

func TestCodexEffortBaseline(t *testing.T) {
	t.Parallel()
	local := testLocal(t, "", false)
	local.cfg.Socket = "/run/example/daemon.sock"
	for _, effort := range []string{"", "high", "quoted\"\nvalue"} {
		args, err := local.codexArgs(Spec{Effort: effort, Resume: "native-thread"})
		if err != nil {
			t.Fatal(err)
		}
		var settings []string
		for index, arg := range args {
			if value, ok := strings.CutPrefix(
				arg,
				"model_reasoning_effort=",
			); ok && index > 0 &&
				args[index-1] == "-c" {
				settings = append(settings, value)
			}
		}
		if effort == "" && len(settings) != 0 {
			t.Errorf("overrode default effort with %q", settings)
		}
		encoded, _ := json.Marshal(effort)
		if effort != "" && !slices.Equal(settings, []string{string(encoded)}) {
			t.Errorf("launch effort = %q, want one %s", settings, encoded)
		}
	}
}

func TestCodexNoShellPolicy(t *testing.T) {
	t.Parallel()
	local := testLocal(t, "", false)
	local.cfg.Socket = "/run/example/daemon.sock"
	for _, readOnly := range []bool{true, false} {
		spec := Spec{
			Harness:         roles.HarnessCodex,
			Dir:             t.TempDir(),
			ReadOnly:        readOnly,
			DisallowedTools: []string{"Bash", "Agent"},
		}
		if err := checkCodex(spec); err != nil {
			t.Errorf("no-shell policy rejected: %v", err)
		}
		args, err := local.codexArgs(spec)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(args, "features.shell_tool=false") {
			t.Errorf("no-shell role still exposes exec_command: %q", args)
		}
	}
}

func TestCodexSigningEnvironment(t *testing.T) {
	t.Parallel()
	local := testLocal(t, "", false)
	signing := []string{"SSH_AUTH_SOCK=/run/agent", "GNUPGHOME=/private/gnupg"}
	local.cfg.Environ = append(local.cfg.Environ, signing...)
	for _, spec := range []Spec{{}, {Step: true}, {Step: true, ReadOnly: true}} {
		env := local.codexEnv(t.TempDir(), spec)
		for _, value := range signing {
			if slices.Contains(env, value) == spec.ReadOnly {
				t.Errorf("wrong signing environment for step=%t read-only=%t: %s", spec.Step, spec.ReadOnly, value)
			}
		}
	}
}

func TestCodexWriterPolicy(t *testing.T) {
	t.Parallel()
	local := testLocal(t, "", false)
	local.cfg.Socket = "/run/example/daemon.sock"
	local.cfg.Environ = append(local.cfg.Environ, "ORRERY_SOCKET=/run/stale.sock")
	spec := Spec{
		Harness:         roles.HarnessCodex,
		Dir:             t.TempDir(),
		Step:            true,
		DisallowedTools: []string{"Agent", "Task"},
		Schema:          `{"type":"object"}`,
		Effort:          "high",
	}
	if err := checkCodex(spec); err != nil {
		t.Fatal(err)
	}
	args, err := local.codexArgs(spec)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(args, `sandbox_mode="danger-full-access"`) ||
		!slices.Contains(args, `mcp_servers.orrery.args=["--socket","/run/example/daemon.sock","mcp","--step"]`) {
		t.Fatalf("writer policy or explicit socket missing: %q", args)
	}
	cfg := CodexConfig(spec)
	if cfg.ReadOnly || !cfg.Step || cfg.Schema != spec.Schema || cfg.Effort != spec.Effort ||
		!slices.Equal(cfg.DisallowedTools, spec.DisallowedTools) {
		t.Fatalf("thread lost role policy: %+v", cfg)
	}
}

// The Codex file backend resolves auth.json before atomically replacing its target.
// Both existing and newly launched sessions must see the new credentials through the original link.
func TestCodexNativeSignInRotation(t *testing.T) {
	t.Parallel()
	local := testLocal(t, "", false)
	personal := t.TempDir()
	local.cfg.Environ = append(local.cfg.Environ, "CODEX_HOME="+personal)
	source := filepath.Join(personal, "auth.json")
	exectest.WriteFile(t, source, []byte("initial"), 0o600)
	home, err := local.codexHome()
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "auth.json")
	resolved, err := filepath.EvalSymlinks(link)
	if err != nil || resolved != source {
		t.Fatalf("login reference = %q, %v; want %q", resolved, err, source)
	}
	next := filepath.Join(personal, "next")
	exectest.WriteFile(t, next, []byte("rotated"), 0o600)
	if err = os.Rename(next, resolved); err != nil {
		t.Fatal(err)
	}
	if got, readErr := os.ReadFile(link); readErr != nil || string(got) != "rotated" {
		t.Fatalf("rotation not visible through link: %v", readErr)
	}
	if again, openErr := local.codexHome(); openErr != nil || again != home {
		t.Fatalf("cannot reuse native home after rotation: %q, %v", again, openErr)
	}
}

func TestCodexHomeRefusesForeignSettingsAndSignIn(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"config.toml", "auth.json"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			local := testLocal(t, "", false)
			root := filepath.Join(local.cfg.StateDir, "codex-home")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			foreign := filepath.Join(root, name)
			const original = "unwanted"
			exectest.WriteFile(t, foreign, []byte(original), 0o600)
			if _, err := local.codexHome(); err == nil {
				t.Fatalf("accepted foreign %s in the managed home", name)
			}
			if data, err := os.ReadFile(foreign); err != nil || string(data) != original {
				t.Fatalf("changed foreign %s: %q, %v", name, data, err)
			}
		})
	}
}

func TestCodexHomeRequiresOnlyProjectTrust(t *testing.T) {
	t.Parallel()
	const trust = "[projects.\"/work/a.b\"]\ntrust_level = \"trusted\"\n"
	for name, settings := range map[string]string{
		"empty":       "",
		"malformed":   trust + "[invalid",
		"extra table": trust + "[hooks]\n",
		"extra key":   trust + "model = 'other'\n",
		"nested":      trust + "[projects.\"/work/a.b\".hooks]\n",
		"server":      trust + "[mcp_servers.other]\ncommand = 'private-command'\n",
		"endpoint":    "openai_base_url = 'private-endpoint'\n" + trust,
		"relative":    "[projects.relative]\ntrust_level = 'trusted'\n",
		"wrong value": trust + "[projects.'/work/b']\ntrust_level = 'other'\n",
		"missing":     trust + "[projects.'/work/b']\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			local := testLocal(t, "", false)
			home, err := local.codexHome()
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(home, "config.toml")
			exectest.WriteFile(t, file, []byte(settings), 0o600)
			if _, err = local.codexHome(); err == nil || strings.Contains(err.Error(), "private-") {
				t.Fatalf("wanted refusal without settings contents, got %v", err)
			}
			if data, readErr := os.ReadFile(file); readErr != nil || string(data) != settings {
				t.Fatalf("changed settings: %q, %v", data, readErr)
			}
		})
	}
}

func TestCodexHomeRefusesUnsafeTrustFile(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"directory", "symlink", "hardlink", "public"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			local := testLocal(t, "", false)
			home, err := local.codexHome()
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(home, "config.toml")
			target := filepath.Join(home, "other")
			exectest.WriteFile(t, target, []byte("[projects.'/work']\ntrust_level = 'trusted'\n"), 0o600)
			switch kind {
			case "directory":
				err = os.Mkdir(file, 0o700)
			case "symlink":
				err = os.Symlink(target, file)
			case "hardlink":
				err = os.Link(target, file)
			case "public":
				if err = os.Rename(target, file); err == nil {
					err = os.Chmod(file, 0o644)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = local.codexHome(); err == nil {
				t.Fatal("accepted unsafe settings")
			}
		})
	}
}

func TestCodexProjectSettings(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, ".codex", "config.toml")
	exectest.WriteFile(t, file, []byte("[mcp_servers.other]\ncommand = 'other'\n"), 0o600)
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(sub, alias); err != nil {
		t.Fatal(err)
	}
	local := testLocal(t, "", false)
	local.cfg.Codex = fakeClaude(t)
	for _, dir := range []string{root, sub, alias} {
		spec := Spec{Dir: dir, Session: "project", Harness: roles.HarnessCodex}
		if _, err := local.LaunchCodex(t.Context(), spec); err == nil || !strings.Contains(err.Error(), file) {
			t.Fatalf("launch from %s: want refusal naming project settings, got %v", dir, err)
		}
	}
}

func TestCodexRefusesUnsupportedLaunchBeforeRunning(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec Spec
		want string
	}{
		{"unknown", Spec{Harness: "other"}, "harness"},
		{"empty allow", Spec{Harness: roles.HarnessCodex, Tools: []string{}}, "tools"},
		{"explicit Claude tools", Spec{Harness: roles.HarnessCodex, ReadOnly: true, Tools: []string{"Read", "Bash"}}, "tools"},
		{"deny specific shell commands", Spec{Harness: roles.HarnessCodex, DisallowedTools: []string{"Bash(git *)"}}, "tools"},
		{"inline agents", Spec{Harness: roles.HarnessCodex, Agents: `{"helper":{}}`}, "agents"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := testLocal(t, fakeClaude(t), false)
			spec := tc.spec
			spec.Session, spec.Dir = "refused", t.TempDir()
			t.Cleanup(func() {
				if err := local.Clear(context.Background(), spec.Session); err != nil {
					t.Error(err)
				}
			})
			if sess, err := local.Launch(t.Context(), spec); err == nil {
				t.Fatalf("unsupported spec started %s", sess.Harness)
			} else if !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Fatalf("launch error = %v, want %q", err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(spec.Dir, "args")); !os.IsNotExist(err) {
				t.Fatalf("unexpected Claude launch: %v", err)
			}
		})
	}
}
