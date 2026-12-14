package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Byte sizes memoryText writes in.
const (
	mib = 1 << 20
	gib = 1 << 30
)

// runPools runs `orrery pools`. It writes orreryd's pool status to stdout: the pools in use with their members and the
// owner holds, as `orrery run status` writes them, then the queue of requests waiting for the pools, each with its
// expected cost and why it waits, then each host's last sample. It takes no argument and reads no pool files. An
// unreachable orreryd returns its reason as an error, which exits 1. now is the clock the waits and ages are dated on.
func runPools(
	ctx context.Context,
	opts globals,
	args []string,
	stdout io.Writer,
	getenv func(string) string,
	now func() time.Time,
) error {
	if len(args) > 0 {
		return usagef("pools: unexpected argument %q", args[0])
	}
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return fmt.Errorf("pools: %w", err)
	}
	client := enginev1connect.NewPoolsClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), cli.SessionBaseURL)
	resp, err := client.Status(ctx, connect.NewRequest(&v1.PoolsStatusRequest{}))
	if err != nil {
		return fmt.Errorf("pools: status: %w", err)
	}
	at := now()
	if err = cli.PoolStatus(ctx, replayStatus{PoolsClient: client, resp: resp}, at, stdout); err != nil {
		return fmt.Errorf("pools: %w", err)
	}
	text := "\n" + renderQueue(resp.Msg, at) + "\n" + renderHosts(resp.Msg, at)
	if _, err = io.WriteString(stdout, text); err != nil {
		return fmt.Errorf("pools: write: %w", err)
	}
	return nil
}

// replayStatus is a Pools client whose Status answers with resp, the response runPools has already read. cli.PoolStatus
// makes its one Status call on it, so the pools, the queue and the hosts all show the same snapshot. Its other methods
// belong to the client it embeds, which cli.PoolStatus never calls.
type replayStatus struct {
	enginev1connect.PoolsClient
	resp *connect.Response[v1.PoolsStatusResponse]
}

// Status returns the response the client was built with.
func (r replayStatus) Status(
	_ context.Context,
	_ *connect.Request[v1.PoolsStatusRequest],
) (*connect.Response[v1.PoolsStatusResponse], error) {
	return r.resp, nil
}

// queuedWaiter is a request waiting for a pool, with the pool it waits for.
type queuedWaiter struct {
	pool   *v1.PoolStatus
	waiter *v1.PoolWaiter
}

// renderQueue returns the requests waiting for the pools in queue order. Each request has a line with its position,
// project and argv, and a line with the pool it waits for, its count, how long it has waited, what it is expected to
// cost and why it waits. A request that needs two pools is listed once for each.
func renderQueue(status *v1.PoolsStatusResponse, now time.Time) string {
	var waiting []queuedWaiter
	for _, pool := range status.GetPools() {
		for _, waiter := range pool.GetWaiters() {
			waiting = append(waiting, queuedWaiter{pool: pool, waiter: waiter})
		}
	}
	slices.SortStableFunc(waiting, func(a, b queuedWaiter) int {
		return cmp.Compare(a.waiter.GetPosition(), b.waiter.GetPosition())
	})
	var out strings.Builder
	out.WriteString("queue\n")
	if len(waiting) == 0 {
		out.WriteString("  no requests waiting\n")
	}
	for _, queued := range waiting {
		waiter := queued.waiter
		fmt.Fprintf(&out, "  %d  %s  %s\n", waiter.GetPosition(), waiter.GetProject(),
			strings.Join(waiter.GetCommand(), " "))
		fmt.Fprintf(&out, "     %s on %s, count %d, waited %s, expected %s, reason %s\n",
			queued.pool.GetName(), queued.pool.GetHost(), waiter.GetCount(),
			elapsedText(now, waiter.GetSince()), expectedText(waiter), waiter.GetReason())
	}
	return out.String()
}

// expectedText returns what a waiting request is expected to cost: its peak memory and its CPU time when they were
// measured, and unmeasured when they were not.
func expectedText(waiter *v1.PoolWaiter) string {
	if !waiter.GetExpectedMeasured() {
		return "unmeasured"
	}
	cpu := (time.Duration(waiter.GetExpectedCpuUsec()) * time.Microsecond).Seconds()
	return fmt.Sprintf("peak %s, %.1f CPU-s", memoryText(waiter.GetExpectedPeakBytes()), cpu)
}

// renderHosts returns each host's last sample: how long ago it was taken, then how long the host's state has not been
// read and why, or else the host's pressure, its available memory against its total, the gate slice's memory against
// the total and the gate slice's CPU against the host's CPUs.
func renderHosts(status *v1.PoolsStatusResponse, now time.Time) string {
	var out strings.Builder
	out.WriteString("hosts\n")
	if len(status.GetHosts()) == 0 {
		out.WriteString("  no host sampled\n")
	}
	for _, host := range status.GetHosts() {
		fmt.Fprintf(&out, "  %s  sampled %s ago  %s\n",
			host.GetHost(), elapsedText(now, host.GetSampledAt()), hostText(host, now))
		renderDestination(&out, host.GetSample(), now)
	}
	return out.String()
}

