package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

type clientCustody struct {
	notify  func()
	dir     string
	done    <-chan struct{}
	logger  *slog.Logger
	machine hostrelay.MachineMeasure
}

type clientEntry struct {
	Record       hostrelay.ClientRecord `json:"record"`
	Stopping     bool                   `json:"stopping"`
	Redeemed     bool                   `json:"redeemed"`
	Acknowledged bool                   `json:"acknowledged"`
}

func configureClientNode(
	ctx context.Context,
	fwd *hostrelay.ForwardConfig,
	state string,
	getenv func(string) string,
	logger *slog.Logger,
	machine hostrelay.MachineMeasure,
) error {
	config, _, err := nodeHostDirs(getenv)
	if err != nil {
		return err
	}
	store := clientCustody{dir: filepath.Join(state, "client-custody"), done: ctx.Done(), logger: logger,
		machine: machine,
		notify: func() {
			if fwd.Origin != nil {
				fwd.Origin.Notify()
			}
		}}
	observer, err := hostrelay.NewClientObserver(hostrelay.ClientObserverEdges{
		Peer: func(_ context.Context, conn net.Conn) (fleet.ClientProcess, string, string, error) {
			return hostrelay.ReadClientPeer(conn, config, machine)
		},
		BeforeReap: store.beforeReap, Watch: store.watch, Stop: store.stop, Inspect: store.inspect, Save: store.save,
		Lookup: store.lookup, Redeem: store.redeem, Acknowledge: store.ack,
	})
	if err != nil {
		return fmt.Errorf("client observer: %w", err)
	}
	fwd.Observer, fwd.ClientLocal, fwd.Machine = observer, observer, machine
	return nil
}

// Each transaction locks the private directory, including across overlapping
// node lifetimes. All names below it are hashes or fresh random values.
func (s clientCustody) transaction(grant string, change func(*clientEntry) error) (hostrelay.ClientRecord, error) {
	var entry clientEntry
	if grant == "" {
		return entry.Record, fleet.ErrStaleRuling
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return entry.Record, fmt.Errorf("client directory: %w", err)
	}
	fd, err := unix.Open(s.dir, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return entry.Record, fmt.Errorf("open client directory: %w", err)
	}
	defer unix.Close(fd)
	if !privateClientFile(fd, unix.S_IFDIR) || unix.Flock(fd, unix.LOCK_EX) != nil {
		return entry.Record, fleet.ErrRulingsUnavailable
	}
	name := fmt.Sprintf("%x", sha256.Sum256([]byte(grant)))
	if err := readClientEntry(fd, name, &entry); err != nil {
		return entry.Record, err
	}
	if entry.Record.State != "" && entry.Record.Attempt.Use.Attempt.GrantID != grant {
		return hostrelay.ClientRecord{}, fleet.ErrStaleRuling
	}
	before := entry
	if err := change(&entry); err != nil {
		return hostrelay.ClientRecord{}, err
	}
	if before.Record.State != entry.Record.State || before.Stopping != entry.Stopping ||
		before.Redeemed != entry.Redeemed ||
		before.Acknowledged != entry.Acknowledged {
		if err := writeClientEntry(fd, name, entry); err != nil {
			return hostrelay.ClientRecord{}, err
		}
	}
	return entry.Record, nil
}

func privateClientFile(fd int, kind uint32) bool {
	var st unix.Stat_t
	return unix.Fstat(fd, &st) == nil && int(st.Uid) == os.Geteuid() && st.Mode&unix.S_IFMT == kind &&
		st.Mode&077 == 0 &&
		(kind == unix.S_IFDIR || st.Nlink == 1)
}

func readClientEntry(dir int, name string, entry *clientEntry) error {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open client record: %w", err)
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if !privateClientFile(fd, unix.S_IFREG) {
		return fleet.ErrRulingsUnavailable
	}
	d := json.NewDecoder(file)
	d.DisallowUnknownFields()
	if d.Decode(entry) != nil || d.Decode(new(any)) != io.EOF || !entry.valid() {
		return fleet.ErrStaleRuling
	}
	return nil
}

