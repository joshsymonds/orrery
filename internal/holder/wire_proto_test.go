package holder

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"

	holderv1 "github.com/joshsymonds/orrery/internal/gen/orrery/holder/v1"
)

// rawMessage reads one length-framed frame from raw and decodes it as an orrery.holder.v1 Frame, without FrameReader, so
// the check is of the bytes a holder sends.
func rawMessage(t *testing.T, raw *bufio.Reader) *holderv1.Frame {
	t.Helper()
	size, err := binary.ReadUvarint(raw)
	if err != nil {
		t.Fatalf("read a frame's length: %v", err)
	}
	body := make([]byte, size)
	if _, err = io.ReadFull(raw, body); err != nil {
		t.Fatalf("read a frame of %d bytes: %v", size, err)
	}
	var msg holderv1.Frame
	if err = proto.Unmarshal(body, &msg); err != nil {
		t.Fatalf("decode a frame as holder/v1: %v", err)
	}
	return &msg
}

// frameKind names the frame type that msg carries, from the one message it holds, or "" when it holds none.
func frameKind(msg *holderv1.Frame) string {
	switch msg.GetFrame().(type) {
	case *holderv1.Frame_Hello:
		return TypeHello
	case *holderv1.Frame_Stop:
		return TypeStop
	case *holderv1.Frame_Stopped:
		return TypeStopped
	case *holderv1.Frame_Attach:
		return TypeAttach
	case *holderv1.Frame_Attached:
		return TypeAttached
	case *holderv1.Frame_Out:
		return TypeOut
	case *holderv1.Frame_Ack:
		return TypeAck
	case *holderv1.Frame_Write:
		return TypeWrite
	case *holderv1.Frame_Written:
		return TypeWritten
	case *holderv1.Frame_Exit:
		return TypeExit
	case *holderv1.Frame_Error:
		return TypeError
	}
	return ""
}

// readUntil reads raw frames until every kind in want has arrived, and returns the kinds read, in order. A frame that is
// not a holder/v1 message of a known kind fails the test.
func readUntil(t *testing.T, raw *bufio.Reader, want ...string) []string {
	t.Helper()
	pending := make(map[string]bool, len(want))
	for _, kind := range want {
		pending[kind] = true
	}
	var got []string
	for len(pending) > 0 {
		kind := frameKind(rawMessage(t, raw))
		if kind == "" {
			t.Fatalf("a frame of no known kind arrived after %q", got)
		}
		got = append(got, kind)
		delete(pending, kind)
	}
	return got
}

// readProtoRecord reads the record at path and decodes it into msg. It fails the test when the file cannot be read or
// decoded.
func readProtoRecord(t *testing.T, path string, msg proto.Message) {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err = proto.Unmarshal(data, msg); err != nil {
		t.Fatalf("decode %s as holder/v1: %v", path, err)
	}
}

// requireHolderWire fails unless err is ErrUnattachable carrying a *VersionError that names holder and this build.
func requireHolderWire(t *testing.T, err error, holder int) {
	t.Helper()
	if !errors.Is(err, ErrUnattachable) {
		t.Fatalf("error = %v, want ErrUnattachable", err)
	}
	versionErr := requireVersionError(t, err)
	if versionErr.Holder != holder || versionErr.Controller != WireVersion {
		t.Fatalf("VersionError = %+v, want holder %d and controller %d", *versionErr, holder, WireVersion)
	}
}

// everyKindFrames returns one frame of each type, each carrying the fields its type has.
func everyKindFrames() []Frame {
	data := []byte{0x00, 0xff, 'a', '\n', 0x7f}
	return []Frame{
		{Type: TypeHello, Version: WireVersion, Session: "s"},
		{Type: TypeStop},
		{Type: TypeStopped},
		{Type: TypeAttach, ReplayFrom: 1 << 40},
		{Type: TypeAttached, ReplayFrom: 1, Consumed: 2, Start: 3, End: 4, Written: []string{"w"}},
		{Type: TypeOut, Offset: 9, Data: data},
		{Type: TypeAck, Consumed: 5, ReplayFrom: 6},
		{Type: TypeWrite, ID: "w", Data: data},
		{Type: TypeWritten, ID: "w", Duplicate: true},
		{Type: TypeExit, Exit: &Exit{Reason: ReasonExited, Code: 1, Stderr: "tail"}},
		{Type: TypeError, ID: "w", Message: "refused"},
	}
}

