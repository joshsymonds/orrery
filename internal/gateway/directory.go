package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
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

// pathDirectoryKey is the context key a request's path directory is kept under.
type pathDirectoryKey struct{}

// withPathDirectory returns ctx with dir, the directory a request's path names, kept on it.
func withPathDirectory(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, pathDirectoryKey{}, dir)
}

// pathDirectory returns the directory a request's path named, and whether its path named one.
func pathDirectory(ctx context.Context) (string, bool) {
	dir, ok := ctx.Value(pathDirectoryKey{}).(string)

	return dir, ok
}

// bindPathDirectory returns r with the /dir/<escaped> segment its path leads with taken off, the directory it names kept
// on its context, and whether the request may go on. A segment from a peer that is not loopback is refused with 403, as
// an account pin is refused, so that nothing is sent upstream for it. A segment that does not name an absolute directory
// is refused with 400. A request that carries no segment, or whose segment is already bound, is returned as it is.
func (g *Gateway) bindPathDirectory(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	if _, bound := pathDirectory(r.Context()); bound {
		return r, true
	}
	escaped, rest, ok := SplitDirectory(r.URL.EscapedPath())
	if !ok {
		return r, true
	}
	if !isLoopbackPeer(r.RemoteAddr) {
		g.abort(r.Context(), w, http.StatusForbidden, errorTypePermission, msgDirectoryPeer,
			fmt.Errorf("gateway: directory path from non-loopback peer %s", r.RemoteAddr))

		return nil, false
	}
	dir, err := url.PathUnescape(escaped)
	if err != nil || !path.IsAbs(dir) {
		g.abort(r.Context(), w, http.StatusBadRequest, errorTypeInvalidRequest, msgDirectoryInvalid,
			fmt.Errorf("gateway: directory path names %q, which is not an absolute directory", escaped))

		return nil, false
	}
	restPath, err := url.PathUnescape(rest)
	if err != nil {
		g.abort(r.Context(), w, http.StatusBadRequest, errorTypeInvalidRequest, msgDirectoryInvalid,
			fmt.Errorf("gateway: unescape the request path after the directory: %w", err))

		return nil, false
	}

	// The request continues with the path after the segment, so its context and rest resolve as they would without it.
	target := *r.URL
	target.Path = restPath
	target.RawPath = rest
	bound := r.WithContext(withPathDirectory(r.Context(), dir))
	bound.URL = &target

	return bound, true
}

// requestDirectory returns the directory a request comes from, or the empty string when it has none. A directory the
// request's path names gives that directory, ahead of its session. Otherwise the request's Claude session is named by
// X-Claude-Code-Session-Id, or else by metadata.user_id. A session that carries a directory gives that directory.
// Otherwise the directory is the working directory the request's system prompt names. A step's worktree resolves to the
// step's workspace in every case. A failed store read is returned as an error, so that the caller decides what a request
// whose directory is unknown does.
func (g *Gateway) requestDirectory(r *http.Request, snap *store.RoutesSnapshot, body []byte) (string, error) {
	if dir, named := pathDirectory(r.Context()); named {
		return stepDirectory(cleanDirectory(dir), snap.StepWorkspaces), nil
	}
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

	return stepDirectory(cwd, stepWorkspaces)
}

// stepDirectory returns dir, a cleaned directory, unless it is a step's worktree. A step's worktree gives the step's
// workspace, which may be empty.
func stepDirectory(dir string, stepWorkspaces map[string]string) string {
	if workspace, ok := stepWorkspaces[dir]; ok {
		return cleanDirectory(workspace)
	}

	return dir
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