func (entry *clientEntry) valid() bool {
	record := entry.Record
	if !record.Attempt.Matches(record.Attempt) {
		return false
	}
	child := record.Child
	bound := child.PID > 1 && child.Group == child.PID && child.Start > 0
	pending := record.EventID == "" && record.ExitCode == 0 && !entry.Redeemed && !entry.Acknowledged
	switch record.State {
	case hostrelay.ClientReserved, hostrelay.ClientStarted:
		return pending && !entry.Stopping && child == (hostrelay.ClientChild{})
	case hostrelay.ClientLive:
		return pending && bound
	case hostrelay.ClientExited, hostrelay.ClientStopped:
		return bound && record.EventID != "" && entry.Stopping == (record.State == hostrelay.ClientStopped)
	}
	return false
}

func writeClientEntry(dir int, name string, entry clientEntry) error {
	temp := rand.Text()
	fd, err := unix.Openat(dir, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, 0600)
	if err != nil {
		return fmt.Errorf("create client record: %w", err)
	}
	f := os.NewFile(uintptr(fd), temp)
	if err := errors.Join(json.NewEncoder(f).Encode(entry), f.Sync(), f.Close()); err != nil {
		return errors.Join(err, unix.Unlinkat(dir, temp, 0))
	}
	if err := unix.Renameat(dir, temp, dir, name); err != nil {
		return errors.Join(err, unix.Unlinkat(dir, temp, 0))
	}
	if err := unix.Fsync(dir); err != nil {
		return fmt.Errorf("sync client directory: %w", err)
	}
	return nil
}

func (s clientCustody) lookup(grant string) (hostrelay.ClientRecord, error) {
	return s.transaction(grant, func(entry *clientEntry) error {
		if entry.Record.State == "" {
			return fleet.ErrStaleRuling
		}
		return nil
	})
}

func (s clientCustody) save(_ context.Context, record hostrelay.ClientRecord) error {
	_, err := s.transaction(record.Attempt.Use.Attempt.GrantID, func(entry *clientEntry) error {
		if !record.Attempt.Matches(record.Attempt) || record.Child != (hostrelay.ClientChild{}) ||
			record.EventID != "" ||
			record.ExitCode != 0 {
			return fleet.ErrStaleRuling
		}
		switch record.State {
		case hostrelay.ClientReserved:
			if entry.Record.State != "" {
				return fleet.ErrStaleRuling
			}
		case hostrelay.ClientStarted:
			if entry.Record.State != hostrelay.ClientReserved || !entry.Record.Attempt.Matches(record.Attempt) {
				return fleet.ErrStaleRuling
			}
		default:
			return fleet.ErrStaleRuling
		}
		entry.Record = record
		return nil
	})
	return err
}

func (s clientCustody) redeem(attempt hostrelay.ClientAttempt, id string) error {
	_, err := s.transaction(attempt.Use.Attempt.GrantID, func(entry *clientEntry) error {
		if id == "" || entry.Record.EventID != id || !entry.Record.Attempt.Matches(attempt) || entry.Redeemed ||
			entry.Acknowledged {
			return fleet.ErrStaleRuling
		}
		entry.Redeemed = true
		return nil
	})
	return err
}

func (s clientCustody) ack(_ context.Context, attempt hostrelay.ClientAttempt, id string) error {
	_, err := s.transaction(attempt.Use.Attempt.GrantID, func(entry *clientEntry) error {
		if id == "" || entry.Record.EventID != id || !entry.Record.Attempt.Matches(attempt) {
			return fleet.ErrStaleRuling
		}
		entry.Acknowledged = true
		return nil
	})
	return err
}

func clientProc(pid int, file string) string { return filepath.Join("/proc", strconv.Itoa(pid), file) }

func (s clientCustody) clientIdentity(record hostrelay.ClientRecord) bool {
	parent, childInfo := record.Attempt.Lease.Process, record.Child
	measured, err := s.machine()
	start, _ := hostexec.LocalPeerProcess(parent.PID)
	return err == nil && measured.BootID == parent.BootID &&
		measured.MachineID == parent.MachineID &&
		start == parent.Start &&
		childInfo.PID > 1 &&
		childInfo.Group == childInfo.PID &&
		childInfo.Start > 0
}

