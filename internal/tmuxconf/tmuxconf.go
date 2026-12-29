// Package tmuxconf prints the Vada tmux plugin: the bindings that open the tree and a per-project shell, the
// status-line counts, the top pane border, and the hooks that mark panes seen while a client is attached. The plugin
// can be sourced again into a running server and leaves it as one source does: its hooks sit at a fixed index of each
// hook array, so a second source replaces them, and its status-line counts are appended only while status-right does
// not already hold them.
package tmuxconf

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/keymap"
	"github.com/joshsymonds/vada/internal/palette"
	"github.com/joshsymonds/vada/internal/protocol"
)

// shellGlob matches the names of shell sessions in a #{m:...} format.
const shellGlob = protocol.ShellSessionPrefix + "*"

// hookIndex is the index of each hook array the plugin sets. A fixed index makes a second source replace the hook
// rather than append another, so a server that sources the plugin again after an upgrade runs the new binary only.
const hookIndex = "[47]"

// Match the label only beside the plugin's styled counts. Other status text may mention Vada too.
const (
	statusMark    = " Vada "
	countsPattern = `(#[[]fg=.*` + protocol.OptionState + `.* waiting )`
	legacyCounts  = " orrery " + countsPattern
)

// Print writes the Vada tmux plugin for the Vada binary at executable to out. It writes nothing and returns an
// error when executable is empty or holds a byte outside [A-Za-z0-9/._+-], because the plugin embeds the path unquoted.
func Print(out io.Writer, executable string) error {
	if err := checkPath(executable); err != nil {
		return err
	}
	text, err := plugin(executable)
	if err != nil {
		return err
	}
	if _, err = io.WriteString(out, text); err != nil {
		return fmt.Errorf("write tmux plugin: %w", err)
	}
	return nil
}

// checkPath returns an error when executable is empty or holds a byte outside [A-Za-z0-9/._+-].
func checkPath(executable string) error {
	if executable == "" {
		return errors.New("Vada executable path is empty")
	}
	for i := range len(executable) {
		if !isPathByte(executable[i]) {
			return fmt.Errorf("Vada executable path %q holds byte %q outside [A-Za-z0-9/._+-]", executable, executable[i])
		}
	}
	return nil
}

// isPathByte reports whether char may appear unquoted in the plugin.
func isPathByte(char byte) bool {
	return ('A' <= char && char <= 'Z') || ('a' <= char && char <= 'z') || ('0' <= char && char <= '9') ||
		strings.ContainsRune("/._+-", rune(char))
}

// plugin returns the plugin text for the Vada binary at executable. It returns an error when a tmux binding names an
// action with no command.
func plugin(executable string) (string, error) {
	binds, err := prefixBindings(executable)
	if err != nil {
		return "", err
	}
	seen := seenHook(executable)
	// Upgrade the old counts in place, preserving any surrounding status formats. Keep the old marker in
	// an unrendered branch so a previous plugin sourced later still recognizes the counts.
	lines := slices.Concat(binds, []string{
		`%if "#{?#{m/r:` + statusMark + countsPattern + `,#{status-right}},0,1}"`,
		`%if "#{m/r:` + legacyCounts + `,#{status-right}}"`,
		`set -gF status-right '#{s|` + legacyCounts + `|` + statusMark + `\1|:status-right}'`,
		`%else`,
		`set -ga status-right "` + statusMark + palette.Tmux(palette.Peach, paneCount(waitingPane())) + ` waiting ` +
			palette.Tmux(palette.Mauve, paneCount(newPane())) + ` new "`,
		`%endif`,
		`set -ga status-right "#{?0, orrery ,}"`,
		`%endif`,
		`set -g pane-border-status top`,
		`set -g pane-border-format "#{?` + option(protocol.OptionState) + `,` + stateStyles() +
			option(protocol.OptionState) + `#[default] ` + palette.Tmux(palette.Text, option(protocol.OptionLabel)) +
			` ` + palette.Tmux(palette.Overlay0, option(protocol.OptionSummary)) + `,}"`,
		`set -g popup-border-lines rounded`,
		`set -g popup-border-style "fg=` + string(palette.Lavender) + `"`,
		`set -g popup-style "bg=` + string(palette.Base) + `"`,
		`set-hook -g "window-pane-changed` + hookIndex + `" "` + seen + `"`,
		`set-hook -g "session-window-changed` + hookIndex + `" "` + seen + `"`,
		`set-hook -g "client-session-changed` + hookIndex + `" "` + seen + `"`,
	})
	return strings.Join(lines, "\n") + "\n", nil
}

