package store

import (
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
