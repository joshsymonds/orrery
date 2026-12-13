package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// poolsTestNow is the clock the pools tests date waits and host samples on.
func poolsTestNow() time.Time {
	return time.Unix(1_800_000_000, 0)
}

// admissionQueueResponse is the status the pools tests serve. It has one pool, builds on box, with builds-1 granted to
// /work/app 90 seconds before poolsTestNow and builds-2 free. Two requests wait for it: the first, from /work/api, for
// memory with a measured expectation, since 90 seconds before poolsTestNow; the second, from /work/web, for cap with
// none, since 5 seconds before. builds-3 is held outside any pool in use. Box's last sample was taken 5 seconds before
// poolsTestNow, with 8 GiB of 16 GiB available, a gate slice of 1 GiB, and a gate slice CPU share of 12.5% of 8 CPUs.
func admissionQueueResponse() *v1.PoolsStatusResponse {
	now := poolsTestNow()
	return &v1.PoolsStatusResponse{
		Pools: []*v1.PoolStatus{{
			Name: "builds",
			Host: "box",
			Cap:  2,
			Members: []*v1.PoolMemberStatus{
				{
					Name:  "builds-1",
					State: "granted",
					Holder: &v1.PoolHolder{
						GrantId:   "grant-1",
						Project:   "/work/app",
						ClientPid: 42,
						Command:   []string{"make", "all"},
						Since:     now.Add(-90 * time.Second).Unix(),
					},
				},
				{Name: "builds-2", State: "free"},
			},
			Waiters: []*v1.PoolWaiter{
				{
					Position:          1,
					Project:           "/work/api",
					Command:           []string{"go", "test", "./..."},
					Count:             1,
					Since:             now.Add(-90 * time.Second).Unix(),
					Reason:            "memory",
					ExpectedPeakBytes: 3 * gib / 2,
					ExpectedCpuUsec:   12_000_000,
					ExpectedMeasured:  true,
				},
				{
					Position: 2,
					Project:  "/work/web",
					Command:  []string{"make"},
					Count:    1,
					Since:    now.Add(-5 * time.Second).Unix(),
					Reason:   "cap",
				},
			},
		}},
		Holds: []*v1.PoolHold{{Member: "builds-3", Host: "box", Since: now.Add(-time.Hour).Unix()}},
		Hosts: []*v1.HostSample{{
			Host:                 "box",
			SampledAt:            now.Add(-5 * time.Second).Unix(),
			Read:                 true,
			PressureSomeAvg10:    3.25,
			MemAvailableBytes:    8 * gib,
			MemTotalBytes:        16 * gib,
			Cpus:                 8,
			GateSliceCpuPercent:  12.5,
			GateSliceMemoryBytes: gib,
		}},
	}
}

// runPoolsAgainst serves resp as Pools and runs `orrery pools` through runPools with poolsTestNow as the clock. It
// returns the output and the fake, which counts the status calls it received.
func runPoolsAgainst(t *testing.T, resp *v1.PoolsStatusResponse) (string, *statusPools) {
	t.Helper()
	fake := &statusPools{resp: resp}
	daemon := serveStatusPools(t, fake)
	var stdout bytes.Buffer
	if err := runPools(t.Context(), globals{daemonSocket: daemon}, nil, &stdout, os.Getenv, poolsTestNow); err != nil {
		t.Fatalf("runPools: %v", err)
	}
	return stdout.String(), fake
}

// TestAdmissionQueueShownPrintsPoolsQueueAndHostsInOrder prints the pools and their holds as run status does, then the
// queue, then the hosts, from one Status call.
func TestAdmissionQueueShownPrintsPoolsQueueAndHostsInOrder(t *testing.T) {
	out, fake := runPoolsAgainst(t, admissionQueueResponse())
	if got := fake.received(); got != 1 {
		t.Fatalf("pools received %d status calls, want 1", got)
	}
	last := -1
	for _, section := range []string{
		"builds on box (cap 2)\n",
		"holds outside pools in use\n",
		"\nqueue\n",
		"\nhosts\n",
	} {
		at := strings.Index(out, section)
		if at <= last {
			t.Fatalf("section %q is at %d in %q, want it after the section before it at %d", section, at, out, last)
		}
		last = at
	}
	lines := strings.Split(out, "\n")
	if !hasLineWith(lines, "  builds-1 ", "granted /work/app pid 42 make all 1m") {
		t.Errorf("stdout %q does not show builds-1 granted to its holder", out)
	}
	if !hasLineWith(lines, "  builds-3 ", "held 1h") {
		t.Errorf("stdout %q does not show builds-3's hold outside pools", out)
	}
}

// TestAdmissionQueueShownWaiterShowsCostReasonAndWait shows each waiting request with its project, its argv, its count,
// how long it has waited, its expected cost, measured or unmeasured, and why it waits.
func TestAdmissionQueueShownWaiterShowsCostReasonAndWait(t *testing.T) {
	out, _ := runPoolsAgainst(t, admissionQueueResponse())
	lines := strings.Split(out, "\n")
	for _, want := range []string{
		"  1  /work/api  go test ./...",
		"     builds on box, count 1, waited 1m30s, expected peak 1.5 GiB, 12.0 CPU-s, reason memory",
		"  2  /work/web  make",
		"     builds on box, count 1, waited 5s, expected unmeasured, reason cap",
	} {
		if !hasLine(lines, want) {
			t.Errorf("stdout %q does not show the queue line %q", out, want)
		}
	}
}

