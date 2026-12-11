package runinfo

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// TestPulseSampleParsesProcesses checks that a sample with processes is parsed with every field: its count, its
// memory, and each proc line's pid, age, CPU time and name, a name with spaces in it kept whole. A blank line and an
// unknown key are ignored.
func TestPulseSampleParsesProcesses(t *testing.T) {
	t.Parallel()
	data := "n=7\n\nmemory=1073741824\nunknown=x\n" +
		"proc=4242 13 2500000 go test ./internal/runinfo\n" +
		"proc=4300 2 90 sh\n"
	got, err := ParseSample([]byte(data))
	if err != nil {
		t.Fatalf("ParseSample: %v", err)
	}
	want := Sample{
		N:           7,
		MemoryBytes: 1 << 30,
		Processes: []SampleProcess{
			{PID: 4242, AgeSec: 13, CPUUsec: 2500000, Name: "go test ./internal/runinfo"},
			{PID: 4300, AgeSec: 2, CPUUsec: 90, Name: "sh"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseSample = %+v, want %+v", got, want)
	}
}

// TestPulseSampleParsesWaiting checks that a waiting sample is parsed with every field: its count and why its command
// has not started, with no memory and no processes.
func TestPulseSampleParsesWaiting(t *testing.T) {
	t.Parallel()
	data := "n=3\nwaiting=queued for a box with 4 free GPUs\n"
	got, err := ParseSample([]byte(data))
	if err != nil {
		t.Fatalf("ParseSample: %v", err)
	}
	want := Sample{N: 3, Waiting: "queued for a box with 4 free GPUs"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseSample = %+v, want %+v", got, want)
	}
}

// TestPulseSampleRefusesBadLine checks that a sample with a line its key cannot hold is refused with that line numbered
// and named in the error, and that a sample with no n line, or neither a waiting line nor a memory line, is refused.
func TestPulseSampleRefusesBadLine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		data string
		line int
		text string
	}{
		{"n not a count", "n=many\n", 1, "n=many"},
		{"n negative", "n=-1\nmemory=0\n", 1, "n=-1"},
		{"memory not a number", "n=1\nmemory=lots\n", 2, "memory=lots"},
		{"memory negative", "n=1\nmemory=-4\n", 2, "memory=-4"},
		{"pid not a number", "n=1\nmemory=0\nproc=pid 13 2500 sh\n", 3, "proc=pid 13 2500 sh"},
		{"age negative", "n=1\nmemory=0\nproc=4 -1 2500 sh\n", 3, "proc=4 -1 2500 sh"},
		{"cpu_usec not a number", "n=1\nmemory=0\nproc=4 13 x sh\n", 3, "proc=4 13 x sh"},
		{"proc with three fields", "n=1\nmemory=0\nproc=4 13 2500\n", 3, "proc=4 13 2500"},
		{"proc beside waiting", "n=1\nwaiting=queued\nproc=4 13 2500 sh\n", 3, "proc=4 13 2500 sh"},
		{"memory beside waiting", "n=1\nwaiting=queued\nmemory=1024\n", 3, "memory=1024"},
		{"proc before waiting", "n=1\nmemory=0\nproc=4 13 2500 sh\nwaiting=queued\n", 2, "memory=0"},
		{"waiting with no reason", "n=1\nwaiting=\n", 2, "waiting="},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseSample([]byte(tc.data))
			want := fmt.Sprintf("pulse line %d %q", tc.line, tc.text)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("ParseSample(%q) error = %v, want an error naming %s", tc.data, err, want)
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		for data, what := range map[string]string{
			"memory=1024\n":            "no n line",
			"n=1\n":                    "neither a waiting line nor a memory line",
			"n=1\nproc=4 13 2500 sh\n": "neither a waiting line nor a memory line",
		} {
			_, err := ParseSample([]byte(data))
			if err == nil || !strings.Contains(err.Error(), what) {
				t.Errorf("ParseSample(%q) error = %v, want an error saying %s", data, err, what)
			}
		}
	})
}