// TestHolderWireProtobufFrames checks the frames of the holder's socket: every frame type is written as a length-framed
// orrery.holder.v1 message, the frames a real holder sends decode as such, and a frame past MaxFrameBytes is refused.
func TestHolderWireProtobufFrames(t *testing.T) {
	t.Parallel()

	t.Run("every type is a length-framed holder/v1 message", func(t *testing.T) {
		t.Parallel()

		for _, frame := range everyKindFrames() {
			var buf bytes.Buffer
			if err := WriteFrame(&buf, frame); err != nil {
				t.Fatalf("WriteFrame(%s) error = %v", frame.Type, err)
			}
			if kind := frameKind(rawMessage(t, bufio.NewReader(&buf))); kind != frame.Type {
				t.Errorf("frame of type %s decodes as %q", frame.Type, kind)
			}
		}
	})

	t.Run("a real holder sends holder/v1 frames of every kind it sends", func(t *testing.T) {
		t.Parallel()

		cfg := newHolderConfig(t)
		cfg.Child = ChildConfig{Path: shPath(t), Args: []string{"-c", "cat"}, Dir: t.TempDir()}
		run := startHolder(t.Context(), t, cfg)
		sock := socketOf(t, cfg.Dir)

		// A controller hellos, attaches, writes a line the child echoes, and stops. Its stream carries written, out, exit
		// and stopped.
		first := dialHolder(t, run, sock)
		raw := bufio.NewReader(first.conn)
		kinds := make([]string, 0, 8)
		send := func(frame Frame) {
			t.Helper()
			if err := WriteFrame(first.conn, frame); err != nil {
				t.Fatalf("send %s: %v", frame.Type, err)
			}
		}
		send(Frame{Type: TypeHello, Version: WireVersion})
		kinds = append(kinds, readUntil(t, raw, TypeHello)...)
		send(Frame{Type: TypeAttach})
		kinds = append(kinds, readUntil(t, raw, TypeAttached)...)
		send(Frame{Type: TypeWrite, ID: "w1", Data: []byte("hi\n")})
		kinds = append(kinds, readUntil(t, raw, TypeWritten, TypeOut)...)

		// A second controller sends a frame the holder never receives, so it answers with error and closes. The holder
		// still runs, since the first controller has not stopped it yet.
		second := dialHolder(t, run, sock)
		secondRaw := bufio.NewReader(second.conn)
		if err := WriteFrame(second.conn, Frame{Type: TypeHello, Version: WireVersion}); err != nil {
			t.Fatalf("send hello: %v", err)
		}
		readUntil(t, secondRaw, TypeHello)
		if err := WriteFrame(second.conn, Frame{Type: unknownFrameType}); err != nil {
			t.Fatalf("send %s: %v", unknownFrameType, err)
		}
		kinds = append(kinds, readUntil(t, secondRaw, TypeError)...)

		send(Frame{Type: TypeStop})
		kinds = append(kinds, readUntil(t, raw, TypeExit, TypeStopped)...)

		for _, want := range []string{TypeHello, TypeAttached, TypeWritten, TypeOut, TypeExit, TypeStopped, TypeError} {
			if !containsKind(kinds, want) {
				t.Errorf("the holder sent no %s frame; it sent %q", want, kinds)
			}
		}
	})

	t.Run("a frame past MaxFrameBytes is refused", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		err := WriteFrame(&buf, messageFrame(t, MaxFrameBytes+1))
		if !errors.Is(err, ErrFrameTooLong) {
			t.Fatalf("WriteFrame(frame past MaxFrameBytes) error = %v, want ErrFrameTooLong", err)
		}
		if buf.Len() != 0 {
			t.Fatalf("WriteFrame(frame past MaxFrameBytes) wrote %d bytes", buf.Len())
		}
	})
}

// containsKind reports whether kinds holds want.
func containsKind(kinds []string, want string) bool {
	for _, kind := range kinds {
		if kind == want {
			return true
		}
	}
	return false
}