// A ptrace exec stop belongs to the CLI's locked spawning thread. The
// observer never attaches, resumes, or executes anything on its behalf.
func clientBarrier(record hostrelay.ClientRecord, argv []string) bool {
	child := record.Child.PID
	data, err := os.ReadFile(clientProc(child, "cmdline"))
	if err != nil || string(data) != strings.Join(argv, "\x00")+"\x00" {
		return false
	}
	cwd, err := os.Readlink(clientProc(child, "cwd"))
	if err != nil || cwd != record.Attempt.Lease.Directory || !clientExecutable(child, cwd, argv[0]) {
		return false
	}
	status, err := os.ReadFile(clientProc(child, "status"))
	if err != nil || !strings.Contains(string(status), "\nState:\tt (tracing stop)") {
		return false
	}
	_, tracer, ok := strings.Cut(string(status), "\nTracerPid:\t")
	if !ok {
		return false
	}
	tid, _, _ := strings.Cut(tracer, "\n")
	n, err := strconv.Atoi(tid)
	if err != nil || n <= 0 {
		return false
	}
	_, err = os.Stat(clientProc(record.Attempt.Lease.Process.PID, "task/"+strconv.Itoa(n)))
	return err == nil
}

// argv[0] alone can name a different executable. Resolve against the
// blocked child's PATH, never the node service's environment.
func clientExecutable(pid int, cwd, name string) bool {
	image, err := os.Stat(clientProc(pid, "exe"))
	if err != nil || name == "" {
		return false
	}
	if strings.ContainsRune(name, '/') {
		if !filepath.IsAbs(name) {
			name = filepath.Join(cwd, name)
		}
		expected, statErr := os.Stat(name)
		return statErr == nil && os.SameFile(image, expected)
	}
	environ, err := os.ReadFile(clientProc(pid, "environ"))
	if err != nil {
		return false
	}
	for _, variable := range strings.Split(string(environ), "\x00") {
		if paths, ok := strings.CutPrefix(variable, "PATH="); ok {
			return clientSearch(image, name, paths)
		}
	}
	return false
}

func clientSearch(image os.FileInfo, name, paths string) bool {
	for _, dir := range filepath.SplitList(paths) {
		if !filepath.IsAbs(dir) {
			return false
		}
		candidate := filepath.Join(dir, name)
		if unix.Access(candidate, unix.X_OK) != nil {
			continue
		}
		expected, err := os.Stat(candidate)
		if err != nil {
			return false
		}
		if expected.Mode().IsRegular() {
			return os.SameFile(image, expected)
		}
	}
	return false
}

// Open the pidfd before checking the selectors. Never signal a numeric PID.
func (s clientCustody) clientDescriptor(record hostrelay.ClientRecord) (int, error) {
	childInfo := record.Child
	if !s.clientIdentity(record) {
		return -1, fleet.ErrStaleRuling
	}
	fd, err := unix.PidfdOpen(childInfo.PID, 0)
	if err != nil {
		return -1, fmt.Errorf("client pidfd: %w", err)
	}
	if !clientMatches(fd, record) {
		return -1, errors.Join(fleet.ErrStaleRuling, unix.Close(fd))
	}
	return fd, nil
}

func clientMatches(fd int, record hostrelay.ClientRecord) bool {
	childInfo, parent := record.Child, record.Attempt.Lease.Process
	info := unix.PidfdInfo{Mask: unix.PIDFD_INFO_PID | unix.PIDFD_INFO_CREDS}
	if unix.IoctlPidfdInfo(fd, &info) != nil || info.Mask&unix.PIDFD_INFO_CREDS == 0 || info.Euid != parent.UID ||
		int(info.Ppid) != parent.PID {
		return false
	}
	data, err := os.ReadFile(clientProc(childInfo.PID, "stat"))
	stat := string(data)
	fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	const ticks = 22 - 3
	return err == nil && len(fields) > ticks && fields[ticks] == strconv.FormatInt(childInfo.Start, 10) &&
		fields[2] == strconv.Itoa(childInfo.Group)
}

