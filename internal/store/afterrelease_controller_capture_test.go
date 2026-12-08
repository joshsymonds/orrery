package store

import (
	"reflect"
	"slices"
	"testing"
)

// TestAfterReleaseControllerCaptureHostRoundTrips stores a capture on the host "ctl" and one with no host, and reads both
// back: Capture and CapturesAt each return the host the capture was added with, "ctl" for the one that named it and ""
// for the one that did not, and RunningCaptures returns both the same way.
func TestAfterReleaseControllerCaptureHostRoundTrips(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openEpicStore(t)
	shareAddCapture(t, s, Capture{
		ID:      "cap-ctl",
		Epic:    shareEpicA,
		Step:    shareGathererA,
		Host:    "ctl",
		Commit:  shareCommit,
		Created: shareTime(100),
	})
	shareAddCapture(t, s, Capture{
		ID:      "cap-epic",
		Epic:    shareEpicA,
		Step:    shareGathererA,
		Commit:  shareCommit,
		Created: shareTime(200),
	})
	wantHost := map[string]string{"cap-ctl": "ctl", "cap-epic": ""}

	got, err := s.Capture(ctx, "cap-ctl")
	if err != nil {
		t.Fatalf("Capture cap-ctl: %v", err)
	}
	if got.Host != "ctl" {
		t.Errorf("Capture cap-ctl Host = %q, want %q", got.Host, "ctl")
	}
	got, err = s.Capture(ctx, "cap-epic")
	if err != nil {
		t.Fatalf("Capture cap-epic: %v", err)
	}
	if got.Host != "" {
		t.Errorf("Capture cap-epic Host = %q, want none", got.Host)
	}

	checkHosts := func(reader string, captures []Capture) {
		t.Helper()
		if len(captures) != len(wantHost) {
			t.Fatalf("%s returned %d captures, want %d", reader, len(captures), len(wantHost))
		}
		for _, c := range captures {
			want, ok := wantHost[c.ID]
			if !ok {
				t.Errorf("%s returned capture %s, which was not added", reader, c.ID)
				continue
			}
			if c.Host != want {
				t.Errorf("%s capture %s Host = %q, want %q", reader, c.ID, c.Host, want)
			}
		}
	}
	at, err := s.CapturesAt(ctx, shareRepo, shareCommit)
	if err != nil {
		t.Fatalf("CapturesAt: %v", err)
	}
	checkHosts("CapturesAt", at)

	running, err := s.RunningCaptures(ctx)
	if err != nil {
		t.Fatalf("RunningCaptures: %v", err)
	}
	checkHosts("RunningCaptures", running)
}

// TestAfterReleaseControllerCaptureHostMigration migrates a store at version 212, holding a capture row with no host, Up
// through 00213_evidence_capture_host.sql and Down again. Up gives the row host "", and after Down the row is as it was
// and the schema is the version 212 schema.
func TestAfterReleaseControllerCaptureHostMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, 212)
	if _, err := s.db.ExecContext(
		ctx,
		`INSERT INTO evidence_captures (id, epic, repository, step, role, runner,
		commit_sha, argv, files, limit_seconds, state, created) VALUES ('cap-before', 'orrery-host-epic', '/repo-host',
		'gate', 'gate', 'sh', 'abc1234', '[]', '[]', 60, 'ended', 1700000000)`,
	); err != nil {
		t.Fatalf("seed capture row: %v", err)
	}
	rowBefore := rowsOf(t, s.db.DB, "evidence_captures")
	schemaBefore := schemaLines(t, s.db.DB)

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00213: %v", err)
	}
	var host string
	if err := s.db.QueryRowContext(ctx, `SELECT host FROM evidence_captures WHERE id = 'cap-before'`).
		Scan(&host); err != nil {
		t.Fatalf("read host of cap-before after Up: %v", err)
	}
	if host != "" {
		t.Errorf("host of cap-before after Up = %q, want none", host)
	}

	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("Down of 00213: %v", err)
	}
	if got := rowsOf(t, s.db.DB, "evidence_captures"); !reflect.DeepEqual(got, rowBefore) {
		t.Errorf("evidence_captures after Up and Down = %v, want %v", got, rowBefore)
	}
	if got := schemaLines(t, s.db.DB); !slices.Equal(got, schemaBefore) {
		t.Errorf(
			"schema after Up and Down differs from version 212:\n%s",
			lineDiff(got, schemaBefore),
		)
	}
}