// TestHolderWireProtobufRecords checks the records a holder writes: the exit file parses as holder/v1 Exit, and the pids
// file as holder/v1 Pids.
func TestHolderWireProtobufRecords(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	run := startHolder(t.Context(), t, cfg)
	conn := dialHolder(t, run, socketOf(t, cfg.Dir))
	conn.hello(WireVersion)
	conn.send(Frame{Type: TypeStop})
	if got := conn.read(); got.Type != TypeStopped {
		t.Fatalf("answer to stop = %+v, want stopped", got)
	}
	<-run.done
	if run.err != nil {
		t.Fatalf("Run error = %v", run.err)
	}

	var exit holderv1.Exit
	readProtoRecord(t, filepath.Join(cfg.Dir, ExitName), &exit)
	if exit.GetReason() != ReasonStopped {
		t.Errorf("exit record reason = %q, want %q", exit.GetReason(), ReasonStopped)
	}
	var pids holderv1.Pids
	readProtoRecord(t, filepath.Join(cfg.Dir, PidsName), &pids)
	if pids.GetHolder() != int64(os.Getpid()) || pids.GetChild() <= 0 {
		t.Errorf("pids record = %v, want the holder's pid %d and a child's", &pids, os.Getpid())
	}
}

// TestHolderWireProtobufVersion checks that a holder answers hello with WireVersion and writes it to its wire file.
func TestHolderWireProtobufVersion(t *testing.T) {
	t.Parallel()

	cfg := newHolderConfig(t)
	run := startHolder(t.Context(), t, cfg)
	conn := dialHolder(t, run, socketOf(t, cfg.Dir))
	if answer := conn.hello(WireVersion); answer.Version != WireVersion {
		t.Fatalf("hello answered version %d, want %d", answer.Version, WireVersion)
	}
	wire, err := os.ReadFile(filepath.Join(cfg.Dir, WireName))
	if err != nil {
		t.Fatalf("read the wire file: %v", err)
	}
	if string(wire) != strconv.Itoa(WireVersion) {
		t.Fatalf("wire file holds %q, want %d", wire, WireVersion)
	}
}

// endedHolderDir runs a holder to its end, then makes its directory the one an older holder leaves: no wire file, and a
// JSON exit record. It returns the directory.
func endedHolderDir(t *testing.T) string {
	t.Helper()
	cfg := newHolderConfig(t)
	run := startHolder(t.Context(), t, cfg)
	conn := dialHolder(t, run, socketOf(t, cfg.Dir))
	conn.hello(WireVersion)
	conn.send(Frame{Type: TypeStop})
	if got := conn.read(); got.Type != TypeStopped {
		t.Fatalf("answer to stop = %+v, want stopped", got)
	}
	<-run.done
	if run.err != nil {
		t.Fatalf("Run error = %v", run.err)
	}
	// A descriptor of the holder's lock that a fork copied may still hold the lock for a moment, which a reader's probe
	// would read as a live holder. The wait is for that copy to close, so the probe that follows sees the holder ended.
	awaitLockFree(t, cfg.Dir)
	if err := os.Remove(filepath.Join(cfg.Dir, WireName)); err != nil {
		t.Fatalf("remove the wire file: %v", err)
	}
	older := []byte(`{"reason":"exited","code":3,"stdoutEnd":0,"stdout":"","stderr":"older"}`)
	if err := os.WriteFile(filepath.Join(cfg.Dir, ExitName), older, wireFileMode); err != nil {
		t.Fatalf("write the JSON exit record: %v", err)
	}
	return cfg.Dir
}

// TestHolderWireProtobufOlderEnded checks that an ended directory with no wire file is cleared by the readers of an ended
// directory, and that its JSON exit record is never read.
func TestHolderWireProtobufOlderEnded(t *testing.T) {
	t.Parallel()

	t.Run("OpenGone", func(t *testing.T) {
		t.Parallel()

		dir := endedHolderDir(t)
		gone, err := OpenGone(dir, 0)
		if err != nil {
			t.Fatalf("OpenGone = %v, want a Gone with no exit record", err)
		}
		if _, found := gone.Exit(); found {
			t.Fatalf("OpenGone read an exit record from an older holder's directory")
		}
		requireDirGone(t, dir)
	})

	t.Run("Ended", func(t *testing.T) {
		t.Parallel()

		dir := endedHolderDir(t)
		_, found, err := Ended(t.Context(), dir)
		if err != nil {
			t.Fatalf("Ended = %v, want nil", err)
		}
		if found {
			t.Fatalf("Ended read an exit record from an older holder's directory")
		}
		requireDirGone(t, dir)
	})
}