// TestAdmissionQueueShownHostSampleAgainstTotals shows a read host's last sample: its pressure, its available memory
// against its total, and the gate slice's memory against the total and its CPU against the host's CPUs.
func TestAdmissionQueueShownHostSampleAgainstTotals(t *testing.T) {
	response := admissionQueueResponse()
	response.Hosts[0].Sample = &fleetv1.FleetSample{
		Source:   "node",
		Observed: timestamppb.New(poolsTestNow().Add(-9 * time.Second)),
		Received: timestamppb.New(poolsTestNow().Add(-5 * time.Second)),
	}
	out, _ := runPoolsAgainst(t, response)
	if !strings.Contains(out, `origin "node"  observed age 9s  received age 5s`) ||
		!strings.Contains(out, "busy cores unknown") {
		t.Errorf("missing source age or unknown busy cores: %s", out)
	}
	want := "  box  sampled 5s ago  pressure some avg10 3.25  memory 8.0 GiB of 16.0 GiB available" +
		"  gate slice 1.0 GiB of 16.0 GiB memory, 1.0 of 8 CPUs"
	if !hasLine(strings.Split(out, "\n"), want) {
		t.Errorf("stdout %q does not show box's sample as %q", out, want)
	}
}

// TestAdmissionQueueShownUnreadHostSaysWhy shows a host whose state was not read as not read, with the reason, and no
// readings.
func TestAdmissionQueueShownUnreadHostSaysWhy(t *testing.T) {
	resp := &v1.PoolsStatusResponse{Hosts: []*v1.HostSample{{
		Host:      "lab",
		SampledAt: poolsTestNow().Add(-5 * time.Second).Unix(),
		Read:      false,
		Unread:    "no /proc/pressure/memory",
	}}}
	out, _ := runPoolsAgainst(t, resp)
	if !strings.Contains(out, "destination unavailable: origin and age unknown") ||
		strings.Contains(out, "busy cores 0") {
		t.Errorf("unread shown as measured: %s", out)
	}
	want := "  lab  sampled 5s ago  not read: no /proc/pressure/memory"
	if !hasLine(strings.Split(out, "\n"), want) {
		t.Errorf("stdout %q does not show lab as %q", out, want)
	}
}

// TestUnreadHostWaitPoolsShowsHowLongAHostIsUnread shows a host whose reads have failed since unread_since with how
// long they have failed, counted to now, and the last one's error.
func TestUnreadHostWaitPoolsShowsHowLongAHostIsUnread(t *testing.T) {
	resp := &v1.PoolsStatusResponse{Hosts: []*v1.HostSample{{
		Host:        "vermissian",
		SampledAt:   poolsTestNow().Add(-5 * time.Second).Unix(),
		Read:        false,
		Unread:      "agent does not serve op host-state",
		UnreadSince: poolsTestNow().Add(-45 * time.Minute).Unix(),
	}}}
	out, _ := runPoolsAgainst(t, resp)
	want := "  vermissian  sampled 5s ago  not read for 45m0s: agent does not serve op host-state"
	if !hasLine(strings.Split(out, "\n"), want) {
		t.Errorf("stdout %q does not show vermissian as %q", out, want)
	}
}

// TestAdmissionQueueShownEmptyQueueAndNoHostsSaysSo says there is no request waiting and no host sampled when the
// status has neither.
func TestAdmissionQueueShownEmptyQueueAndNoHostsSaysSo(t *testing.T) {
	out, _ := runPoolsAgainst(t, &v1.PoolsStatusResponse{})
	want := "no pools in use\n\nqueue\n  no requests waiting\n\nhosts\n  no host sampled\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

// TestAdmissionQueueShownRefusesAnArgument refuses an argument after pools with a usage error, without asking orreryd.
func TestAdmissionQueueShownRefusesAnArgument(t *testing.T) {
	fake := &statusPools{resp: admissionQueueResponse()}
	daemon := serveStatusPools(t, fake)
	var stdout, stderr bytes.Buffer
	code := run([]string{"--socket", daemon, "pools", "extra"}, nil, &stdout, &stderr, envFrom(nil))
	if code != exitUsage {
		t.Errorf("exit status %d, want %d; stderr %q", code, exitUsage, stderr.String())
	}
	if !strings.HasPrefix(stderr.String(), `orrery: pools: unexpected argument "extra"`) {
		t.Errorf("stderr %q does not refuse the argument", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout %q, want none", stdout.String())
	}
	if got := fake.received(); got != 0 {
		t.Errorf("pools received %d status calls, want 0", got)
	}
}

// TestAdmissionQueueShownWithoutOrreydExitsOne exits 1 with the reason on stderr when nothing listens on the session
// socket.
func TestAdmissionQueueShownWithoutOrreydExitsOne(t *testing.T) {
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	var stdout, stderr bytes.Buffer
	code := run([]string{"--socket", daemon, "pools"}, nil, &stdout, &stderr, envFrom(nil))
	if code != exitFailure {
		t.Errorf("exit status %d, want %d; stderr %q", code, exitFailure, stderr.String())
	}
	if !strings.HasPrefix(stderr.String(), "orrery: pools: status: ") {
		t.Errorf("stderr %q does not say why the status failed", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout %q, want none", stdout.String())
	}
}

// TestAdmissionQueueShownIsListedInUsage lists the pools command in the usage text.
func TestAdmissionQueueShownIsListedInUsage(t *testing.T) {
	if !strings.Contains(usageText, "\n  pools  ") {
		t.Errorf("usage text does not list pools:\n%s", usageText)
	}
}
