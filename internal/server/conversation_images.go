package server

import (
	"bytes"
	"cmp"
	"context"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const (
	imagePath = "/conversation-image"
	// Bound the in-memory read on the node as well as the response.
	imageBytes = 16 << 20
)

// conversationImages serves raster images through the same login, client and
// device guards as a conversation. Only the store can supply the working root.
type conversationImages struct {
	cfg        Config
	controller string
}

func (h conversationImages) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || h.cfg.Sessions == nil {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), cmp.Or(h.cfg.ControlTimeout, defaultControlTimeout))
	defer cancel()
	query := r.URL.Query()
	host, dir := h.workspace(ctx, query)
	name := imageName(dir, query.Get("path"))
	if host == "" || name == "" {
		http.NotFound(w, r)
		return
	}
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED, Root: dir, Name: name, MaxBytes: imageBytes,
	}
	result, err := runOnHost(ctx, h.cfg.Fleet, host, &fleetv1.Work{
		Kind: &fleetv1.Work_File{File: &fleetv1.File{File: spec}},
	})
	if err != nil || !result.GetOk() || result.GetFile().GetError() != fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED {
		http.NotFound(w, r)
		return
	}
	data := result.GetFile().GetData()
	media := imageMediaType(name)
	if len(data) > imageBytes || http.DetectContentType(data) != media {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

func (h conversationImages) workspace(ctx context.Context, q url.Values) (string, string) {
	if id := q.Get("session"); id != "" {
		history, err := h.cfg.Sessions.EngineHistory(ctx, id, 0, 1)
		watch := sessionWatch{id: id, steps: h.cfg.Steps}
		if err != nil || watch.admit(ctx, history.Kind) != nil {
			return "", ""
		}
		return cmp.Or(history.Host, h.controller), history.Dir
	}
	host, pane := q.Get("host"), q.Get("pane")
	if pane == "" || (host != h.controller && !slices.Contains(h.cfg.Hosts, host)) {
		return "", ""
	}
	panes, err := reportedPanes(ctx, h.cfg.Sessions, h.cfg.Now(), []string{host})
	if err == nil {
		for _, row := range panes {
			if row.GetId() == pane {
				return host, row.GetCwd()
			}
		}
	}
	return "", ""
}

// imageName accepts relative paths and absolute paths inside the same working
// directory. Reject traversal before cleaning, including through a symlink.
func imageName(dir, name string) string {
	if !filepath.IsAbs(dir) || strings.HasPrefix(name, "//") || strings.ContainsAny(name, ":\\\x00") ||
		slices.Contains(strings.Split(name, "/"), "..") || imageMediaType(name) == "" {
		return ""
	}
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return ""
		}
		name = rel
	}
	name = filepath.Clean(name)
	if !fs.ValidPath(name) || !filepath.IsLocal(name) {
		return ""
	}
	return name
}

// imageMediaType returns the media type of the raster image at name by its extension, compared without case, or "" for
// any other extension.
func imageMediaType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return ""
	}
}
