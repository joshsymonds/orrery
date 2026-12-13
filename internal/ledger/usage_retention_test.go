package ledger

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

// Replay only the old last statement of Finish against synthetic, already finalized requests.
const legacyDropOmittedSQL = `UPDATE limit_readings SET dropped = 1
	WHERE account = ? AND observed_at <= ?
	AND NOT EXISTS (SELECT 1 FROM request_claims c WHERE c.request_id = ? AND c.claim = limit_readings.claim)
	AND EXISTS (SELECT 1 FROM limit_claim_models m
		WHERE m.account = limit_readings.account AND m.claim = limit_readings.claim AND m.model = ?)`

func TestUsageRetentionOmissions(t *testing.T) {
	for _, tc := range []struct {
		name, source, model   string
		completed, legacyDrop int64
		claims                []Claim
	}{
		{"same carrier empty", carrierModel, carrierModel, readingsThird, 1, nil},
		{"different noncarrier", carrierModel, otherModel, readingsThird, 0, nil},
		{"blank carrier", "", "", readingsThird, 1, nil},
		{"equal completion", carrierModel, carrierModel, readingsSecond, 1, nil},
		{"older completion", carrierModel, carrierModel, readingsFirst, 0, nil},
		{"partial claim set", carrierModel, carrierModel, readingsThird, 1,
			[]Claim{claimOf("5h", 0.4, fiveHourReset, "allowed")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			l, db := openWriteLedger(t)
			first := finishAt(t, l, tc.source, readingsSecond, claimOf("7d_oi", 0.21, sevenDayReset, "allowed"))
			next := finishAt(t, l, tc.model, tc.completed, tc.claims...)
			want := storedReading{Utilization: nullFloat(0.21), ResetAt: nullInt(sevenDayReset),
				Status: "allowed", ObservedAt: readingsSecond, RequestID: first}
			got := readReading(t, db, "7d_oi")
			if got != want {
				t.Fatalf("after omission: %+v, want %+v", got, want)
			}
			var completed int64
			var model string
			err := db.QueryRowContext(ctx, `SELECT completed_at, resolved_model FROM requests WHERE id = ?`, next).
				Scan(&completed, &model)
			if err != nil || completed != tc.completed || model != tc.model || next == first {
				t.Fatalf("omitting request %d: time=%d model=%q err=%v", next, completed, model, err)
			}
			if n := countRows(t, db, `SELECT count(*) FROM request_claims`); n != int64(1+len(tc.claims)) {
				t.Fatalf("claims history = %d", n)
			}
			if _, err := db.ExecContext(
				ctx,
				legacyDropOmittedSQL,
				readingsAccount,
				completed,
				next,
				model,
			); err != nil {
				t.Fatal(err)
			}
			legacy := readReading(t, db, "7d_oi")
			want.Dropped = tc.legacyDrop
			if legacy != want {
				t.Fatalf("legacy: %+v, want %+v", legacy, want)
			}
			t.Logf(
				"request=%d model=%q at=%d legacy dropped=%d; repaired 7d_oi=%+v",
				next,
				model,
				completed,
				legacy.Dropped,
				got,
			)
		})
	}

	t.Run("read-only legacy recovery before traffic requires intact source", testLegacyOmission)
	t.Run("account isolation, rollback, rejection and valid zero", testRetentionReplacement)
	t.Run("overage Reset unknown keeps age until replacement", testRetentionOverage)
	t.Run("native quota survives token-only RecordCodex and reopen", testRetentionCodex)
	t.Run("usage documentation: reproduction, uncertainty and unknown reset", func(t *testing.T) {
		data, err := os.ReadFile("../../docs/usage.md")
		if err != nil {
			t.Fatal(err)
		}
		doc := string(data)
		for _, subject := range []string{"dropOmittedSQL", "Reset unknown"} {
			if !strings.Contains(doc, subject) {
				t.Errorf("docs/usage.md missing %q", subject)
			}
		}
		for line := range strings.Lines(doc) {
			if strings.Contains(line, "dropOmittedSQL") || strings.Contains(line, "Not established") ||
				strings.Contains(line, "Reset unknown") {
				t.Logf("docs/usage.md: %s", line)
			}
		}
	})
}