// prefixBindings returns one bind-key line for each key of each tmux binding in keymap order. The line runs the
// command for the binding's action.
func prefixBindings(executable string) ([]string, error) {
	var lines []string
	for _, b := range keymap.For(keymap.Tmux) {
		command, err := prefixCommand(b.Action, executable)
		if err != nil {
			return nil, err
		}
		for _, key := range b.Keys {
			lines = append(lines, "bind-key "+key+" "+command)
		}
	}
	return lines, nil
}

// prefixCommand returns the command a prefix binding for action runs. It returns an error when action has no command.
func prefixCommand(action keymap.Action, executable string) (string, error) {
	switch action {
	case keymap.ActTree:
		return treeCommand(executable), nil
	case keymap.ActShell:
		return shellCommand(executable), nil
	default:
		return "", fmt.Errorf("tmux binding action %q has no command", action)
	}
}

// option returns the format that expands to the value of the option name.
func option(name string) string {
	return "#{" + name + "}"
}

// stateStyles returns the formats that style the state word of a pane border. Each format expands to the style of one
// state when the pane is in that state, and to nothing otherwise.
func stateStyles() string {
	var b strings.Builder
	for _, state := range []protocol.State{protocol.StateWorking, protocol.StateWaiting, protocol.StateDone} {
		b.WriteString("#{?#{==:" + option(protocol.OptionState) + "," + string(state) + "},#[fg=" +
			string(palette.State(state)) + "],}")
	}
	return b.String()
}

// treeCommand returns the command the tree binding runs. It opens `vada tree` in a popup on the invoking client.
func treeCommand(executable string) string {
	return `run-shell -b "tmux display-popup -c #{q:client_tty} -E \"` + executable + ` tree --client #{q:client_tty}\""`
}

// shellCommand returns the command the shell binding runs. It runs `vada shell` in the background with the pane's
// directory and the invoking client's tty, and that command opens the popup shell for the directory.
func shellCommand(executable string) string {
	return `run-shell -b "` + executable + ` shell --dir #{q:pane_current_path} --client #{q:client_tty}"`
}

// seenHook returns the command a focus hook runs. It marks the hook's pane seen in the background, and only while a
// client is attached to the session and a recently active client shows the pane (seen --focus).
func seenHook(executable string) string {
	return `if-shell -F '#{session_attached}' 'run-shell -b \"` + executable + ` seen --pane #{pane_id} --focus\"'`
}

// waitingPane expands to "w" for a waiting pane and to nothing otherwise.
func waitingPane() string {
	return "#{?#{==:" + option(protocol.OptionState) + ",waiting},w,}"
}

// newPane expands to "n" for a pane that is unseen and not waiting, and to nothing otherwise. A pane is unseen
// when it has a state and @orrery_changed is greater than @orrery_seen.
func newPane() string {
	return "#{?#{==:" + option(protocol.OptionState) + ",waiting},,#{?" + option(protocol.OptionState) +
		",#{?#{e|>|:" + option(protocol.OptionChanged) + "," + option(protocol.OptionSeen) + "},n,},}}"
}

// paneCount returns a format whose length is the number of panes, outside shell sessions, for which body expands
// to one character.
func paneCount(body string) string {
	return "#{n:#{S:#{?#{m:" + shellGlob + ",#{session_name}},,#{W:#{P:" + body + "}}}}}"
}
