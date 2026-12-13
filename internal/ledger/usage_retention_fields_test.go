package ledger

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

const (
	ten      int64 = 10 * 3600
	boundary       = ten + 600
	window         = "7d_oi"
)

type fieldFixture struct {
	*testing.T
	path, account string
	native        bool
	l             *Ledger
	trace         string
}

func newFieldFixture(t *testing.T, native bool) *fieldFixture {
	t.Helper()
	f := &fieldFixture{T: t, path: filepath.Join(t.TempDir(), "ledger.db"), account: readingsAccount, native: native}
	if native {
		f.account = CodexAccount("invented-host")
	}
	f.open()
	t.Cleanup(f.close)
	t.Cleanup(func() { t.Log(f.trace) })
	return f
}

func (f *fieldFixture) open() {
	l, err := Open(f.Context(), f.path)
	if err != nil {
		f.Fatal(err)
	}
	f.l = l
}

func (f *fieldFixture) close() {
	if err := f.l.Close(); err != nil {
		f.Error(err)
	}
}

func (f *fieldFixture) push(at int64, c Claim) int64 {
	f.Helper()
	ctx := f.Context()
	if f.native {
		if err := f.l.RecordCodexLimit(ctx, f.account, at, c); err != nil {
			f.Fatal(err)
		}
		return 0
	}
	id, err := f.l.Start(ctx, Start{Account: f.account, StartedAt: at - 1})
	if err != nil {
		f.Fatal(err)
	}
	if err := f.l.Finish(
		ctx,
		id,
		Finish{CompletedAt: at, ResolvedModel: carrierModel, Claims: []Claim{c}},
	); err != nil {
		f.Fatal(err)
	}
	// Even ignored updates and partial observations must retain exactly the fields sent.
	want := storedClaim{Claim: c.Name, Status: c.Status}
	if c.Utilization != nil {
		want.Utilization = nullFloat(*c.Utilization)
	}
	if c.Reset != nil {
		want.ResetAt = nullInt(*c.Reset)
	}
	if got := readClaims(f.T, f.l.db, id); !slices.Equal(got, []storedClaim{want}) {
		f.Fatalf("request %d claims=%+v want %+v", id, got, want)
	}
	return id
}

func (f *fieldFixture) check(label string, c Claim, observed, order, source int64, dropped bool) {
	f.Helper()
	f.close()
	f.open()
	want := Reading{Account: f.account, Claim: c.Name, Utilization: c.Utilization, Reset: c.Reset,
		Status: c.Status, Observed: observed, Dropped: dropped}
	var raw Reading
	var updated, id int64
	err := f.l.db.QueryRowContext(f.Context(), `SELECT account, claim, utilization, reset_at, status, observed_at,
		dropped, updated_at, request_id FROM limit_readings WHERE account = ? AND claim = ?`, f.account, c.Name).
		Scan(&raw.Account, &raw.Claim, &raw.Utilization, &raw.Reset, &raw.Status, &raw.Observed, &raw.Dropped, &updated, &id)
	if err != nil {
		f.Fatal(err)
	}
	var value, reset any
	if raw.Utilization != nil {
		value = *raw.Utilization
	}
	if raw.Reset != nil {
		reset = *raw.Reset
	}
	f.trace += fmt.Sprintf("\n%s: %v %q %v %d/%d %d %t", label,
		value, raw.Status, reset, raw.Observed, updated, id, raw.Dropped)
	if !reflect.DeepEqual(raw, want) || updated != order || id != source {
		f.Fatalf("want %+v order=%d request=%d", want, order, source)
	}
	rows, err := NewReader(f.path).Readings(f.Context())
	if err != nil || !slices.ContainsFunc(rows, func(r Reading) bool { return reflect.DeepEqual(r, want) }) {
		f.Fatalf("Reader.Readings after reopen=%+v err=%v want %+v", rows, err, want)
	}
}

func TestUsageRetentionFields(t *testing.T) {
	t.Log("Reopened rows: value status reset observed/order request dropped")
	for _, writer := range []string{"Finish", "RecordCodexLimit"} {
		t.Run(writer, func(t *testing.T) {
			for _, tc := range []struct {
				name string
				run  func(*fieldFixture)
			}{
				{"10:00 value, 10:05 rejection, reopen, late 10:03 allowance and recovery", fieldOrder},
				{"same second complements and conflicts", fieldTies},
				{"known reset, rollover and stale period", fieldRollover},
				{"before, equal and after expiry", fieldExpiry},
				{"unknown reset overage and withdrawal", fieldUnknown},
				{"ordered invalidation", fieldInvalidation},
				{"account and claim isolation", fieldIsolation},
				{"failed update rolls back", fieldRollback},
			} {
				t.Run(tc.name, func(t *testing.T) { tc.run(newFieldFixture(t, writer == "RecordCodexLimit")) })
			}
		})
	}
	t.Run("legacy omission and NULL watermark", func(t *testing.T) {
		f := newFieldFixture(t, false)
		c := claimOf(window, 0.21, boundary, "allowed")
		id := f.push(ten, c)
		root, err := fs.Sub(MigrationFS, "migrations")
		if err != nil {
			t.Fatal(err)
		}
		provider, err := goose.NewProvider(goose.DialectSQLite3, f.l.db, root)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = provider.DownTo(t.Context(), 5); err != nil {
			t.Fatal(err)
		}
		if _, err = f.l.db.ExecContext(t.Context(), `UPDATE limit_readings SET dropped=1`); err != nil {
			t.Fatal(err)
		}
		f.close()
		got, err := NewReader(f.path).Readings(t.Context())
		if err != nil || len(got) != 1 || got[0].Dropped || got[0].Observed != ten {
			t.Fatalf("read-only v5 recovery: %+v, %v", got, err)
		}
		f.open()
		f.push(ten-1, claimOf(window, 0.6, boundary, "allowed"))
		f.push(ten+1, Claim{Name: window, Status: "rejected"})
		c.Status = "rejected"
		f.check("intact source retained", c, ten, ten+1, id, false)
	})
}