// TestHolderWireProtobufOlderLive checks a live holder that looks like a version-1 holder: its pids record is the JSON a
// version-1 holder wrote, and its wire file is missing, or names 1. Reattach and Stop refuse it as ErrUnattachable with a
// *VersionError naming 1, and Stop stops it and its child by signal, though this build cannot decode its record. Clear then
// removes its directory.
func TestHolderWireProtobufOlderLive(t *testing.T) {
	t.Parallel()

	t.Run("no wire file", func(t *testing.T) {
		t.Parallel()

		requireOlderLiveStopped(t, func(dir string) error {
			return os.Remove(filepath.Join(dir, WireName))
		})
	})

	t.Run("wire file names 1", func(t *testing.T) {
		t.Parallel()

		requireOlderLiveStopped(t, func(dir string) error {
			return os.WriteFile(filepath.Join(dir, WireName), []byte("1"), wireFileMode)
		})
	})
}

// startLockProbe starts a process that opens the file at path and keeps it open, holding no lock on it, and returns the
// process once its open is done. The process is killed when the test ends.
func startLockProbe(t *testing.T, path string) procRef {
	t.Helper()
	cmd := exec.Command(shPath(t), "-c", `exec 9<"$0"; echo open; exec sleep 60`, path)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("pipe of the lock probe: %v", err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatalf("start the lock probe: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	// The probe echoes once its open is done, so the file is open when this returns.
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "open\n" {
		t.Fatalf("lock probe said %q, %v; want its open", line, err)
	}
	start, err := procStartTime(cmd.Process.Pid)
	if err != nil || start == "" {
		t.Fatalf("start of the lock probe %d = %q, %v", cmd.Process.Pid, start, err)
	}
	return procRef{pid: cmd.Process.Pid, start: start}
}

// requireOlderLiveStopped launches a live holder, then makes its directory the one a version-1 holder leaves: its pids
// record is replaced with the JSON record of a version-1 holder, and wire sets its wire file. It checks that Reattach
// refuses the holder, that Stop stops the holder and its child by signal, and that Clear removes the directory.
func requireOlderLiveStopped(t *testing.T, wire func(dir string) error) {
	t.Helper()

	p, dir := launchHolder(t, launchRoot(t), launchChild(t, "exec cat"))
	if err := p.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	pids, err := ReadPids(dir)
	if err != nil {
		t.Fatalf("ReadPids: %v", err)
	}
	record := fmt.Sprintf(`{"holder":%d,"holderStart":%q,"child":%d,"childStart":%q}`,
		pids.Holder, pids.HolderStart, pids.Child, pids.ChildStart)
	if err = os.WriteFile(filepath.Join(dir, PidsName), []byte(record), wireFileMode); err != nil {
		t.Fatalf("write the JSON pids record: %v", err)
	}
	if err = wire(dir); err != nil {
		t.Fatalf("set the wire file: %v", err)
	}
	probe := startLockProbe(t, filepath.Join(dir, LockName))

	_, _, err = Reattach(t.Context(), dir, 0, WireVersion)
	requireHolderWire(t, err, 1)
	if live, liveErr := Live(dir); liveErr != nil || !live {
		t.Fatalf("Reattach stopped the holder: live = %t, err = %v; want it still running", live, liveErr)
	}

	requireHolderWire(t, Stop(t.Context(), dir), 1)
	// The /proc checks below decide whether the holder and its child stopped. A lock probe does not, since another
	// process's descriptor on the lock file can briefly make it read as held.
	if running, runErr := Running(pids.Holder, pids.HolderStart); runErr != nil || running {
		t.Errorf("holder %d runs after Stop: running = %t, err = %v", pids.Holder, running, runErr)
	}
	if running, runErr := Running(pids.Child, pids.ChildStart); runErr != nil || running {
		t.Errorf("child %d runs after Stop: running = %t, err = %v", pids.Child, running, runErr)
	}
	// The probe has the lock file open but holds no lock, so it is not the holder, and Stop must not signal it.
	if running, runErr := Running(probe.pid, probe.start); runErr != nil || !running {
		t.Errorf("probe %d with the lock file open was signaled: running = %t, err = %v", probe.pid, running, runErr)
	}

	if err = Clear(t.Context(), dir); err != nil {
		t.Fatalf("Clear of an older holder's directory = %v, want nil", err)
	}
	requireDirGone(t, dir)
}