func (s clientCustody) watch(
	_ context.Context,
	attempt hostrelay.ClientAttempt,
	handoff hostrelay.ClientHandoff,
) (<-chan hostrelay.ClientRecord, error) {
	record := hostrelay.ClientRecord{Attempt: attempt, State: hostrelay.ClientLive, Child: handoff.Child}
	if !handoff.Bound(record) {
		return nil, fleet.ErrStaleRuling
	}
	fd, err := s.clientDescriptor(record)
	if err != nil {
		return nil, err
	}
	_, err = s.transaction(handoff.GrantID, func(entry *clientEntry) error {
		if entry.Record.State != hostrelay.ClientStarted || !entry.Record.Attempt.Matches(attempt) ||
			!clientBarrier(record, handoff.Request.GetCommand()) {
			return fleet.ErrStaleRuling
		}
		entry.Record = record
		return nil
	})
	if err != nil {
		return nil, errors.Join(err, unix.Close(fd))
	}
	observed := make(chan hostrelay.ClientRecord, 1)
	go s.wait(fd, attempt, observed)
	return observed, nil
}

func waitClientExit(done <-chan struct{}, fd int) error {
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		select {
		case <-done:
			return fleet.ErrRulingsUnavailable
		default:
		}
		const cancellationInterval = 1000
		n, err := unix.Poll(poll, cancellationInterval)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("wait for client: %w", err)
		}
		if n > 0 {
			return nil
		}
	}
}

func (s clientCustody) wait(fd int, attempt hostrelay.ClientAttempt, out chan<- hostrelay.ClientRecord) {
	defer close(out)
	defer unix.Close(fd)
	if err := waitClientExit(s.done, fd); err != nil {
		s.logger.Warn("client watch ended without evidence")
		return
	}
	record, err := s.refresh(attempt)
	if err != nil {
		s.logger.Warn("client exit uncertain")
		return
	}
	if s.notify != nil {
		s.notify()
	}
	out <- record
}

func (s clientCustody) beforeReap(ctx context.Context, record hostrelay.ClientRecord) (hostrelay.ClientRecord, error) {
	if record.State == hostrelay.ClientLive {
		fd, err := s.clientDescriptor(record)
		if err != nil {
			return hostrelay.ClientRecord{}, err
		}
		defer unix.Close(fd)
		if waitErr := waitClientExit(ctx.Done(), fd); waitErr != nil {
			return hostrelay.ClientRecord{}, waitErr
		}
	}
	return s.refresh(record.Attempt)
}

func (s clientCustody) inspect(_ context.Context, attempt hostrelay.ClientAttempt) (hostrelay.ClientRecord, error) {
	return s.refresh(attempt)
}

func (s clientCustody) refresh(attempt hostrelay.ClientAttempt) (hostrelay.ClientRecord, error) {
	return s.transaction(attempt.Use.Attempt.GrantID, func(entry *clientEntry) error {
		record := &entry.Record
		if !record.Attempt.Matches(attempt) {
			return fleet.ErrStaleRuling
		}
		if record.State != hostrelay.ClientLive {
			return nil
		}
		fd, err := s.clientDescriptor(*record)
		if err != nil {
			return err
		}
		defer unix.Close(fd)
		return entry.observeStatus(fd)
	})
}

// A readable pidfd establishes termination. PIDFD_INFO_EXIT can remain
// absent until release_task, after the CLI has reaped. Read stat field 52
// while the zombie still belongs to this parent. The io file requires the
// same ptrace read access that otherwise silently masks exit_code as zero.
func (entry *clientEntry) observeStatus(fd int) error {
	child := entry.Record.Child
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	count, err := unix.Poll(poll, 0)
	if err != nil {
		return fmt.Errorf("poll client: %w", err)
	}
	if count == 0 && !entry.Stopping {
		return nil
	}
	if poll[0].Revents != unix.POLLIN {
		return fleet.ErrStaleRuling
	}
	data, err := os.ReadFile(clientProc(child.PID, "stat"))
	stat := string(data)
	fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	const code = 52 - 3
	if err != nil || len(fields) <= code || fields[0] != "Z" || fields[22-3] != strconv.FormatInt(child.Start, 10) {
		return fleet.ErrStaleRuling
	}
	if _, err = os.ReadFile(clientProc(child.PID, "io")); err != nil {
		return fmt.Errorf("client exit access: %w", err)
	}
	status, err := strconv.ParseUint(fields[code], 10, 16)
	if err != nil || !clientMatches(fd, entry.Record) {
		return fleet.ErrStaleRuling
	}
	return entry.finish(syscall.WaitStatus(status))
}