func testLegacyOmission(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	// The omitting model used to carry these claims but did not supply the latest reading.
	claims := []Claim{claimOf("7d_oi", 0.21, sevenDayReset, "allowed"),
		{Name: "overage", Status: "allowed"}, claimOf("5h", 0.7, fiveHourReset, "allowed")}
	finishAt(t, l, fableModel, readingsFirst-2, claims...)
	first := finishAt(t, l, "", readingsFirst, claims...)
	omit := finishAt(t, l, fableModel, readingsSecond)
	if _, err := l.db.ExecContext(
		ctx,
		legacyDropOmittedSQL,
		readingsAccount,
		readingsSecond,
		omit,
		fableModel,
	); err != nil {
		t.Fatal(err)
	}
	// A marked row whose source no longer supports this reset is not recoverable. An older answer must not revive it.
	if _, err := l.db.ExecContext(
		ctx,
		`UPDATE limit_readings SET reset_at = ? WHERE claim = '5h'`,
		fiveHourReset+1,
	); err != nil {
		t.Fatal(err)
	}
	// Even an exact match from a different account cannot support a marked observation.
	_, err = l.db.ExecContext(ctx, `INSERT INTO limit_readings
		(account, claim, utilization, reset_at, status, observed_at, request_id, dropped)
		SELECT 'other-account', claim, utilization, reset_at, status, observed_at, request_id, dropped
		FROM limit_readings WHERE claim = '7d_oi'`)
	if err != nil {
		t.Fatal(err)
	}
	finishAt(t, l, "", readingsFirst-1, claimOf("5h", 0.1, fiveHourReset, "allowed"))
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := NewReader(path).Readings(ctx)
	want := []Reading{
		{Account: readingsAccount, Claim: "5h", Utilization: new(0.7), Reset: new(fiveHourReset + 1),
			Status: "allowed", Observed: readingsFirst, Dropped: true},
		{Account: readingsAccount, Claim: "7d_oi", Utilization: new(0.21), Reset: new(sevenDayReset),
			Status: "allowed", Observed: readingsFirst},
		{Account: readingsAccount, Claim: "overage", Status: "allowed", Observed: readingsFirst},
		{Account: "other-account", Claim: "7d_oi", Utilization: new(0.21), Reset: new(sevenDayReset),
			Status: "allowed", Observed: readingsFirst, Dropped: true},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("reopened readings = %+v, err=%v, want %+v", got, err, want)
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	raw := readReading(t, db, "7d_oi")
	if raw.Dropped != 1 || raw.RequestID != first ||
		countRows(t, db, `SELECT count(*) FROM limit_readings WHERE dropped=1`) != 4 {
		t.Fatalf("legacy rows modified: %+v", raw)
	}
	t.Logf("different prior carrier omitted 7d_oi: raw=%+v; reopened %.2f dropped=%t, overage dropped=%t",
		raw, *got[1].Utilization, got[1].Dropped, got[2].Dropped)
	t.Logf("invalidations remain dropped: changed reset=%t other account=%t", got[0].Dropped, got[3].Dropped)
}

func testRetentionReplacement(t *testing.T) {
	ctx := t.Context()
	l, db := openWriteLedger(t)
	first := finishAt(t, l, carrierModel, readingsFirst, claimOf("7d_oi", 0.21, sevenDayReset, "allowed"))
	other, err := l.Start(ctx, Start{Account: "another", StartedAt: readingsFirst})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Finish(ctx, other, Finish{ResolvedModel: carrierModel, CompletedAt: readingsSecond,
		Claims: []Claim{claimOf("7d_oi", 0.8, sevenDayReset, "allowed")}}); err != nil {
		t.Fatal(err)
	}
	finishAt(t, l, carrierModel, readingsSecond)
	id, err := l.Start(ctx, Start{Account: readingsAccount, StartedAt: readingsSecond})
	if err != nil {
		t.Fatal(err)
	}
	// Fail after the reading upsert, so a partial commit would lose the retained observation.
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER fail_model BEFORE INSERT ON limit_claim_models
		BEGIN SELECT RAISE(ABORT, 'synthetic model write failure'); END`); err != nil {
		t.Fatal(err)
	}
	finish := Finish{ResolvedModel: carrierModel, CompletedAt: readingsThird,
		Claims: []Claim{claimOf("7d_oi", 1, sevenDayReset, "rejected")}}
	if err := l.Finish(ctx, id, finish); err == nil {
		t.Fatal("expected failed model write")
	}
	retained := readReading(t, db, "7d_oi")
	if retained != (storedReading{Utilization: nullFloat(0.21), ResetAt: nullInt(sevenDayReset),
		Status: "allowed", ObservedAt: readingsFirst, RequestID: first}) {
		t.Fatalf("after rollback: %+v", retained)
	}
	if _, err := db.ExecContext(ctx, `DROP TRIGGER fail_model`); err != nil {
		t.Fatal(err)
	}
	if err := l.Finish(ctx, id, finish); err != nil {
		t.Fatal(err)
	}
	finishAt(t, l, carrierModel, readingsThird+1)
	rejected := readReading(t, db, "7d_oi")
	if rejected != (storedReading{Utilization: nullFloat(1), ResetAt: nullInt(sevenDayReset),
		Status: "rejected", ObservedAt: readingsThird, RequestID: id}) {
		t.Fatalf("after rejected then omitted: %+v", rejected)
	}
	last := finishAt(t, l, otherModel, readingsThird+2, claimOf("7d_oi", 0, sevenDayReset, "allowed"))
	zero := readReading(t, db, "7d_oi")
	if zero != (storedReading{Utilization: nullFloat(0), ResetAt: nullInt(sevenDayReset),
		Status: "allowed", ObservedAt: readingsThird + 2, RequestID: last}) {
		t.Fatalf("after recovery: %+v", zero)
	}
	var otherID int64
	err = db.QueryRowContext(ctx, `SELECT request_id FROM limit_readings WHERE account = 'another'
		AND claim = '7d_oi' AND utilization = 0.8 AND dropped = 0`).Scan(&otherID)
	if err != nil || otherID != other {
		t.Fatalf("other account request=%d, err=%v", otherID, err)
	}
	t.Logf("other request=%d; rollback=%+v rejection=%+v recovery=%+v", otherID, retained, rejected, zero)
}

func testRetentionOverage(t *testing.T) {
	l, db := openWriteLedger(t)
	first := finishAt(t, l, carrierModel, readingsFirst, Claim{Name: "overage", Status: "allowed"})
	finishAt(t, l, carrierModel, readingsSecond)
	got := readReading(t, db, "overage")
	if got != (storedReading{Status: "allowed", ObservedAt: readingsFirst, RequestID: first}) {
		t.Fatalf("omitted overage: %+v", got)
	}
	last := finishAt(t, l, carrierModel, readingsThird, Claim{Name: "overage", Status: "rejected"})
	replaced := readReading(t, db, "overage")
	if replaced != (storedReading{Status: "rejected", ObservedAt: readingsThird, RequestID: last}) {
		t.Fatalf("new overage: %+v", replaced)
	}
	t.Logf(
		"Reset unknown: at %d age=%ds row=%+v; replacement=%+v",
		readingsSecond,
		readingsSecond-got.ObservedAt,
		got,
		replaced,
	)
}

func testRetentionCodex(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	account := CodexAccount("invented-host")
	claim := claimOf("codex-primary-300m", 0.21, fiveHourReset, "allowed")
	if err := l.RecordCodexLimit(ctx, account, readingsFirst, claim); err != nil {
		t.Fatal(err)
	}
	start := Start{Account: account, Seat: account, StartedAt: readingsSecond}
	usage := session.Usage{ThreadID: "thread-example", TurnID: "turn-example", Model: carrierModel, InputTokens: 42}
	if err := l.RecordCodex(ctx, start, usage); err != nil {
		t.Fatal(err)
	}
	var id int64
	err = l.db.QueryRowContext(ctx, `SELECT id FROM requests JOIN codex_usage ON request_id = id
		WHERE account = ? AND requests.input_tokens = 42 AND completed_at = ?`, account, readingsSecond).Scan(&id)
	if err != nil || countRows(t, l.db, `SELECT count(*) FROM request_claims`) != 0 {
		t.Fatalf("token-only request: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := NewReader(path).Readings(ctx)
	want := []Reading{{Account: account, Claim: claim.Name, Utilization: claim.Utilization, Reset: claim.Reset,
		Status: claim.Status, Observed: readingsFirst}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("native window after token update = %+v, %v", got, err)
	}
	t.Logf("token-only request=%d at %d; reopened %s %.2f observed=%d reset=%d", id, readingsSecond,
		got[0].Account, *got[0].Utilization, got[0].Observed, *got[0].Reset)
}
