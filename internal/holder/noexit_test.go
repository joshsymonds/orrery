package holder

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// endedLink is a Link whose holder has ended with no exit record. Its Done is closed, and its Dial fails.
type endedLink struct {
	done <-chan struct{}
}

// Dial fails, since the holder has ended.
func (endedLink) Dial(context.Context) (net.Conn, error) {
	return nil, ErrGone
}

// Done returns the closed channel of an ended holder.
func (l endedLink) Done() <-chan struct{} {
	return l.done
}

// Exit reports that the holder wrote no exit record.
func (endedLink) Exit() (Exit, bool) {
	return Exit{}, false
}

// TestNoExitRecordInterruptsGone has a holder end with no exit record in its directory. Gone.Wait returns a
// NoExitRecordError that names the directory and is not a host's loss.
func TestNoExitRecordInterruptsGone(t *testing.T) {
	t.Parallel()

	dir := goneHolder(t, spoolBytes(0, goneOutLen), "")
	if err := os.Remove(filepath.Join(dir, ExitName)); err != nil {
		t.Fatalf("remove the exit record: %v", err)
	}
	err := openGone(t, dir, 0).Wait()
	var noExit *NoExitRecordError
	if !errors.Is(err, ErrNoExitRecord) || !errors.As(err, &noExit) {
		t.Fatalf("Wait of a holder with no exit record = %v, want a NoExitRecordError matching ErrNoExitRecord", err)
	}
	record := filepath.Join(dir, ExitName)
	if noExit.Where != record || noExit.Host != "" {
		t.Fatalf("NoExitRecordError = %+v, want Where %q with no host", *noExit, record)
	}
}

// TestNoExitRecordInterruptsLinkedHolder has a link whose holder ended with no exit record. Its Wait returns a
// NoExitRecordError that names no host.
func TestNoExitRecordInterruptsLinkedHolder(t *testing.T) {
	t.Parallel()

	closed := make(chan struct{})
	close(closed)
	err := linkedHolder{link: endedLink{done: closed}}.Wait()
	var noExit *NoExitRecordError
	if !errors.Is(err, ErrNoExitRecord) || !errors.As(err, &noExit) {
		t.Fatalf("Wait of a link with no exit record = %v, want a NoExitRecordError", err)
	}
	if noExit.Host != "" {
		t.Fatalf("NoExitRecordError = %+v, want no host", *noExit)
	}
}
