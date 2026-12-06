package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// mirrorSeparator splits the one-command option read. tmux prints it raw, and it cannot appear in a
// single-line option value.
const mirrorSeparator = "\x1f"

// mirrorFieldCount is the number of fields mirrorFormat prints: @orrery_id and the twelve mirrored options.
const mirrorFieldCount = 13

// mirrorFormat is the display-message format that prints @orrery_id, then the twelve mirrored options in the
// order of store.Fields, separated by mirrorSeparator.
const mirrorFormat = "#{" + protocol.OptionID + "}" + mirrorSeparator +
	"#{" + protocol.OptionState + "}" + mirrorSeparator +
	"#{" + protocol.OptionChanged + "}" + mirrorSeparator +
	"#{" + protocol.OptionSeen + "}" + mirrorSeparator +
	"#{" + protocol.OptionQuestion + "}" + mirrorSeparator +
	"#{" + protocol.OptionSummary + "}" + mirrorSeparator +
	"#{" + protocol.OptionLabel + "}" + mirrorSeparator +
	"#{" + protocol.OptionContext + "}" + mirrorSeparator +
	"#{" + protocol.OptionTool + "}" + mirrorSeparator +
	"#{" + protocol.OptionClaudeSession + "}" + mirrorSeparator +
	"#{" + protocol.OptionTranscript + "}" + mirrorSeparator +
	"#{" + protocol.OptionConversationSummary + "}" + mirrorSeparator +
	"#{" + protocol.OptionCwd + "}"

// tidyFieldCount is the number of fields tidyFormat prints: the pane id, its session and window, then mirrorFormat's
// fields.
const tidyFieldCount = mirrorFieldCount + 3

// tidyFormat is the list-panes format that ListPanes reads. It prints each pane's id, its session name and window
// index, then mirrorFormat's fields, separated by mirrorSeparator.
const tidyFormat = "#{pane_id}" + mirrorSeparator +
	"#{session_name}" + mirrorSeparator +
	"#{window_index}" + mirrorSeparator + mirrorFormat

// mirrorReadCommand returns the display-message command that reads pane's @orrery_id and mirrored options.
func mirrorReadCommand(pane string) []string {
	return []string{"display-message", "-p", "-t", pane, mirrorFormat}
}

// parsePaneRead decodes the output of mirrorReadCommand: the pane's @orrery_id, which is "" when it has none, and its
// mirrored options.
func parsePaneRead(out string) (string, store.Fields, error) {
	values := strings.Split(strings.TrimSuffix(out, "\n"), mirrorSeparator)
	if len(values) != mirrorFieldCount {
		return "", store.Fields{}, fmt.Errorf("got %d fields, want %d", len(values), mirrorFieldCount)
	}
	return values[0], fieldsOf(values[1:]), nil
}

// SetPaneID sets the @orrery_id of pane on server to id, which a host mints for a pane that has none.
func SetPaneID(ctx context.Context, server tmuxctl.Server, pane, id string) error {
	client, err := tmuxctl.New(server)
	if err != nil {
		return fmt.Errorf("resolve tmux server: %w", err)
	}
	if err = client.SetPaneOption(ctx, pane, protocol.OptionID, id); err != nil {
		return fmt.Errorf("set pane %s id: %w", pane, err)
	}
	return nil
}

// ListPanes returns every pane of server, read with tidyFormat: each pane's tmux id, its @orrery_id, which is "" when
// it has none, and its mirrored fields. It mints nothing.
func ListPanes(ctx context.Context, server tmuxctl.Server) ([]store.Pane, error) {
	client, err := tmuxctl.New(server)
	if err != nil {
		return nil, fmt.Errorf("resolve tmux server: %w", err)
	}
	out, err := client.Run(ctx, listPanesArgs()...)
	if err != nil {
		return nil, fmt.Errorf("list panes: %w", err)
	}
	return parseTidyPanes(out)
}

// listPanesArgs returns the list-panes command that reads every pane of a server with tidyFormat.
func listPanesArgs() []string {
	return []string{"list-panes", "-a", "-F", tidyFormat}
}

// MintID returns 128 random bits from crypto/rand in lowercase hex.
func MintID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("mint pane id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// fieldsOf maps the twelve mirrored option values, in mirrorFormat order after @orrery_id, to store.Fields.
func fieldsOf(values []string) store.Fields {
	return store.Fields{
		State:               values[0],
		Changed:             values[1],
		Seen:                values[2],
		Question:            values[3],
		Summary:             values[4],
		Label:               values[5],
		Context:             values[6],
		Tool:                values[7],
		ClaudeSession:       values[8],
		Transcript:          values[9],
		ConversationSummary: values[10],
		Dir:                 values[11],
	}
}

// parseTidyPanes decodes list-panes -a output printed with tidyFormat, one pane per line. The pane's @orrery_id
// is empty when the pane has none.
func parseTidyPanes(out string) ([]store.Pane, error) {
	var panes []store.Pane
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		values := strings.Split(line, mirrorSeparator)
		if len(values) != tidyFieldCount {
			return nil, fmt.Errorf("read panes: got %d fields, want %d", len(values), tidyFieldCount)
		}
		window, err := strconv.Atoi(values[2])
		if err != nil {
			return nil, fmt.Errorf("read panes: window index %q: %w", values[2], err)
		}
		panes = append(panes, store.Pane{
			Pane:    values[0],
			Session: values[1],
			Window:  window,
			ID:      values[3],
			Fields:  fieldsOf(values[4:]),
		})
	}
	return panes, nil
}