// hostText returns one host's sample as renderHosts writes it after the host's name and age, with the time an unread
// host has gone unread counted to now.
func hostText(host *v1.HostSample, now time.Time) string {
	if !host.GetRead() {
		if host.GetUnreadSince() == 0 {
			return "not read: " + host.GetUnread()
		}
		return fmt.Sprintf("not read for %s: %s", elapsedText(now, host.GetUnreadSince()), host.GetUnread())
	}
	if host.GetSample().GetSource() == "ssh" {
		return "remote observation (no node gate slice)"
	}
	gateCPUs := float64(host.GetCpus()) * host.GetGateSliceCpuPercent() / 100
	return fmt.Sprintf(
		"pressure some avg10 %.2f  memory %s of %s available  gate slice %s of %s memory, %.1f of %d CPUs",
		host.GetPressureSomeAvg10(), memoryText(host.GetMemAvailableBytes()), memoryText(host.GetMemTotalBytes()),
		memoryText(host.GetGateSliceMemoryBytes()), memoryText(host.GetMemTotalBytes()), gateCPUs, host.GetCpus())
}

// memoryText returns a byte count in GiB from one GiB up, and in MiB below it.
func memoryText(bytes int64) string {
	if bytes >= gib {
		return fmt.Sprintf("%.1f GiB", float64(bytes)/gib)
	}
	return fmt.Sprintf("%.0f MiB", float64(bytes)/mib)
}

// elapsedText returns how long before now since was, to the second, as a duration reads, such as 1m30s. A since after
// now reads as 0s.
func elapsedText(now time.Time, since int64) string {
	return max(now.Sub(time.Unix(since, 0)), 0).Round(time.Second).String()
}

func signalAge(now time.Time, at *timestamppb.Timestamp) string {
	if !at.IsValid() {
		return "unknown"
	}
	age := now.Sub(at.AsTime()).Round(time.Second).String()
	if !fleetctl.Online(at.AsTime(), now) {
		return age + " (stale)"
	}
	return age
}

func renderDestination(out *strings.Builder, sample *fleetv1.FleetSample, now time.Time) {
	if sample == nil {
		out.WriteString("    destination unavailable: origin and age unknown; no sample supplied\n")
		return
	}
	fmt.Fprintf(
		out,
		"    origin %q  observed age %s  received age %s  machine %q/%q boot %q\n",
		sample.Source,
		signalAge(now, sample.Observed),
		signalAge(now, sample.Received),
		sample.Machine.GetMachineId(),
		sample.Machine.GetIncarnation(),
		sample.BootId,
	)
	fmt.Fprintf(
		out,
		"    busy cores %s  available bytes %s  OOM kills %s\n",
		quantity(sample.BusyCores),
		quantity(sample.AvailableRamBytes),
		quantity(sample.OomKills),
	)
	for _, row := range []struct {
		name string
		p    *fleetv1.FleetPressure
	}{{"CPU", sample.Cpu}, {"memory", sample.Memory}, {"IO", sample.Io}} {
		if row.p == nil {
			continue
		}
		fmt.Fprintf(
			out,
			"    %s PSI avg10/60 some %s/%s full %s/%s\n",
			row.name,
			quantity(row.p.SomeAvg10),
			quantity(row.p.SomeAvg60),
			quantity(row.p.FullAvg10),
			quantity(row.p.FullAvg60),
		)
	}
	for _, device := range sample.Devices {
		fmt.Fprintf(
			out,
			"    GPU %q heap %q shared RAM %s  use %s  VRAM bytes %s/%s\n",
			device.DeviceId,
			device.HeapId,
			quantity(device.SharedRam),
			quantity(device.Utilization),
			quantity(device.VramBytes),
			quantity(device.VramTotalBytes),
		)
	}
	for _, link := range sample.Network {
		if link.InterfaceId != "" {
			fmt.Fprintf(
				out,
				"    network %q RX/TX B/s %s/%s\n",
				link.InterfaceId,
				quantity(link.RxBytesPerSecond),
				quantity(link.TxBytesPerSecond),
			)
		}
		if link.Retransmits != nil || link.RetransmitsPerSecond != nil {
			fmt.Fprintf(
				out,
				"    TCP retransmits %s (%s/s)\n",
				quantity(link.Retransmits),
				quantity(link.RetransmitsPerSecond),
			)
		}
	}
	for _, key := range sample.Reset_ {
		fmt.Fprintf(out, "    reset %q\n", key)
	}
	for _, key := range slices.Sorted(maps.Keys(sample.Missing)) {
		fmt.Fprintf(out, "    missing %q: %q\n", key, sample.Missing[key])
	}
}
