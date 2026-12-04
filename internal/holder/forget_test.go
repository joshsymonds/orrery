package holder

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// fakeStdinName is the file the fake child appends every stdin line to, byte for byte, as it reads it.
const fakeStdinName = "fakeclaude.stdin"

// sendAckSettled sends an ack of consumed and replayFrom that also settles the write ids.
func (c *client) sendAckSettled(consumed, replayFrom int64, ids ...string) {
	c.t.Helper()
	c.send(Frame{Type: TypeAck, Consumed: consumed, ReplayFrom: replayFrom, Settled: ids})
}

// TestStdinWriteOnceHolderForgetsSettled checks that a holder forgets the write ids its controller settles. After 200
// writes, each acked as settled, an attach reports no written ids. A write under an id that is not settled, sent again,
// is answered as a duplicate, and the child's stdin receives that write once.
func TestStdinWriteOnceHolderForgetsSettled(t *testing.T) {
	t.Parallel()

	const settledWrites = 200
	cfg := newHolderConfig(t)
	run := startHolder(t.Context(), t, cfg)
	sock := socketOf(t, cfg.Dir)

	first := dialHolder(t, run, sock)
	first.hello(WireVersion)
	first.attachAt(0)
	var seen streamSeen
	for i := range settledWrites {
		id := "s" + strconv.Itoa(i)
		first.sendWrite(id, userLine("hello"))
		first.readUntil(&seen, func() bool { return seen.answered(id, false) })
		// The controller has read all the output so far, and settles the write in the same ack. The replay-from stays at
		// 0, so a later attach still reaches the whole spool.
		first.sendAckSettled(int64(len(seen.out)), 0, id)
	}
	first.detach()

	second := dialHolder(t, run, sock)
	second.hello(WireVersion)
	if got := second.attachAt(0).Written; len(got) != 0 {
		t.Fatalf("attached written = %q after %d settled writes, want none", got, settledWrites)
	}

	var got streamSeen
	second.sendWrite("u", userLine("hello"))
	second.readUntil(&got, func() bool { return got.answered("u", false) })
	second.sendWrite("u", userLine("again"))
	second.readUntil(&got, func() bool { return got.answered("u", true) })
	// The child reads its stdin in order and ends on DIE, so once its exit is seen every line written before DIE has
	// reached its stdin. A duplicate that reached the child would add its line to the count below.
	second.sendWrite("d1", userLine("DIE"))
	second.readUntil(&got, func() bool { return got.exit != nil })
	if err := run.wait(t); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}

	// The settled writes and the unsettled one each reached the child once, and then DIE. The duplicate's line is not
	// among them.
	want := append(bytes.Repeat(userLine("hello"), settledWrites+1), userLine("DIE")...)
	raw, err := os.ReadFile(filepath.Join(cfg.Child.Dir, fakeStdinName))
	if err != nil {
		t.Fatalf("read the child's stdin: %v", err)
	}
	if !bytes.Equal(raw, want) {
		t.Fatalf(
			"child's stdin is %d bytes, want %d: %d writes once each, then DIE",
			len(raw),
			len(want),
			settledWrites+1,
		)
	}
}
