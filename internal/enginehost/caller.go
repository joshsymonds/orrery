package enginehost

import (
	"net/http"
	"strings"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// callerOf returns the session or pane that header names as the caller, and false when it names neither. An
// Orrery-Session header names a headless session, and otherwise the tmux socket and pane headers name a pane on the
// host the call arrived as.
func callerOf(header http.Header) (store.Caller, bool) {
	if session := header.Get(protocol.HeaderSession); session != "" {
		return store.Caller{Session: session}, true
	}
	tmux, pane := header.Get(protocol.HeaderTmux), header.Get(protocol.HeaderTmuxPane)
	if tmux == "" || pane == "" {
		return store.Caller{}, false
	}
	socket, _, _ := strings.Cut(tmux, ",")
	return store.Caller{Server: "-S " + socket, Pane: pane, Host: header.Get(protocol.HeaderHost)}, true
}
