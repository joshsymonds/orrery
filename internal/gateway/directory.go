package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/joshsymonds/orrery/internal/store"
)

// sessionHeader is the header Claude Code names a request's Claude session with.
const sessionHeader = "X-Claude-Code-Session-Id"

// workingDirectoryLabel starts the line of a request's system prompt that names its working directory.
const workingDirectoryLabel = "Primary working directory:"

// sessionDirectories caches the directories read from the store for one snapshot, by Claude session. A session the
// snapshot maps is never cached here, since the snapshot already holds it.
type sessionDirectories struct {
	mu   sync.Mutex
	snap *store.RoutesSnapshot
	dirs map[string]string
}

// requestDirectory returns the directory a request comes from, or the empty string when it has none. The request's
// Claude session is named by X-Claude-Code-Session-Id, or else by metadata.user_id. A session that carries a directory
// gives that directory. Otherwise the directory is the working directory the request's system prompt names, with a
// step's worktree resolved to the step's workspace. A failed store read is returned as an error, so that the caller
// decides what a request whose directory is unknown does.
func (g *Gateway) requestDirectory(r *http.Request, snap *store.RoutesSnapshot, body []byte) (string, error) {
	if session := requestSession(r, body); session != "" {
		dir, found, err := g.sessionDirectory(r.Context(), snap, session)
		if err != nil {
			return "", err
		}
		if found {
			return cleanDirectory(dir), nil
		}
	}

	return systemDirectory(body, snap.StepWorkspaces), nil
}

// requestSession returns the Claude session the request names: X-Claude-Code-Session-Id when it is an observable
// identifier, or else the session in the body's metadata.user_id. It returns the empty string when neither names one.
func requestSession(r *http.Request, body []byte) string {
	if session := observedID(r.Header.Get(sessionHeader)); session != "" {
		return session
	}
	_, session := Caller(body)

	return session
}

// sessionDirectory returns the directory of the stored orrery session that carries claude, and whether one does. The
// snapshot's map answers first. A session it does not map is read from the store once, through the snapshot's
// SessionDirectory, and the answer is served from the cache until a newer snapshot replaces it. A session the store does
// not carry is not cached, so a session stored after one request resolves by its row on the next. A snapshot with no
// SessionDirectory reader maps only the sessions it holds.
func (g *Gateway) sessionDirectory(
	ctx context.Context,
	snap *store.RoutesSnapshot,
	claude string,
) (string, bool, error) {
	if dir, ok := snap.Directories[claude]; ok {
		return dir, true, nil
	}
	if snap.SessionDirectory == nil {
		return "", false, nil
	}

	g.directories.mu.Lock()
	defer g.directories.mu.Unlock()
	if g.directories.snap != snap {
		g.directories.snap = snap
		g.directories.dirs = make(map[string]string)
	}
	if dir, ok := g.directories.dirs[claude]; ok {
		return dir, true, nil
	}

	dir, found, err := snap.SessionDirectory(ctx, claude)
	if err != nil {
		return "", false, fmt.Errorf("gateway: read the directory of session: %w", err)
	}
	if !found {
		return "", false, nil
	}
	g.directories.dirs[claude] = dir

	return dir, true, nil
}

// systemDirectory returns the working directory the request's system prompt names. When that directory is a step's
// worktree, it returns the step's workspace, which may be empty. It returns the empty string when the prompt names none.
func systemDirectory(body []byte, stepWorkspaces map[string]string) string {
	cwd := systemWorkingDirectory(body)
	if cwd == "" {
		return ""
	}
	if workspace, ok := stepWorkspaces[cwd]; ok {
		return cleanDirectory(workspace)
	}

	return cwd
}

// systemWorkingDirectory returns the absolute, cleaned directory the first "Primary working directory:" line of the
// body's system prompt names. The system prompt is a string or a list of text blocks, and any other shape names no
// directory, as does a body that does not parse. It returns the empty string when no absolute directory is named.
func systemWorkingDirectory(body []byte) string {
	fields, ok := decodeObject(body)
	if !ok {
		return ""
	}
	for line := range strings.SplitSeq(systemText(fields["system"]), "\n") {
		value, found := strings.CutPrefix(strings.TrimSpace(line), workingDirectoryLabel)
		if !found {
			continue
		}
		dir := strings.TrimSpace(value)
		if !path.IsAbs(dir) {
			return ""
		}

		return path.Clean(dir)
	}

	return ""
}

// systemText returns the text of a system prompt, which is a string or a list of content blocks, joined by newlines.
// Any other shape holds no text.
func systemText(raw json.RawMessage) string {
	if text, ok := decodeString(raw); ok {
		return text
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return ""
	}
	texts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		texts = append(texts, block.Text)
	}

	return strings.Join(texts, "\n")
}

// cleanDirectory returns dir cleaned, and the empty string for the empty string.
func cleanDirectory(dir string) string {
	if dir == "" {
		return ""
	}

	return path.Clean(dir)
}
