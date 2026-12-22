package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/roles"
)

// rolesCommand runs `orrery roles [--file PATH]`. It reads the role file at PATH, or else the role file of the
// environment, and prints each role sorted by name: its harness, model, effort, prompt, writer guide, tools, and the
// arguments a step and a Director of the role run with. A file error is returned, and it names the file.
func rolesCommand(args []string, stdout io.Writer, getenv func(string) string) error {
	flags := flag.NewFlagSet("orrery roles", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("file", "", "role file to print, else the role file of the environment")
	if err := flags.Parse(args); err != nil {
		return usagef("roles: %w", err)
	}
	if flags.NArg() > 0 {
		return usagef("roles: unexpected argument %q", flags.Arg(0))
	}
	given := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "file" {
			given = true
		}
	})
	var file roles.File
	var err error
	if given {
		file, err = roles.ReadFile(*path)
	} else {
		file, err = roles.Read(getenv)
	}
	if err != nil {
		return fmt.Errorf("roles: %w", err)
	}
	var out strings.Builder
	for _, name := range file.Names() {
		if err := writeRole(&out, file.Roles[name]); err != nil {
			return fmt.Errorf("roles: %w", err)
		}
	}
	if _, err := io.WriteString(stdout, out.String()); err != nil {
		return fmt.Errorf("roles: write: %w", err)
	}
	return nil
}

// writeRole writes role as `orrery roles` prints it: its name, then its fields indented under it.
func writeRole(out *strings.Builder, role roles.Role) error {
	fmt.Fprintf(out, "role %s\n", role.Name)
	fmt.Fprintf(out, "  harness: %s\n", role.Harness)
	fmt.Fprintf(out, "  model: %s\n", valueOrDefault(role.Model))
	fmt.Fprintf(out, "  effort: %s\n", valueOrDefault(role.Effort))
	if role.Prompt == "" {
		fmt.Fprintf(out, "  prompt: (default)\n")
	} else {
		writeRoleText(out, "prompt", role.Prompt)
	}
	if role.WriterGuide != "" {
		writeRoleText(out, "writer_guide", role.WriterGuide)
	}
	fmt.Fprintf(out, "  tools.allow: %s\n", allowText(role.Allow))
	fmt.Fprintf(out, "  tools.deny: %s\n", listText(role.Deny))
	// Codex receives the same native role for a step and a Director over the app-server protocol, not argv.
	if roles.Native(role.Harness) {
		definition, err := json.Marshal(role.Inline())
		if err != nil {
			return fmt.Errorf("encode role %s: %w", role.Name, err)
		}
		driver := map[string]string{roles.HarnessCodex: "codex app-server", roles.HarnessAntigravity: "agy acp", roles.HarnessMuse: "muse serve"}[role.Harness]
		fmt.Fprintf(out, "  step: %s config: %s\n", driver, definition)
		fmt.Fprintf(out, "  director: %s config: %s\n", driver, definition)
		return nil
	}
	base := roleBaseConfig()
	step, err := roleStepArgs(base, role)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "  step: %s\n", step)
	director, err := roleDirectorArgs(base, role)
	if err != nil {
		return err
	}
	if director == "" {
		director = "(none)"
	}
	fmt.Fprintf(out, "  director: %s\n", director)
	return nil
}

// writeRoleText indents every line of a role's prompt or writer guide under its field name.
func writeRoleText(out *strings.Builder, field, text string) {
	fmt.Fprintf(out, "  %s:\n", field)
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		fmt.Fprintf(out, "    %s\n", line)
	}
}

// roleBaseConfig returns the session that role arguments are read against. Command gives every session the same
// arguments before the ones a role adds, so only the role's own arguments are shown.
func roleBaseConfig() session.Config {
	return session.Config{
		Shell:          "/bin/sh",
		Claude:         "/usr/bin/claude",
		Dir:            "/",
		PermissionMode: "default",
		Name:           "orrery-roles",
	}
}

// roleStepArgs shows a schema step's session effort and inline agent. The model stays in the agent definition.
func roleStepArgs(base session.Config, role roles.Role) (string, error) {
	agent, agents, err := session.StepAgents(role, true)
	if err != nil {
		return "", fmt.Errorf("role %s: %w", role.Name, err)
	}
	cfg := base
	cfg.Effort = role.Effort
	cfg.Agent = agent
	cfg.Agents = agents
	return roleArgs(base, cfg)
}

// roleDirectorArgs returns the flags a Director of role runs with when it starts with no model of its own. It is the
// empty string when there are none.
func roleDirectorArgs(base session.Config, role roles.Role) (string, error) {
	return roleArgs(base, session.DirectorConfig(base, role, ""))
}

// roleArgs returns the arguments Command gives cfg beyond the ones it gives base, joined by spaces with each empty
// argument shown as "". Command puts the arguments of base first, so a cfg that only adds to base extends them.
func roleArgs(base, cfg session.Config) (string, error) {
	plain, err := session.Command(base)
	if err != nil {
		return "", fmt.Errorf("session command: %w", err)
	}
	full, err := session.Command(cfg)
	if err != nil {
		return "", fmt.Errorf("session command: %w", err)
	}
	n := len(plain.Args)
	if len(full.Args) < n || !slices.Equal(full.Args[:n], plain.Args) {
		return "", errors.New("session command does not extend the base command")
	}
	shown := make([]string, 0, len(full.Args)-n)
	for _, arg := range full.Args[n:] {
		if arg == "" {
			arg = `""`
		}
		shown = append(shown, arg)
	}
	return strings.Join(shown, " "), nil
}

// allowText returns a role's tools.allow: every tool when the list is unset, none when it is empty, else the list
// comma-joined.
func allowText(allow []string) string {
	if allow == nil {
		return "every tool"
	}
	return listText(allow)
}

// listText returns a tools list comma-joined, or none when it is empty.
func listText(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ",")
}

// valueOrDefault returns value, or (default) when it is unset.
func valueOrDefault(value string) string {
	if value == "" {
		return "(default)"
	}
	return value
}
