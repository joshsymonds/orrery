package hostload

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"testing"
)

// fakeNvidiaSMI is a Command whose nvidia-smi is at a fixed path and prints report. It records the arguments it was run
// with, and when runErr is set, Run returns that error instead of the report.
type fakeNvidiaSMI struct {
	report string
	runErr error
	args   []string
	ran    bool
}

func (f *fakeNvidiaSMI) command() Command {
	return Command{
		LookPath: func(file string) (string, error) {
			return "/usr/bin/" + file, nil
		},
		Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			f.ran = true
			f.args = append([]string{path}, args...)
			if f.runErr != nil {
				return nil, f.runErr
			}
			return []byte(f.report), nil
		},
	}
}

// TestGPUTwoGPUReportIsSummed checks that an nvidia-smi report of two GPUs reads as two GPUs, their utilizations summed
// over 100 as GPUs busy, and their memory summed in bytes from the MiB the report gives. The first GPU is 50% busy with
// 80 GiB of memory, 1 GiB of it in use; the second is 100% busy with 40 GiB, 20 GiB of it in use.
func TestGPUTwoGPUReportIsSummed(t *testing.T) {
	t.Parallel()
	fake := &fakeNvidiaSMI{report: "50, 81920, 1024\n100, 40960, 20480\n"}
	got, err := ReadGPUs(t.Context(), fake.command())
	if err != nil {
		t.Fatalf("ReadGPUs: %v", err)
	}
	const mib = 1 << 20
	want := GPUs{Count: 2, Busy: 1.5, VRAMTotal: (81920 + 40960) * mib, VRAMUsed: (1024 + 20480) * mib}
	if got != want {
		t.Fatalf("ReadGPUs = %+v, want %+v", got, want)
	}
	wantArgs := append([]string{"/usr/bin/nvidia-smi"}, nvidiaSMIArgs...)
	if !slices.Equal(fake.args, wantArgs) {
		t.Fatalf("nvidia-smi was run with %q, want %q", fake.args, wantArgs)
	}
}

// TestGPUWithoutNvidiaSMIIsZero checks that a host with no nvidia-smi on PATH reads no GPUs and no error, and that
// nvidia-smi is not run.
func TestGPUWithoutNvidiaSMIIsZero(t *testing.T) {
	t.Parallel()
	fake := &fakeNvidiaSMI{report: "50, 81920, 1024\n"}
	cmd := fake.command()
	cmd.LookPath = func(file string) (string, error) {
		return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
	}
	got, err := ReadGPUs(t.Context(), cmd)
	if err != nil {
		t.Fatalf("ReadGPUs without nvidia-smi: %v", err)
	}
	if got != (GPUs{}) {
		t.Fatalf("ReadGPUs without nvidia-smi = %+v, want zero", got)
	}
	if fake.ran {
		t.Fatal("nvidia-smi was run though it is not on PATH")
	}
}

// TestGPUFailingNvidiaSMIIsAnError checks that an nvidia-smi that fails to run is an error that names it, rather than
// zero GPUs.
func TestGPUFailingNvidiaSMIIsAnError(t *testing.T) {
	t.Parallel()
	fake := &fakeNvidiaSMI{runErr: errors.New("driver not loaded")}
	_, err := ReadGPUs(t.Context(), fake.command())
	if err == nil {
		t.Fatal("ReadGPUs with a failing nvidia-smi = nil error, want one")
	}
	if !errors.Is(err, fake.runErr) {
		t.Fatalf("ReadGPUs error = %v, want it to wrap the run error", err)
	}
}
