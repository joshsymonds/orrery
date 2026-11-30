package server_test

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// designNoticeKeyMessage is the seq of the design event that asks, as the engine sends it with each design notice.
const designNoticeKeyMessage = int64(42)

// designNoticeKeyPairs returns one pair per design part, each naming the synthetic design, so a relay or a forward
// that drops a design field fails.
func designNoticeKeyPairs() []noticeKeyPair {
	return []noticeKeyPair{
		{
			&enginev1.NoticeKey{Design: "synthetic-design", DesignEpic: "synthetic-epic"},
			&orreryv1.NoticeKey{Design: "synthetic-design", DesignEpic: "synthetic-epic"},
		},
		{
			&enginev1.NoticeKey{Design: "synthetic-design", DesignContract: "synthetic-contract"},
			&orreryv1.NoticeKey{Design: "synthetic-design", DesignContract: "synthetic-contract"},
		},
		{
			&enginev1.NoticeKey{Design: "synthetic-design", DesignQuestion: "Q3"},
			&orreryv1.NoticeKey{Design: "synthetic-design", DesignQuestion: "Q3"},
		},
		{
			&enginev1.NoticeKey{Design: "synthetic-design", DesignStep: "synthetic-step"},
			&orreryv1.NoticeKey{Design: "synthetic-design", DesignStep: "synthetic-step"},
		},
	}
}

func TestDesignNoticeKeyWatchRelaysEveryPartAndMessage(t *testing.T) {
	t.Parallel()
	pairs := designNoticeKeyPairs()
	engineMsgs := make([]*enginev1.NoticesWatchResponse, 0, 2*len(pairs))
	want := make([]*orreryv1.NoticesWatchResponse, 0, 2*len(pairs))
	for _, pair := range pairs {
		engineMsgs = append(engineMsgs, &enginev1.NoticesWatchResponse{
			Change: &enginev1.NoticesWatchResponse_Shown{Shown: &enginev1.InAppNotice{
				Key: pair.engine, State: "waiting", Title: "synthetic title", Body: "synthetic body",
				Block: &enginev1.NoticeBlock{Kind: "question", Ref: "Q3"}, Message: designNoticeKeyMessage,
			}},
		})
		want = append(want, &orreryv1.NoticesWatchResponse{Change: &orreryv1.NoticesWatchResponse_Shown{
			Shown: &orreryv1.InAppNotice{
				Key: pair.page, State: "waiting", Title: "synthetic title", Body: "synthetic body",
				Block: &orreryv1.NoticeBlock{Kind: "question", Ref: "Q3"}, Message: designNoticeKeyMessage,
			},
		}})
	}
	for _, pair := range pairs {
		engineMsgs = append(engineMsgs, &enginev1.NoticesWatchResponse{
			Change: &enginev1.NoticesWatchResponse_Ended{Ended: pair.engine},
		})
		want = append(want, &orreryv1.NoticesWatchResponse{
			Change: &orreryv1.NoticesWatchResponse_Ended{Ended: pair.page},
		})
	}
	fake := &fakeNoticesEngine{msgs: engineMsgs, block: true}
	notices := noticesClient(t, guardedNoticesHandler(t, newFakeNoticesOrreryd(t, fake), 0, nil))

	stream := openNotices(t, notices)
	for i, wantMsg := range want {
		if !stream.Receive() {
			t.Fatalf("message %d: stream ended before it: %v", i, stream.Err())
		}
		if !proto.Equal(stream.Msg(), wantMsg) {
			t.Fatalf("message %d = %v, want %v", i, stream.Msg(), wantMsg)
		}
	}
}

func TestDesignNoticeKeyListRelaysEveryPartAndMessage(t *testing.T) {
	t.Parallel()
	pairs := designNoticeKeyPairs()
	engineNotices := make([]*enginev1.ListedNotice, 0, len(pairs))
	want := make([]*orreryv1.ListedNotice, 0, len(pairs))
	for i, pair := range pairs {
		read := i%2 == 1
		engineNotices = append(engineNotices, &enginev1.ListedNotice{
			Key: pair.engine, State: "done", Title: "synthetic title", Body: "synthetic body",
			Time: int64(1700000000 + 100*i), Read: read, Message: designNoticeKeyMessage,
		})
		want = append(want, &orreryv1.ListedNotice{
			Key: pair.page, State: "done", Title: "synthetic title", Body: "synthetic body",
			Time: int64(1700000000 + 100*i), Read: read, Message: designNoticeKeyMessage,
		})
	}
	fake := &fakeNoticesEngine{listed: engineNotices}
	notices := noticesClient(t, guardedNoticesHandler(t, newFakeNoticesOrreryd(t, fake), 0, nil))

	resp, err := notices.List(t.Context(), connect.NewRequest(&orreryv1.NoticesListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if !proto.Equal(resp.Msg, &orreryv1.NoticesListResponse{Notices: want}) {
		t.Fatalf("List = %v, want %v", resp.Msg, want)
	}
}

func TestDesignNoticeKeySeenForwardsEveryPart(t *testing.T) {
	t.Parallel()
	fake := &fakeNoticesEngine{}
	notices := noticesClient(t, guardedNoticesHandler(t, newFakeNoticesOrreryd(t, fake), 0, nil))

	pairs := designNoticeKeyPairs()
	for _, pair := range pairs {
		if _, err := notices.Seen(
			t.Context(),
			connect.NewRequest(&orreryv1.NoticesSeenRequest{Key: pair.page}),
		); err != nil {
			t.Fatalf("Seen %v: %v", pair.page, err)
		}
	}
	calls := fake.recorded()
	if len(calls) != len(pairs) {
		t.Fatalf("Seen forwarded %d requests, want %d", len(calls), len(pairs))
	}
	for i, pair := range pairs {
		if !proto.Equal(calls[i].GetKey(), pair.engine) {
			t.Fatalf("Seen %d forwarded key %v, want %v", i, calls[i].GetKey(), pair.engine)
		}
	}
}
