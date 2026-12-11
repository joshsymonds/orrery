package hostload

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

// reportRun returns a run of nvidia-smi that prints report.
func reportRun(report string) func(context.Context) ([]byte, error) {
	return func(context.Context) ([]byte, error) {
		return []byte(report), nil
	}
}

// TestGPUTwoGPUReportIsSummed checks that an nvidia-smi report of two GPUs reads as two GPUs, their utilizations summed
// over 100 as GPUs busy, and their memory summed in bytes from the MiB the report gives. The first GPU is 50% busy with
// 80 GiB of memory, 1 GiB of it in use; the second is 100% busy with 40 GiB, 20 GiB of it in use.
func TestGPUTwoGPUReportIsSummed(t *testing.T) {
	t.Parallel()
	got, err := ReadGPUs(t.Context(), reportRun("50, 81920, 1024\n100, 40960, 20480\n"))
	if err != nil {
		t.Fatalf("ReadGPUs: %v", err)
	}
	const mib = 1 << 20
	want := GPUs{Count: 2, Busy: 1.5, VRAMTotal: (81920 + 40960) * mib, VRAMUsed: (1024 + 20480) * mib}
	if got != want {
		t.Fatalf("ReadGPUs = %+v, want %+v", got, want)
	}
}

// TestGPUWithoutNvidiaSMIIsZero checks that a host with no nvidia-smi on PATH reads no GPUs and no error. The run
// returns the error exec gives for a command not on PATH.
func TestGPUWithoutNvidiaSMIIsZero(t *testing.T) {
	t.Parallel()
	notOnPath := func(context.Context) ([]byte, error) {
		return nil, &exec.Error{Name: nvidiaSMI, Err: exec.ErrNotFound}
	}
	got, err := ReadGPUs(t.Context(), notOnPath)
	if err != nil {
		t.Fatalf("ReadGPUs without nvidia-smi: %v", err)
	}
	if got != (GPUs{}) {
		t.Fatalf("ReadGPUs without nvidia-smi = %+v, want zero", got)
	}
}

// TestGPUFailingNvidiaSMIIsAnError checks that an nvidia-smi that fails for another reason is an error that wraps the
// failure, rather than zero GPUs.
func TestGPUFailingNvidiaSMIIsAnError(t *testing.T) {
	t.Parallel()
	failure := errors.New("driver not loaded")
	failing := func(context.Context) ([]byte, error) {
		return nil, failure
	}
	_, err := ReadGPUs(t.Context(), failing)
	if err == nil {
		t.Fatal("ReadGPUs with a failing nvidia-smi = nil error, want one")
	}
	if !errors.Is(err, failure) {
		t.Fatalf("ReadGPUs error = %v, want it to wrap the run error", err)
	}
}
