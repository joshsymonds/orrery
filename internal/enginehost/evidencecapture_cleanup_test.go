package enginehost

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// TestEvidenceCaptureCleanupFailureKeepsTheCapture runs the capture on a host whose holder clean-up fails. The capture
// keeps its exit and its log, with no not-captured reason, so its run is judged on what it kept, and the failed
// clean-up is logged.
func TestEvidenceCaptureCleanupFailureKeepsTheCapture(t *testing.T) {
	t.Parallel()
	repo, head := evidenceCaptureRepo(t)
	c := evidenceCaptureFor(t, &fakeGatePools{})
	c.host = clearFailingHost{Host: c.host}
	var logs bytes.Buffer
	c.logger = slog.New(slog.NewTextHandler(&logs, nil))

	got, err := c.run(t.Context(), repo, head, "unclean", evidenceCaptureItem("small.txt"), nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got.NotCaptured != "" || got.Exit != 3 || got.LogHash == "" {
		t.Fatalf("capture = %+v, want exit 3, its log kept, and no not-captured reason", got)
	}
	if text := logs.String(); !strings.Contains(text, "evidence capture cleanup failed") ||
		!strings.Contains(text, errClearRefused.Error()) {
		t.Fatalf("logs = %q, want the failed clean-up logged with its error", text)
	}
}
