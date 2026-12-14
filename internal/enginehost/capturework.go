package enginehost

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/fleet"

	"github.com/joshsymonds/orrery/internal/redact"
	"github.com/joshsymonds/orrery/internal/store"
)

// captureKindName is the kind of the pending work a capture is, which store.AddCapture begins under the step that asks for it.
const captureKindName = "capture"

// captureEndKind is the kind of the caller event that tells a step its capture ended.
const captureEndKind = "capture_end"

// captureBlockLines is how many of the newest lines of each log the block that tells a step of a capture's end shows.
const captureBlockLines = 200

// CaptureEndStore is the store a capture's end is read from. *store.Store satisfies it.
type CaptureEndStore interface {
	Capture(ctx context.Context, id string) (store.Capture, error)
}

// CaptureWorkKind returns the WorkKind of a capture, named as store.AddCapture names the capture's pending work. Its work is
// the id of a capture, and its EndBlock is the capture_end block of that capture (see captureEndBlock). The logs the block
// shows are read from the blobs under stateDir, where the capture runner keeps them (see captureBlobsDir).
func CaptureWorkKind(captures CaptureEndStore, stateDir string) WorkKind {
	blobs := evidenceBlobs{dir: captureBlobsDir(stateDir)}
	return WorkKind{
		Name: captureKindName,
		EndBlock: func(ctx context.Context, work store.PendingWork) (string, error) {
			capture, err := captures.Capture(ctx, work.Work)
			if err != nil {
				return "", fmt.Errorf("read capture %s: %w", work.Work, err)
			}
			var feedback string
			if signals, ok := captures.(estimateLedger); ok && work.Session == capture.Step {
				_, pair, readErr := signals.LastAttempt(ctx, captureEventPrefix+capture.ID)
				if readErr != nil {
					return "", fmt.Errorf("capture feedback: %w", readErr)
				}
				// An unestimated capture with no readings has nothing to compare.
				if pair.GetProvenance().GetSession() == capture.Step &&
					(pair.GetSubmitted() != nil || pair.GetActual() != nil) {
					feedback = fleet.PairText(pair) + "\n"
				}
			}
			return captureEndBlock(blobs, capture, feedback)
		},
	}
}

// captureBlobsDir returns the directory under stateDir that holds the blobs of the captures' logs and kept files.
func captureBlobsDir(stateDir string) string {
	return filepath.Join(stateDir, "evidence", "blobs")
}

// captureEndBlock returns the block that tells the step of capture its capture ended: the text of the end (see captureEndText)
// as the body of a capture_end event whose id is the capture's event.
func captureEndBlock(blobs evidenceBlobs, capture store.Capture, feedback string) (string, error) {
	text, err := captureEndText(blobs, capture)
	if err != nil {
		return "", err
	}
	return store.CallerEventBlock(captureEndKind, captureEventPrefix+capture.ID, nil, feedback+text), nil
}

// captureEndText returns the text that tells the step of capture its capture ended: the capture's id, its exit, whether it
// timed out, why it captured nothing, the newest captureBlockLines of each log, and the state of each file it named.
func captureEndText(blobs evidenceBlobs, capture store.Capture) (string, error) {
	stdout, err := captureLogLines(blobs, capture.LogHash)
	if err != nil {
		return "", fmt.Errorf("stdout of capture %s: %w", capture.ID, err)
	}
	stderr, err := captureLogLines(blobs, capture.StderrHash)
	if err != nil {
		return "", fmt.Errorf("stderr of capture %s: %w", capture.ID, err)
	}
	reason := capture.NotCaptured
	if reason == "" {
		reason = epicReasonNone
	}
	lines := []string{
		"Evidence capture " + capture.ID + " ended.",
		fmt.Sprintf("exit: %d", capture.Exit),
		fmt.Sprintf("timed out: %t", capture.TimedOut),
		"not captured: " + reason,
		fmt.Sprintf("stdout, last %d lines:", captureBlockLines),
		stdout,
		fmt.Sprintf("stderr, last %d lines:", captureBlockLines),
		stderr,
		"files:",
	}
	for _, artifact := range capture.Artifacts {
		lines = append(lines, artifact.Path+": "+artifact.State)
	}
	return strings.Join(lines, "\n"), nil
}

// captureLogLines returns the newest captureBlockLines lines of the log stored under hash, redacted as an evidence run's log is
// read: a log at least as long as the capture tail was cut at its start, so its first line is dropped. An empty hash is an
// empty log.
func captureLogLines(blobs evidenceBlobs, hash string) (string, error) {
	if hash == "" {
		return "", nil
	}
	raw, err := blobs.read(hash + ".log")
	if err != nil {
		return "", err
	}
	redacted := redact.Text(string(raw))
	if len(raw) >= evidenceCaptureLogTail {
		redacted = redact.CutTail(string(raw))
	}
	return lastLines(redacted, captureBlockLines), nil
}

// lastLines returns the newest n lines of text, without its final newline. Text of n lines or fewer is returned whole.
func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
