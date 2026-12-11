package hostload

import (
	"strings"
	"testing"
	"testing/fstest"
)

// setStat sets the proc/stat file of fsys to one whose aggregate cpu line is cpuLine, with a cpu0 line whose counters
// differ from it and the other lines a real file has.
func setStat(fsys fstest.MapFS, cpuLine string) {
	fsys["proc/stat"] = &fstest.MapFile{
		Data: []byte(cpuLine + "\ncpu0 1 0 1 1 0 0 0 0 0 0\nintr 12345 0 0\nctxt 67890\n"),
	}
}

// statOf returns a host's filesystem whose proc/stat has the aggregate cpu line cpuLine.
func statOf(cpuLine string) fstest.MapFS {
	fsys := fstest.MapFS{}
	setStat(fsys, cpuLine)
	return fsys
}

// TestBusyCPUsFromTwoProcStatSamples checks that the busy CPUs between two samples of an 8-CPU host are the jiffies in use
// over all the jiffies between them, times 8. Between the samples 800 jiffies pass, 600 of them idle or in iowait, and
// 200 are in use. The 100 iowait jiffies are not counted as busy.
func TestBusyCPUsFromTwoProcStatSamples(t *testing.T) {
	t.Parallel()
	fsys := statOf("cpu  1000 0 500 8000 500 0 0 0 0 0")
	sampler := NewCPUSampler(8)
	if _, err := sampler.Read(fsys); err != nil {
		t.Fatalf("first Read: %v", err)
	}
	setStat(fsys, "cpu  1150 0 550 8500 600 0 0 0 0 0")
	got, err := sampler.Read(fsys)
	if err != nil {
		t.Fatalf("second Read: %v", err)
	}
	if got != 2 {
		t.Fatalf("busy CPUs = %v, want 2", got)
	}
}

// TestBusyCPUsFirstSampleIsZero checks that the first read has no previous sample and returns 0, even when the host is
// busy: a sampler that took the first sample against zero counters would read well above 0.
func TestBusyCPUsFirstSampleIsZero(t *testing.T) {
	t.Parallel()
	fsys := statOf("cpu  5000 0 0 1000 0 0 0 0 0 0")
	got, err := NewCPUSampler(4).Read(fsys)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got != 0 {
		t.Fatalf("busy CPUs of the first sample = %v, want 0", got)
	}
}

// TestBusyCPUsMissingProcStatIsZero checks that a host with no proc/stat reads 0 busy CPUs with no error, and that a
// missing file between two samples leaves the earlier sample as the previous one.
func TestBusyCPUsMissingProcStatIsZero(t *testing.T) {
	t.Parallel()
	fsys := statOf("cpu  1000 0 500 8000 500 0 0 0 0 0")
	sampler := NewCPUSampler(8)
	got, err := sampler.Read(fsys)
	if err != nil || got != 0 {
		t.Fatalf("first Read = %v, %v, want 0, nil", got, err)
	}
	delete(fsys, "proc/stat")
	got, err = sampler.Read(fsys)
	if err != nil {
		t.Fatalf("Read of a missing proc/stat: %v", err)
	}
	if got != 0 {
		t.Fatalf("busy CPUs of a missing proc/stat = %v, want 0", got)
	}
	setStat(fsys, "cpu  1150 0 550 8500 600 0 0 0 0 0")
	got, err = sampler.Read(fsys)
	if err != nil {
		t.Fatalf("Read after the file came back: %v", err)
	}
	if got != 2 {
		t.Fatalf("busy CPUs after the file came back = %v, want 2 against the first sample", got)
	}
}

// TestBusyCPUsMalformedProcStatNamesFile checks that a proc/stat with no cpu line, with a field that is not a number, or
// with fewer than five fields is an error naming proc/stat. A malformed read keeps the previous sample.
func TestBusyCPUsMalformedProcStatNamesFile(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		data string
	}{
		{name: "no cpu line", data: "intr 12345 0 0\nctxt 67890\n"},
		{name: "a field that is not a number", data: "cpu  1000 0 x 8000 500 0 0 0 0 0\n"},
		{name: "fewer than five fields", data: "cpu  1000 0 500\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fsys := fstest.MapFS{"proc/stat": {Data: []byte(tc.data)}}
			_, err := NewCPUSampler(4).Read(fsys)
			if err == nil {
				t.Fatal("Read = nil error, want one naming proc/stat")
			}
			if !strings.Contains(err.Error(), "proc/stat") {
				t.Fatalf("Read error = %v, want it to name proc/stat", err)
			}
		})
	}

	t.Run("a malformed read keeps the previous sample", func(t *testing.T) {
		t.Parallel()
		fsys := statOf("cpu  1000 0 500 8000 500 0 0 0 0 0")
		sampler := NewCPUSampler(8)
		if _, err := sampler.Read(fsys); err != nil {
			t.Fatalf("first Read: %v", err)
		}
		setStat(fsys, "cpu  1150 0 x 8500 600 0 0 0 0 0")
		if _, err := sampler.Read(fsys); err == nil {
			t.Fatal("Read of a malformed proc/stat = nil error, want one")
		}
		setStat(fsys, "cpu  1150 0 550 8500 600 0 0 0 0 0")
		got, err := sampler.Read(fsys)
		if err != nil {
			t.Fatalf("Read after the malformed one: %v", err)
		}
		if got != 2 {
			t.Fatalf("busy CPUs = %v, want 2 against the first sample", got)
		}
	})
}

// TestBusyCPUsZeroTotalDeltaIsZero checks that two samples with the same jiffies, so no time between them, read 0 busy
// CPUs rather than a division by zero.
func TestBusyCPUsZeroTotalDeltaIsZero(t *testing.T) {
	t.Parallel()
	fsys := statOf("cpu  1000 0 500 8000 500 0 0 0 0 0")
	sampler := NewCPUSampler(8)
	if _, err := sampler.Read(fsys); err != nil {
		t.Fatalf("first Read: %v", err)
	}
	got, err := sampler.Read(fsys)
	if err != nil {
		t.Fatalf("second Read: %v", err)
	}
	if got != 0 {
		t.Fatalf("busy CPUs with no time between the samples = %v, want 0", got)
	}
}