func fieldOrder(f *fieldFixture) {
	f.push(ten+1, Claim{Name: window})
	if countRows(f.T, f.l.db, `SELECT count(*) FROM limit_readings`) != 0 {
		f.Fatal("empty input established a reading")
	}
	c := claimOf(window, 0.21, boundary, "allowed")
	id := f.push(ten, c)
	f.push(ten+300, Claim{Name: window, Status: "rejected"})
	c.Status = "rejected"
	f.check("10:05 rejection retains 10:00 21%", c, ten, ten+300, id, false)
	f.push(ten+180, claimOf(window, 0.5, boundary, "allowed"))
	f.push(ten+300, claimOf(window, 0, boundary, "allowed"))
	f.push(ten+300, claimOf(window, 0, boundary+60, "allowed"))
	f.check("10:03 and tied replays refused", c, ten, ten+300, id, false)
	f.push(ten+500, Claim{Name: window})
	f.push(ten+500, Claim{Name: window, Utilization: new(-1.0), Status: " ", Reset: new(int64(-1))})
	f.check("empty and malformed do not order", c, ten, ten+300, id, false)
	id = f.push(ten+360, Claim{Name: window, Utilization: new(0.0), Status: "allowed"})
	f.check("10:06 recovery", claimOf(window, 0, boundary, "allowed"), ten+360, ten+360, id, false)
}

func fieldTies(f *fieldFixture) {
	f.push(ten, Claim{Name: window, Reset: new(boundary)})
	id := f.push(ten, Claim{Name: window, Utilization: new(0.3)})
	f.push(ten, Claim{Name: window, Status: "allowed"})
	f.check("complementary fields", claimOf(window, 0.3, boundary, "allowed"), ten, ten, id, false)
	f.push(ten, Claim{Name: window, Status: "rejected"})
	f.push(ten, claimOf(window, 0.1, boundary, "allowed"))
	f.check("rejection wins", claimOf(window, 0.3, boundary, "rejected"), ten, ten, id, false)
	f.push(ten+1, Claim{Name: window, Status: "rejected"})
	id = f.push(ten+1, Claim{Name: window, Utilization: new(0.8)})
	f.check("first value this second", claimOf(window, 0.8, boundary, "rejected"), ten+1, ten+1, id, false)
	extension := Claim{Name: window, Reset: new(boundary + 60), Status: "rejected"}
	id = f.push(ten+1, extension)
	f.push(ten+1, claimOf(window, 0.8, boundary, "rejected"))
	f.push(ten+1, Claim{Name: window, Reset: new(boundary + 120)})
	f.check("later rejection, no borrowed value", extension, ten+1, ten+1, id, false)
}

func fieldRollover(f *fieldFixture) {
	c := claimOf(window, 0.4, boundary, "rejected")
	id := f.push(ten, c)
	f.push(ten+1, Claim{Name: window, Reset: new(boundary)})
	f.check("same reset", c, ten, ten+1, id, false)
	c = Claim{Name: window, Reset: new(boundary + 600)}
	id = f.push(ten+2, c)
	f.push(ten+3, claimOf(window, 0.1, boundary, "allowed"))
	f.check("new boundary only, earlier period refused", c, ten+2, ten+2, id, false)
	id = f.push(ten+4, Claim{Name: window, Status: "rejected"})
	c.Status = "rejected"
	f.check("status has its own observation", c, ten+4, ten+4, id, false)
}

func fieldExpiry(f *fieldFixture) {
	f.push(ten, claimOf(window, 0.21, boundary, "rejected"))
	id := f.push(boundary-1, Claim{Name: window, Utilization: new(0.7)})
	f.check("one second left", claimOf(window, 0.7, boundary, "rejected"), boundary-1, boundary-1, id, false)
	c := Claim{Name: window, Status: "allowed"}
	id = f.push(boundary, c)
	f.push(boundary, claimOf(window, 0.7, boundary, "rejected"))
	f.push(boundary+1, claimOf(window, 0.7, boundary, "rejected"))
	f.check("at equality: no prior value or reset", c, boundary, boundary, id, false)
	f.push(boundary+2, claimOf(window, 1, boundary+10, "rejected"))
	c = Claim{Name: window, Utilization: new(0.2)}
	id = f.push(boundary+11, c)
	f.check("after expiry: no prior status", c, boundary+11, boundary+11, id, false)
}

