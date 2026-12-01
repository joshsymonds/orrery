package notice_test

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/inapp"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/store"
)

// accountDeleteRecorder is a store that records the account each delete names, in call order.
type accountDeleteRecorder struct {
	*store.Store
	deleted []string
}

func (r *accountDeleteRecorder) DeletePushedAccount(ctx context.Context, account string) error {
	r.deleted = append(r.deleted, account)
	return r.Store.DeletePushedAccount(ctx, account)
}

// Two notices whose keys differ only by account are two notices: each is pushed and stored under its own account, a
// clear of one leaves the other's row, and each keeps its own notice history row.
func TestNoticeAccountKeptApartThroughPushClearAndHistory(t *testing.T) {
	const at = attachAt
	ctx := context.Background()
	s := openStore(ctx, t, filepath.Join(t.TempDir(), "orrery.db"))
	rows := &accountDeleteRecorder{Store: s}
	sender := &fakeSender{}
	n := newNotices(sender, &clock{at: time.Unix(at, 0)})
	n.Attach(ctx, rows)
	alpha := notice.Key{Account: "acct-alpha@1900000000"}
	beta := notice.Key{Account: "acct-beta@1900000000"}

	n.Notify(ctx, alpha, build(push.Notification{Summary: "alpha"}), nil)
	n.Wait()
	n.Notify(ctx, beta, build(push.Notification{Summary: "beta"}), nil)
	n.Wait()
	wantCalls(t, sender.snapshot(),
		call{kind: "publish", note: push.Notification{Summary: "alpha", Host: "host-a", Time: at}},
		call{kind: "publish", note: push.Notification{Summary: "beta", Host: "host-a", Time: at}},
	)
	wantRows(t, storedPushes(ctx, t, s),
		store.PushedRow{Account: alpha.Account, Time: at},
		store.PushedRow{Account: beta.Account, Time: at},
	)

	n.Seen(ctx, alpha, at)
	n.Wait()
	// push.Clear names no account, so the clear is checked by its kind; the stored rows show which account it cleared.
	if calls := sender.snapshot(); len(calls) != 3 || calls[2].kind != "clear" {
		t.Fatalf("calls after seen = %+v, want a third call that is a clear", calls)
	}
	wantRows(t, storedPushes(ctx, t, s), store.PushedRow{Account: beta.Account, Time: at})
	if want := []string{alpha.Account}; !reflect.DeepEqual(rows.deleted, want) {
		t.Fatalf("deletes = %q, want %q", rows.deleted, want)
	}

	historyRow := func(account, title string) store.NoticeHistoryRow {
		return store.NoticeHistoryRow{
			Key: store.NoticeHistoryKey{Account: account}, State: "limit", Title: title, Body: "the limit is spent",
			Time: at,
		}
	}
	for _, row := range []store.NoticeHistoryRow{
		historyRow(alpha.Account, "alpha"),
		historyRow(beta.Account, "beta"),
		historyRow(beta.Account, "beta again"),
	} {
		if err := s.RecordNoticeHistory(ctx, row); err != nil {
			t.Fatalf("RecordNoticeHistory %+v: %v", row.Key, err)
		}
	}
	history, err := s.NoticeHistory(ctx, 0)
	if err != nil {
		t.Fatalf("NoticeHistory: %v", err)
	}
	titles := make(map[string]string)
	for _, row := range history {
		titles[row.Key.Account] = row.Title
	}
	if want := map[string]string{alpha.Account: "alpha", beta.Account: "beta again"}; len(history) != 2 ||
		!reflect.DeepEqual(titles, want) {
		t.Fatalf("history = %+v, want one unread row of each account titled %v", history, want)
	}

	unread, err := s.MarkNoticeHistoryRead(ctx, store.NoticeHistoryKey{Account: alpha.Account}, at)
	if err != nil {
		t.Fatalf("MarkNoticeHistoryRead: %v", err)
	}
	if unread {
		t.Fatalf("alpha still has an unread row after it was marked read")
	}
	keys, err := s.UnreadNoticeHistoryKeys(ctx)
	if err != nil {
		t.Fatalf("UnreadNoticeHistoryKeys: %v", err)
	}
	if want := []store.NoticeHistoryKey{{Account: beta.Account}}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("unread keys = %+v, want %+v", keys, want)
	}
}

// accountNoticeSource is the NoticeSource of the notice service test. It records each key Seen names, and lists one
// history row of account.
type accountNoticeSource struct {
	account string
	mu      sync.Mutex
	seen    []notice.Key
}

func (f *accountNoticeSource) Watch() ([]inapp.Notice, <-chan inapp.Change, func()) {
	return nil, nil, func() {}
}

func (f *accountNoticeSource) Seen(_ context.Context, key notice.Key) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, key)
}

func (f *accountNoticeSource) List(context.Context) ([]store.NoticeHistoryRow, error) {
	return []store.NoticeHistoryRow{{
		Key:   store.NoticeHistoryKey{Account: f.account},
		State: "limit", Title: "Usage limit", Body: "spent", Time: 1700000000,
	}}, nil
}

func (f *accountNoticeSource) ReadAll(context.Context) error { return nil }

// A key that names an account reaches the notice source with its account, and a history row's account reaches the
// client with its key. A key that names an account and another field is refused as invalid.
func TestNoticeAccountCarriedThroughNoticeService(t *testing.T) {
	ctx := context.Background()
	const account = "acct-alpha@1900000000"
	source := &accountNoticeSource{account: account}
	srv := httptest.NewServer(enginehost.NewHandler(enginehost.ServeConfig{Notices: source}))
	t.Cleanup(srv.Close)
	client := enginev1connect.NewNoticesClient(srv.Client(), srv.URL)

	if _, err := client.Seen(ctx, connect.NewRequest(&v1.NoticesSeenRequest{
		Key: &v1.NoticeKey{Account: account},
	})); err != nil {
		t.Fatalf("Seen of an account key: %v", err)
	}
	wantSeen := []notice.Key{{Account: account}}
	source.mu.Lock()
	seen := source.seen
	source.mu.Unlock()
	if !reflect.DeepEqual(seen, wantSeen) {
		t.Fatalf("Seen reached the source as %+v, want %+v", seen, wantSeen)
	}

	listed, err := client.List(ctx, connect.NewRequest(&v1.NoticesListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed.Msg.GetNotices()) != 1 || listed.Msg.GetNotices()[0].GetKey().GetAccount() != account {
		t.Fatalf("List = %+v, want one notice keyed by account %q", listed.Msg.GetNotices(), account)
	}

	_, err = client.Seen(ctx, connect.NewRequest(&v1.NoticesSeenRequest{
		Key: &v1.NoticeKey{Pane: "%3", Account: account},
	}))
	if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
		t.Fatalf("Seen of a key naming a pane and an account: code %v, want %v", code, connect.CodeInvalidArgument)
	}
}
