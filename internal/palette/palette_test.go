package palette_test

import (
	"testing"

	"github.com/joshsymonds/vada/internal/palette"
	"github.com/joshsymonds/vada/internal/protocol"
)

func TestColourValues(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		got  palette.Color
		want palette.Color
	}{
		{"Base", palette.Base, "#121419"},
		{"Surface0", palette.Surface0, "#242831"},
		{"Overlay0", palette.Overlay0, "#747c8c"},
		{"Text", palette.Text, "#faf8ef"},
		{"Lavender", palette.Lavender, "#c1b5ff"},
		{"Mauve", palette.Mauve, "#b59aff"},
		{"Peach", palette.Peach, "#ff925c"},
		{"Yellow", palette.Yellow, "#ffca52"},
		{"Green", palette.Green, "#63e6a6"},
	}
	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestState(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		state protocol.State
		want  palette.Color
	}{
		{"working", protocol.StateWorking, palette.Yellow},
		{"waiting", protocol.StateWaiting, palette.Peach},
		{"done", protocol.StateDone, palette.Green},
		{"unset", protocol.State(""), ""},
		{"unknown", protocol.State("bogus"), ""},
	}
	for _, tc := range tests {
		if got := palette.State(tc.state); got != tc.want {
			t.Errorf("State(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTmux(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		c    palette.Color
		text string
		want string
	}{
		{"color", palette.Peach, "w", "#[fg=#ff925c]w#[default]"},
		{"empty color", "", "w", "w"},
		{"empty text", palette.Peach, "", "#[fg=#ff925c]#[default]"},
	}
	for _, tc := range tests {
		if got := palette.Tmux(tc.c, tc.text); got != tc.want {
			t.Errorf("Tmux(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFg(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		c    palette.Color
		text string
		want string
	}{
		{"peach", palette.Peach, "w", "\x1b[38;2;255;146;92mw\x1b[39m"},
		{"base", palette.Base, "w", "\x1b[38;2;18;20;25mw\x1b[39m"},
		{"empty color", "", "w", "w"},
		{"missing hash", "fab387", "w", "w"},
		{"short hex", "#fab38", "w", "w"},
		{"non-hex digit", "#fab38z", "w", "w"},
	}
	for _, tc := range tests {
		if got := palette.Fg(tc.c, tc.text); got != tc.want {
			t.Errorf("Fg(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestBg(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		c    palette.Color
		text string
		want string
	}{
		{"surface0", palette.Surface0, "x", "\x1b[48;2;36;40;49mx\x1b[49m"},
		{"empty color", "", "x", "x"},
		{"non-hex digit", "#31324z", "x", "x"},
	}
	for _, tc := range tests {
		if got := palette.Bg(tc.c, tc.text); got != tc.want {
			t.Errorf("Bg(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}
