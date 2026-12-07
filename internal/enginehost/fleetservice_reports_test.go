package enginehost

import (
	"context"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Synthetic values only. Each read and input is reported by one of two hosts, so the sink must key each by its caller.
const (
	reportsHostA = "synthetic-host-a"
	reportsHostB = "synthetic-host-b"
	reportsPane  = "%3"
	reportsRead  = int64(1_700_000_100)
	reportsInput = int64(1_700_000_200)
)

// readReport is one read the sink received: the pane key it was read under and the read time.
type readReport struct {
	key  notice.Key
	read int64
}

// inputReport is one input the sink received: the host that reported it, the input time and the view key it named.
type inputReport struct {
	host  string
	input int64
	view  protocol.ViewKey
}

// fleetReportSink is a ReportSink that keeps the reads and inputs it receives. The Fleet handler calls it on the
// server's goroutines, so each is kept under a lock.
type fleetReportSink struct {
	mu     sync.Mutex
	reads  []readReport
	inputs []inputReport
}

// Read keeps the read of key.
func (s *fleetReportSink) Read(_ context.Context, key notice.Key, read int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, readReport{key: key, read: read})
}

// Input keeps the input of host.
func (s *fleetReportSink) Input(_ context.Context, host string, input int64, view protocol.ViewKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inputs = append(s.inputs, inputReport{host: host, input: input, view: view})
}

// received returns the reads and inputs the sink has kept.
func (s *fleetReportSink) received() ([]readReport, []inputReport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reads), slices.Clone(s.inputs)
}

// TestPaneNoticesEveryHostPathReportsReadAndInput checks that ReportRead and ReportInput reach the sink with the caller's
// host, as the Orrery-Host header names it, and that a call with no host is refused as invalid argument and reaches the
// sink not at all.
func TestPaneNoticesEveryHostPathReportsReadAndInput(t *testing.T) {
	t.Parallel()
	t.Run("reads and inputs reach the sink with each caller's host", func(t *testing.T) {
		t.Parallel()
		sink := &fleetReportSink{}
		client := fleetClient(t, &Fleet{Reports: sink})
		for _, host := range []string{reportsHostA, reportsHostB} {
			read := connect.NewRequest(&fleetv1.ReportReadRequest{Pane: reportsPane, Read: reportsRead})
			read.Header().Set(protocol.HeaderHost, host)
			if _, err := client.ReportRead(t.Context(), read); err != nil {
				t.Fatalf("ReportRead of %s: %v", host, err)
			}
			input := connect.NewRequest(&fleetv1.ReportInputRequest{
				Input: reportsInput, ViewPane: reportsPane,
			})
			input.Header().Set(protocol.HeaderHost, host)
			if _, err := client.ReportInput(t.Context(), input); err != nil {
				t.Fatalf("ReportInput of %s: %v", host, err)
			}
		}

		reads, inputs := sink.received()
		wantReads := []readReport{
			{key: notice.Key{Pane: reportsPane, Host: reportsHostA}, read: reportsRead},
			{key: notice.Key{Pane: reportsPane, Host: reportsHostB}, read: reportsRead},
		}
		if !slices.Equal(reads, wantReads) {
			t.Errorf("reads = %+v, want %+v", reads, wantReads)
		}
		wantInputs := []inputReport{
			{host: reportsHostA, input: reportsInput, view: protocol.ViewKey{Pane: reportsPane}},
			{host: reportsHostB, input: reportsInput, view: protocol.ViewKey{Pane: reportsPane}},
		}
		if !slices.Equal(inputs, wantInputs) {
			t.Errorf("inputs = %+v, want %+v", inputs, wantInputs)
		}
	})
	t.Run("no caller host refused as invalid argument", func(t *testing.T) {
		t.Parallel()
		sink := &fleetReportSink{}
		client := fleetClient(t, &Fleet{Reports: sink})
		_, err := client.ReportRead(t.Context(), connect.NewRequest(&fleetv1.ReportReadRequest{
			Pane: reportsPane, Read: reportsRead,
		}))
		wantConnectError(t, err, connect.CodeInvalidArgument, "the Orrery-Host header names no host")
		_, err = client.ReportInput(t.Context(), connect.NewRequest(&fleetv1.ReportInputRequest{
			Input: reportsInput, ViewPane: reportsPane,
		}))
		wantConnectError(t, err, connect.CodeInvalidArgument, "the Orrery-Host header names no host")
		reads, inputs := sink.received()
		if len(reads) != 0 || len(inputs) != 0 {
			t.Errorf("reads = %+v, inputs = %+v, want none", reads, inputs)
		}
	})
}
