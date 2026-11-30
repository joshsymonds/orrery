package enginehost

import (
	"path/filepath"
	"reflect"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/deskstream"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/inapp"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/store"
)

// designKeyName is the design the design key tests are about. designKeyMessage is the seq of its event that asks.
const (
	designKeyName    = "synthetic-design"
	designKeyMessage = int64(42)
)

// designKeyCase pairs one design part's engine key with the notice key it names.
type designKeyCase struct {
	name string
	key  *v1.NoticeKey
	want notice.Key
}

// designKeyCases returns one case per design part.
func designKeyCases() []designKeyCase {
	return []designKeyCase{
		{
			name: "epic",
			key:  &v1.NoticeKey{Design: designKeyName, DesignEpic: "synthetic-epic"},
			want: notice.Key{Design: designKeyName, DesignEpic: "synthetic-epic"},
		},
		{
			name: "contract",
			key:  &v1.NoticeKey{Design: designKeyName, DesignContract: "synthetic-contract"},
			want: notice.Key{Design: designKeyName, DesignContract: "synthetic-contract"},
		},
		{
			name: "question",
			key:  &v1.NoticeKey{Design: designKeyName, DesignQuestion: "Q3"},
			want: notice.Key{Design: designKeyName, DesignQuestion: "Q3"},
		},
		{
			name: "step",
			key:  &v1.NoticeKey{Design: designKeyName, DesignStep: "synthetic-step"},
			want: notice.Key{Design: designKeyName, DesignStep: "synthetic-step"},
		},
	}
}

func TestDesignNoticeKeySeenReachesRouterWithEveryPart(t *testing.T) {
	t.Parallel()
	for _, tc := range designKeyCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			router := &fakeRouter{}
			client := startNoticesServer(t, NewPageNotices(inapp.NewHub(), router, nil, noticeNow))

			if _, err := client.Seen(t.Context(), connect.NewRequest(&v1.NoticesSeenRequest{Key: tc.key})); err != nil {
				t.Fatalf("Seen: %v", err)
			}

			want := []seenReport{{key: tc.want, seen: noticeNow().Unix()}}
			if !reflect.DeepEqual(router.seens, want) {
				t.Fatalf("router seen = %+v, want %+v", router.seens, want)
			}
		})
	}
}

func TestDesignNoticeKeySeenRefusesKeysThatAreNotOneDesignKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		key  *v1.NoticeKey
	}{
		{name: "design without a part", key: &v1.NoticeKey{Design: designKeyName}},
		{
			name: "two parts",
			key:  &v1.NoticeKey{Design: designKeyName, DesignEpic: "synthetic-epic", DesignStep: "synthetic-step"},
		},
		{name: "part without a design", key: &v1.NoticeKey{DesignEpic: "synthetic-epic"}},
		{name: "design and pane", key: &v1.NoticeKey{Design: designKeyName, DesignEpic: "synthetic-epic", Pane: "%3"}},
		{
			name: "design and epic",
			key:  &v1.NoticeKey{Design: designKeyName, DesignEpic: "synthetic-epic", Epic: "synthetic-epic"},
		},
		{
			name: "design and host",
			key:  &v1.NoticeKey{Design: designKeyName, DesignEpic: "synthetic-epic", Host: "synthetic-host"},
		},
		{name: "pane and part", key: &v1.NoticeKey{Pane: "%3", DesignEpic: "synthetic-epic"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			router := &fakeRouter{}
			client := startNoticesServer(t, NewPageNotices(inapp.NewHub(), router, nil, noticeNow))

			_, err := client.Seen(t.Context(), connect.NewRequest(&v1.NoticesSeenRequest{Key: tc.key}))
			if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
				t.Fatalf("Seen code = %v (err %v), want invalid_argument", code, err)
			}
			if len(router.seens) != 0 {
				t.Fatalf("router seen = %+v, want none", router.seens)
			}
		})
	}
}

func TestDesignNoticeKeyWatchCarriesKeyAndMessage(t *testing.T) {
	t.Parallel()
	pages := inapp.NewHub()
	key := notice.Key{Design: designKeyName, DesignQuestion: "Q3"}
	pages.Show(key, deskstream.Notice{
		State: "waiting", Title: "synthetic design", Body: "needs an answer", Block: "question", BlockRef: "Q3",
		Message: designKeyMessage,
	})
	client := startNoticesServer(t, NewPageNotices(pages, &fakeRouter{}, nil, noticeNow))

	stream, err := client.Watch(t.Context(), connect.NewRequest(&v1.NoticesWatchRequest{}))
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	wantKey := &v1.NoticeKey{Design: designKeyName, DesignQuestion: "Q3"}
	shown := &v1.NoticesWatchResponse{Change: &v1.NoticesWatchResponse_Shown{Shown: &v1.InAppNotice{
		Key: wantKey, State: "waiting", Title: "synthetic design", Body: "needs an answer",
		Block: &v1.NoticeBlock{Kind: "question", Ref: "Q3"}, Message: designKeyMessage,
	}}}
	if got := nextNoticeChange(t, stream); !proto.Equal(got, shown) {
		t.Fatalf("shown = %v, want %v", got, shown)
	}

	pages.End(key)
	ended := &v1.NoticesWatchResponse{Change: &v1.NoticesWatchResponse_Ended{Ended: wantKey}}
	if got := nextNoticeChange(t, stream); !proto.Equal(got, ended) {
		t.Fatalf("ended = %v, want %v", got, ended)
	}
}

func TestDesignNoticeKeyHistoryListsKeyAndMessageAndSeenMarksItsRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openHistoryStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	key := notice.Key{Design: designKeyName, DesignStep: "synthetic-step"}
	at := noticeNow().Unix() - 3600
	row := store.NoticeHistoryRow{
		Key: store.NoticeHistoryKey(key), State: "waiting", Title: "synthetic step title", Body: "synthetic step body",
		Time: at, Message: designKeyMessage,
	}
	if err := st.RecordNoticeHistory(ctx, row); err != nil {
		t.Fatalf("RecordNoticeHistory: %v", err)
	}
	router := historyRouter()
	t.Cleanup(router.Close)
	router.Attach(ctx, st)
	client := startNoticesServer(t, NewPageNotices(inapp.NewHub(), router, router, noticeNow))

	wantKey := &v1.NoticeKey{Design: designKeyName, DesignStep: "synthetic-step"}
	want := &v1.NoticesListResponse{Notices: []*v1.ListedNotice{{
		Key: wantKey, State: "waiting", Title: "synthetic step title", Body: "synthetic step body", Time: at,
		Message: designKeyMessage,
	}}}
	if got := listNotices(t, client); !proto.Equal(got, want) {
		t.Fatalf("List = %v, want %v", got, want)
	}

	if _, err := client.Seen(ctx, connect.NewRequest(&v1.NoticesSeenRequest{Key: wantKey})); err != nil {
		t.Fatalf("Seen: %v", err)
	}
	want.Notices[0].Read = true
	if got := listNotices(t, client); !proto.Equal(got, want) {
		t.Fatalf("List after Seen = %v, want %v", got, want)
	}
}