func (entry *clientEntry) finish(status syscall.WaitStatus) error {
	if !clientGroupEnded(entry.Record.Child) {
		return fleet.ErrStaleRuling
	}
	switch {
	case status.Exited():
		entry.Record.ExitCode = status.ExitStatus()
	case status.Signaled():
		entry.Record.ExitCode = 128 + int(status.Signal())
	default:
		return fleet.ErrStaleRuling
	}
	entry.Record.State = hostrelay.ClientExited
	if entry.Stopping {
		entry.Record.State = hostrelay.ClientStopped
	}
	entry.Record.EventID = rand.Text()
	return nil
}

// Group membership alone is insufficient authority to signal a process.
// Pin every living member and require ancestry back to the registered child.
// A new member missed during enumeration keeps settlement closed.
type clientGroup []int

func (group clientGroup) close() {
	for _, fd := range group {
		unix.Close(fd)
	}
}

func clientGroupEnded(child hostrelay.ClientChild) bool {
	group, err := clientMembers(child)
	defer group.close()
	return err == nil && len(group) == 0
}

func clientMembers(child hostrelay.ClientChild) (clientGroup, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("read process groups: %w", err)
	}
	var members clientGroup
	for _, entry := range entries {
		pid, parseErr := strconv.Atoi(entry.Name())
		if parseErr != nil || pid == child.PID {
			continue
		}
		group, groupErr := unix.Getpgid(pid)
		if errors.Is(groupErr, unix.ESRCH) {
			continue
		}
		if groupErr != nil {
			return members, fmt.Errorf("read process group: %w", groupErr)
		}
		if group != child.Group {
			continue
		}
		fd, openErr := unix.PidfdOpen(pid, 0)
		if openErr != nil {
			return members, fmt.Errorf("pin group member: %w", openErr)
		}
		exited, pollErr := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 0)
		if pollErr == nil && exited > 0 {
			unix.Close(fd)
			continue
		}
		members = append(members, fd)
		if pollErr != nil || !clientDescendant(pid, child) {
			return members, fleet.ErrStaleRuling
		}
	}
	return members, nil
}

func clientDescendant(pid int, child hostrelay.ClientChild) bool {
	for pid != child.PID {
		group, err := unix.Getpgid(pid)
		if err != nil || group != child.Group {
			return false
		}
		start, parent := hostexec.LocalPeerProcess(pid)
		if start < child.Start || parent <= 1 {
			return false
		}
		pid = parent
	}
	return true
}

func (group clientGroup) terminate(ctx context.Context, leader int) error {
	for _, fd := range group {
		if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
			return fmt.Errorf("stop group member: %w", err)
		}
	}
	if err := unix.PidfdSendSignal(leader, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return fmt.Errorf("stop client: %w", err)
	}
	for _, fd := range group {
		if err := waitClientExit(ctx.Done(), fd); err != nil {
			return err
		}
	}
	return waitClientExit(ctx.Done(), leader)
}

func (s clientCustody) stop(ctx context.Context, record hostrelay.ClientRecord) error {
	fd, err := s.clientDescriptor(record)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	members, err := clientMembers(record.Child)
	defer members.close()
	if err != nil {
		return err
	}
	_, err = s.transaction(record.Attempt.Use.Attempt.GrantID, func(entry *clientEntry) error {
		if entry.Record.State != hostrelay.ClientLive || !entry.Record.Attempt.Matches(record.Attempt) ||
			entry.Record.Child != record.Child ||
			!clientMatches(fd, record) {
			return fleet.ErrStaleRuling
		}
		entry.Stopping = true
		return nil
	})
	if err != nil {
		return err
	}
	return members.terminate(ctx, fd)
}
