package server_test

import (
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/gateway"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
)

func finishRetentionHeaders(t *testing.T, path, account string, at int64, fields map[string]string) {
	t.Helper()
	ctx := t.Context()
	l, err := ledger.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	}()
	id, err := l.Start(ctx, ledger.Start{Account: account, StartedAt: at - 1})
	if err != nil {
		t.Fatal(err)
	}
	header := make(http.Header)
	for field, value := range fields {
		header.Set("anthropic-ratelimit-unified-"+field, value)
	}
	finish := ledger.Finish{CompletedAt: at, ResolvedModel: readingsModel, Claims: gateway.UnifiedClaims(header, at)}
	if err := l.Finish(ctx, id, finish); err != nil {
		t.Fatal(err)
	}
}

func TestUsageRetentionReadings(t *testing.T) {
	outside := map[string]string{"7d_oi-utilization": "0.21", "7d_oi-status": "allowed",
		"7d_oi-reset": strconv.FormatInt(readingsFiveReset, 10)}
	t.Run("sole 21 percent, zero versus absent and Reset unknown age", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "ledger.db")
		finishRetentionHeaders(t, path, readingsAccountB, readingsFirst, outside)
		finishRetentionHeaders(t, path, readingsAccountB, readingsSecond, map[string]string{"7d_oi-utilization": "NaN"})
		usage := usageSpendClient(t, newSpendHandler(t, ledger.NewReader(path)))
		read := func(want ...*orreryv1.UsageReading) []*orreryv1.UsageReading {
			t.Helper()
			got, err := usage.Readings(ctx, connect.NewRequest(&orreryv1.UsageReadingsRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			rows := got.Msg.GetReadings()
			if !slices.EqualFunc(rows, want, func(a, b *orreryv1.UsageReading) bool { return proto.Equal(a, b) }) {
				t.Fatalf("Usage.Readings=%v, want %v", rows, want)
			}
			t.Logf("Usage.Readings after reopen: %v", rows)
			return rows
		}
		oi := &orreryv1.UsageReading{Account: readingsAccountB, Claim: "7d_oi", Utilization: new(0.21),
			Reset_: new(readingsFiveReset), Status: "allowed", Observed: readingsFirst}
		sole := read(oi)
		t.Logf("sole current account=%s %.0f%% at %d", sole[0].Account, 100*sole[0].GetUtilization(), readingsSecond)
		finishRetentionHeaders(t, path, readingsAccountB, readingsSecond+1, map[string]string{
			"5h-utilization": "0", "5h-reset": strconv.FormatInt(readingsFiveReset, 10), "5h-status": "allowed",
			"overage-status": "rejected",
		})
		now := readingsSecond + 91
		finishRetentionHeaders(t, path, readingsAccountB, now, nil)
		rows := read(
			&orreryv1.UsageReading{Account: readingsAccountB, Claim: "5h", Utilization: new(0.0),
				Reset_: new(readingsFiveReset), Status: "allowed", Observed: readingsSecond + 1},
			oi,
			&orreryv1.UsageReading{
				Account:  readingsAccountB,
				Claim:    "overage",
				Status:   "rejected",
				Observed: readingsSecond + 1,
			},
		)
		if age := now - rows[2].Observed; age != 90 {
			t.Fatalf("overage age=%ds", age)
		}
		t.Logf("overage Reset unknown: last observed %ds ago at now=%d; not fresh headroom", now-rows[2].Observed, now)
	})

	t.Run("legacy outside-group recovery, reset boundary and withdrawal", func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "ledger.db")
		finishRetentionHeaders(t, path, readingsAccountA, readingsFirst, map[string]string{
			"7d_oi-utilization": "1",
			"7d_oi-status":      "rejected",
			"7d_oi-reset":       strconv.FormatInt(readingsWeekReset, 10),
		})
		finishRetentionHeaders(t, path, readingsAccountB, readingsFirst, outside)
		finishRetentionHeaders(t, path, readingsAccountB, readingsSecond, nil)
		// Recreate the old stored bit after the carrying model's empty answer. Read it for the pre-repair control.
		db, err := sql.Open("sqlite3", path)
		if err != nil {
			t.Fatal(err)
		}
		var oldDropped bool
		err = db.QueryRowContext(ctx, `UPDATE limit_readings SET dropped = 1 WHERE account = ? AND claim = '7d_oi'
			RETURNING dropped`, readingsAccountB).Scan(&oldDropped)
		if closeErr := db.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || !oldDropped {
			t.Fatalf("legacy drop=%t, err=%v", oldDropped, err)
		}
		reader := ledger.NewReader(path)
		rows, err := reader.Readings(ctx)
		if err != nil || len(rows) != 2 {
			t.Fatalf("reopened readings=%v err=%v", rows, err)
		}
		usage := usageSpendClient(t, newSpendHandler(t, reader))
		state := accountroute.LimitState{
			Members: map[string]accountroute.Member{
				readingsAccountA: {Name: "limited", Group: "one"}, readingsAccountB: {Name: "outside", Group: "two"},
			},
			Default: readingsAccountA, Conversations: []string{"/synthetic"}, Now: readingsFiveReset - 1,
			Readings: slices.Clone(rows),
		}
		choices := func(label string, want ...accountroute.Choice) {
			t.Helper()
			qs := accountroute.Questions(state)
			if len(qs) != 1 || qs[0].Account != readingsAccountA || qs[0].Until != readingsWeekReset ||
				qs[0].Claim != "7d_oi" || !slices.Equal(qs[0].Choices, want) {
				t.Fatalf("%s questions=%+v, want choices=%+v", label, qs, want)
			}
			_, err := accountroute.CheckAnswer(state, readingsAccountA, readingsWeekReset, readingsAccountB)
			if (len(want) == 2 && err != nil) || (len(want) == 1 && !errors.Is(err, accountroute.ErrChoiceNotOffered)) {
				t.Fatalf("%s CheckAnswer: %v", label, err)
			}
			t.Logf("%s now=%d choices=%+v", label, state.Now, qs[0].Choices)
		}
		wait := accountroute.Choice{Wait: true}
		state.Readings[1].Dropped = oldDropped
		choices("before recovery", wait)
		state.Readings = rows
		for _, now := range []int64{readingsFiveReset - 1, readingsFiveReset, readingsFiveReset + 1} {
			state.Now = now
			got, err := usage.Readings(ctx, connect.NewRequest(&orreryv1.UsageReadingsRequest{}))
			if err != nil || len(got.Msg.Readings) != 2 {
				t.Fatalf("Usage.Readings: %v, %v", got, err)
			}
			b := got.Msg.Readings[1]
			if !proto.Equal(b, &orreryv1.UsageReading{Account: readingsAccountB, Claim: "7d_oi", Utilization: new(0.21),
				Status: "allowed", Reset_: new(readingsFiveReset), Observed: readingsFirst}) {
				t.Fatalf("outside history=%v", b)
			}
			t.Logf("now=%d API history=%v", now, b)
			if now < readingsFiveReset {
				choices("recovered", accountroute.Choice{Account: readingsAccountB, Name: "outside"}, wait)
			} else {
				choices("expired", wait)
			}
		}
		finishRetentionHeaders(t, path, readingsAccountA, state.Now, map[string]string{
			"7d_oi-utilization": "0",
			"7d_oi-status":      "allowed",
			"7d_oi-reset":       strconv.FormatInt(readingsWeekReset, 10),
		})
		state.Readings, err = reader.Readings(ctx)
		if err != nil || len(state.Readings) != 2 || state.Readings[0].Status != "allowed" {
			t.Fatalf("after lift: %v err=%v", state.Readings, err)
		}
		qs := accountroute.Questions(state)
		_, err = accountroute.CheckAnswer(state, readingsAccountA, readingsWeekReset, accountroute.WaitChoice)
		if len(qs) != 0 || !errors.Is(err, accountroute.ErrQuestionWithdrawn) {
			t.Fatalf("after lift: %+v, %v", qs, err)
		}
		t.Logf("after lift questions=%v CheckAnswer=%v", qs, err)
	})
}
