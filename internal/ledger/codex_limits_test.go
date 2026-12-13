package ledger

import (
	"path/filepath"
	"testing"
)

func TestCodexUsageAccountsAndWindows(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.db")
	writer, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	first, second := CodexAccount("example-a"), CodexAccount("example-b")
	if first != "codex-native:example-a" || second != "codex-native:example-b" {
		t.Errorf("native accounts = %q, %q", first, second)
	}
	owners := AccountMap{Billed: map[string]string{first: "gateway-login"}}
	if account := owners.Of(first, first); account != first || account == "" {
		t.Errorf("native account remapped as %q", account)
	}
	if account := owners.Of(first, "other"); account != "gateway-login" {
		t.Errorf("gateway account remapped as %q", account)
	}
	primary := Claim{Name: "codex-primary-300m", Utilization: new(0.4), Reset: new(int64(300))}
	secondary := Claim{Name: "codex-secondary-10080m", Utilization: new(1.0), Status: "rejected"}
	for _, update := range []struct {
		account  string
		observed int64
		claim    Claim
	}{
		{first, 201, primary}, {first, 201, secondary},
		{second, 202, primary}, {first, 199, Claim{Name: primary.Name, Utilization: new(0.2)}},
	} {
		if err = writer.RecordCodexLimit(ctx, update.account, update.observed, update.claim); err != nil {
			t.Fatal(err)
		}
	}
	readings, err := NewReader(path).Readings(ctx)
	if err != nil || len(readings) != 3 {
		t.Fatalf("native windows = %+v, %v; want both slots for first host and primary for second", readings, err)
	}
	if got := readings[0]; got.Account != first || got.Claim != primary.Name || got.Utilization == nil ||
		*got.Utilization != 0.4 || got.Reset == nil || *got.Reset != 300 || got.Observed != 201 || got.Dropped {
		t.Errorf("first primary = %+v", got)
	}
	if got := readings[1]; got.Account != first || got.Claim != secondary.Name || got.Reset != nil ||
		got.Status != "rejected" || got.Observed != 201 || got.Dropped {
		t.Errorf("first secondary = %+v", got)
	}
	if got := readings[2]; got.Account != second || got.Claim != primary.Name || got.Observed != 202 {
		t.Errorf("second primary = %+v", got)
	}
	if got := countRows(t, writer.db, `SELECT COUNT(*) FROM requests`); got != 0 {
		t.Errorf("quota pushes created %d phantom requests", got)
	}
}
