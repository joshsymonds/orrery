package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// Like push subscriptions, this is private client state owned by serve.
type tabStore struct {
	mu  sync.Mutex
	dir string
}

func mountTabs(mux *http.ServeMux, cfg Config) string {
	path, handler := orreryv1connect.NewTabsHandler(&tabStore{dir: cfg.TabDir}, cfg.HandlerOptions...)
	mux.Handle(path, handler)
	return path
}

func (s *tabStore) Sync(
	_ context.Context,
	req *connect.Request[v1.TabsSyncRequest],
) (*connect.Response[v1.TabsSyncResponse], error) {
	login := req.Header().Get(HeaderLogin)
	if login == "" || s.dir == "" {
		return nil, listError(connect.CodeUnavailable, "tab storage unavailable")
	}
	if !validTabs(req.Msg.GetBefore()) || !validTabs(req.Msg.GetAfter()) {
		return nil, listError(connect.CodeInvalidArgument, "invalid tab layout")
	}
	path := filepath.Join(s.dir, fmt.Sprintf("%x.pb", sha256.Sum256([]byte(login))))
	s.mu.Lock()
	defer s.mu.Unlock()
	current := new(v1.TabsSyncResponse)
	data, err := os.ReadFile(filepath.Clean(path))
	if err == nil {
		err = proto.Unmarshal(data, current)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, connectError(err)
	}
	if len(req.Msg.GetBefore()) == 0 && len(req.Msg.GetAfter()) == 0 {
		return connect.NewResponse(current), nil
	}
	next := &v1.TabsSyncResponse{Tabs: mergeTabs(current.GetTabs(), req.Msg)}
	if !proto.Equal(next, current) {
		if err = saveTabs(path, next); err != nil {
			return nil, connectError(err)
		}
	}
	return connect.NewResponse(next), nil
}

var tabAccent = regexp.MustCompile("^#[0-9a-fA-F]{6}$")

func validTabs(tabs []*v1.SharedTab) bool {
	seen := map[string]bool{}
	for _, t := range tabs {
		id := t.GetId()
		if seen[id] || strings.TrimSpace(id) == "" || strings.ContainsRune(id+t.GetLabel(), 0) ||
			(t.GetLabel() != "" && strings.TrimSpace(t.GetLabel()) == "") ||
			(t.GetAccent() != "" && !tabAccent.MatchString(t.GetAccent())) ||
			len(t.GetTargets()) < 1 || len(t.GetTargets()) > 2 {
			return false
		}
		seen[id] = true
		for _, p := range t.GetTargets() {
			if !validTabTarget(p) {
				return false
			}
		}
	}
	return true
}

func validTabTarget(p *v1.TabTarget) bool {
	h, k, s := p.GetHost(), p.GetPane(), p.GetSession()
	if strings.ContainsRune(h+k+s, 0) || strings.TrimSpace(h) != h || strings.TrimSpace(k) != k ||
		strings.TrimSpace(s) != s {
		return false
	}
	return (h == "") == (k == "") && p.GetInbox() == (s == "" && k == "")
}

func tabIndex(tabs []*v1.SharedTab) map[string]*v1.SharedTab {
	index := make(map[string]*v1.SharedTab, len(tabs))
	for _, t := range tabs {
		index[t.GetId()] = t
	}
	return index
}

// Apply a delta by tab identity, never by conversation (copies and splits are
// independent). A client that only read its tabs cannot change their order.
func mergeTabs(current []*v1.SharedTab, req *v1.TabsSyncRequest) []*v1.SharedTab {
	before, after := tabIndex(req.GetBefore()), tabIndex(req.GetAfter())
	live := tabIndex(current)
	oldOrder, newOrder := []string{}, []string{}
	for _, t := range req.GetBefore() {
		id := t.GetId()
		if after[id] == nil {
			if !live[id].GetPinned() {
				delete(live, id)
			}
		} else {
			oldOrder = append(oldOrder, id)
		}
	}
	for _, t := range req.GetAfter() {
		id := t.GetId()
		if prior := before[id]; prior != nil {
			newOrder = append(newOrder, id)
			if live[id] != nil && !proto.Equal(prior, t) {
				live[id] = t
			}
		} else if live[id] == nil || t.GetWindow() != "" {
			live[id] = t
		}
	}
	// On the first import, a conversation already open on the phone and
	// desktop is one tab. Preserve every intentional desktop copy and split.
	if req.GetInitial() {
		combineInitialTabs(live)
	}
	// Concurrent opens outside the edited view survive a reorder.
	first, second := current, req.GetAfter()
	if !slices.Equal(oldOrder, newOrder) || (req.GetInitial() && len(second) > 0 && second[0].GetWindow() != "") {
		first, second = second, first
	}
	return orderedTabs(live, first, second)
}

func combineInitialTabs(live map[string]*v1.SharedTab) {
	desktop := map[string]bool{}
	for _, tab := range live {
		if tab.GetWindow() == "" {
			continue
		}
		for _, target := range tab.GetTargets() {
			if target.GetSession() != "" {
				desktop[target.GetSession()] = true
			}
		}
	}
	for id, tab := range live {
		if tab.GetWindow() == "" && len(tab.GetTargets()) == 1 && desktop[tab.GetTargets()[0].GetSession()] {
			delete(live, id)
		}
	}
}

func orderedTabs(live map[string]*v1.SharedTab, first, second []*v1.SharedTab) []*v1.SharedTab {
	out := make([]*v1.SharedTab, 0, len(live))
	for _, group := range [][]*v1.SharedTab{first, second} {
		for _, t := range group {
			if tab := live[t.GetId()]; tab != nil {
				out = append(out, tab)
				delete(live, t.GetId())
			}
		}
	}
	return out
}

func saveTabs(path string, tabs *v1.TabsSyncResponse) (err error) {
	data, err := proto.Marshal(tabs)
	if err != nil {
		return fmt.Errorf("marshal tabs: %w", err)
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create tabs directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".tabs-*")
	if err != nil {
		return fmt.Errorf("create tab file: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("write tabs: %w", err)
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("replace tabs: %w", err)
	}
	return nil
}
