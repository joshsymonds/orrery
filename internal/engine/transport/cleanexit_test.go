package transport

import (
	"errors"
	"io"
	"testing"
)

// TestCleanExitStopsTransport checks that a stdout closed between two lines ends the transport with ErrStdoutEnded, and
// that a stdout closed inside a line does not: that line was cut short, so the process did not end cleanly.
func TestCleanExitStopsTransport(t *testing.T) {
	t.Parallel()

	t.Run("clean end at a line boundary", func(t *testing.T) {
		t.Parallel()
		err := endStdoutAfter(t, rawControlLine+"\n")
		if !errors.Is(err, ErrStdoutEnded) {
			t.Fatalf("Done() error = %v, want ErrStdoutEnded", err)
		}
	})

	t.Run("end inside a line", func(t *testing.T) {
		t.Parallel()
		err := endStdoutAfter(t, rawControlLine+"\n"+rawNotJSONLine)
		if !errors.Is(err, ErrUnterminatedLine) {
			t.Fatalf("Done() error = %v, want ErrUnterminatedLine", err)
		}
		if errors.Is(err, ErrStdoutEnded) {
			t.Fatalf("Done() error = %v, want it not to match ErrStdoutEnded", err)
		}
	})
}

// endStdoutAfter writes data to the stdout of a raw-lines transport, closes that stdout, and returns the error the
// transport ends with once its lines are drained.
func endStdoutAfter(t *testing.T, data string) error {
	t.Helper()
	fake := newFakeProcess(t)
	transport := startTransport(t, fake, WithRawLines())
	if _, err := io.WriteString(fake.stdoutWriter, data); err != nil {
		t.Fatalf("write fake stdout: %v", err)
	}
	if err := fake.stdoutWriter.Close(); err != nil {
		t.Fatalf("close fake stdout: %v", err)
	}
	receiveAllUntilClosed(t, transport.Lines())
	return receive(t, transport.Done())
}