func fieldUnknown(f *fieldFixture) {
	c := Claim{Name: "overage", Status: "allowed"}
	id := f.push(ten, c)
	f.push(ten+90, Claim{Name: c.Name, Reset: new(boundary)})
	f.check("age 90s, no inferred capacity", c, ten, ten, id, false)
	c.Status = "rejected"
	id = f.push(ten+60, c)
	f.check("new status time", c, ten+60, ten+60, id, false)
	c.Utilization = new(0.4)
	id = f.push(ten+100, c)
	f.push(ten+110, Claim{Name: c.Name, Reset: new(boundary)})
	f.check("undated value stays undated", c, ten+100, ten+100, id, false)
	withdrawal := Claim{Name: c.Name, Status: "withdrawn"}
	id = f.push(ten+120, withdrawal)
	f.push(ten+120, c)
	f.check("withdrawn, not rejected", withdrawal, ten+120, ten+120, id, false)
	id = f.push(ten+130, Claim{Name: c.Name, Status: "allowed"})
	f.check("no resurrection", Claim{Name: c.Name, Status: "allowed"}, ten+130, ten+130, id, false)
}

func fieldInvalidation(f *fieldFixture) {
	id := f.push(ten, claimOf(window, 0.21, boundary, "allowed"))
	// A later, independently ordered invalidation even though all gateway source fields still match.
	_, err := f.l.db.ExecContext(f.Context(), `UPDATE limit_readings SET dropped=1, updated_at=?`, ten+20)
	if err != nil {
		f.Fatal(err)
	}
	for _, at := range []int64{ten + 19, ten + 20} {
		f.push(at, claimOf(window, 0, boundary, "allowed"))
	}
	f.push(ten+21, Claim{Name: window, Reset: new(boundary)})
	f.check("invalid evidence stays dropped", claimOf(window, 0.21, boundary, "allowed"), ten, ten+20, id, true)
	c := Claim{Name: window, Status: "allowed"}
	id = f.push(ten+22, c)
	f.check("new evidence only", c, ten+22, ten+22, id, false)
}

func fieldIsolation(f *fieldFixture) {
	ctx := f.Context()
	c := claimOf(window, 0.21, boundary, "allowed")
	id := f.push(ten, c)
	f.push(ten+1, Claim{Name: window, Status: "rejected"})
	c.Status = "rejected"
	account := f.account
	f.account += "-other"
	other := Claim{Name: window, Status: "allowed"}
	second := f.push(ten+2, other)
	f.check("other account", other, ten+2, ten+2, second, false)
	f.account = account
	other.Name = "5h"
	second = f.push(ten+3, other)
	f.check("other claim", other, ten+3, ten+3, second, false)
	if f.native {
		if countRows(f.T, f.l.db, `SELECT count(*) FROM requests`) != 0 ||
			countRows(f.T, f.l.db, `SELECT count(*) FROM limit_claim_models`) != 0 {
			f.Fatal("native pushes invented requests or carriers")
		}
		err := f.l.RecordCodex(
			ctx,
			Start{Account: account, StartedAt: ten + 4},
			session.Usage{ThreadID: "invented", InputTokens: 18},
		)
		if err != nil || countRows(f.T, f.l.db, `SELECT count(*) FROM requests WHERE input_tokens=18`) != 1 {
			f.Fatalf("token-only request: %v", err)
		}
	}
	f.check("original key and order independent", c, ten, ten+1, id, false)
}

func fieldRollback(f *fieldFixture) {
	ctx := f.Context()
	c := claimOf(window, 0.21, boundary, "allowed")
	id := f.push(ten, c)
	_, err := f.l.db.ExecContext(ctx, `CREATE TRIGGER refuse_merge AFTER UPDATE ON limit_readings
		BEGIN SELECT RAISE(FAIL, 'merge failed'); END`)
	if err != nil {
		f.Fatal(err)
	}
	update := Claim{Name: window, Status: "rejected"}
	if f.native {
		err = f.l.RecordCodexLimit(ctx, f.account, ten+1, update)
	} else {
		req, startErr := f.l.Start(ctx, Start{Account: f.account, StartedAt: ten})
		if startErr != nil {
			f.Fatal(startErr)
		}
		err = f.l.Finish(
			ctx,
			req,
			Finish{CompletedAt: ten + 1, Claims: []Claim{{Name: "5h", Status: "allowed"}, update}},
		)
		if readRequest(f.T, f.l.db, req).CompletedAt.Valid || len(readClaims(f.T, f.l.db, req)) != 0 ||
			countRows(f.T, f.l.db, `SELECT count(*) FROM limit_readings`) != 1 ||
			countRows(f.T, f.l.db, `SELECT count(*) FROM limit_claim_models`) != 1 {
			f.Fatal("failed merge leaked request completion, history or sibling claim")
		}
	}
	if err == nil {
		f.Fatal("ignored merge failure")
	}
	f.check("rollback", c, ten, ten, id, false)
}
