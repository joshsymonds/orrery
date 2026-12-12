package runinfo

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// TestPulseBytesSampleParsesIO checks that an io line beside a memory line is parsed into the sample: the bytes the
// scope's processes have moved, the count of processes whose I/O could not be read, and HasIO.
func TestPulseBytesSampleParsesIO(t *testing.T) {
	t.Parallel()
	data := "n=4\nmemory=2048\nio=5242880 1\nproc=4242 13 2500000 go test\n"
	got, err := ParseSample([]byte(data))
	if err != nil {
		t.Fatalf("ParseSample: %v", err)
	}
	want := Sample{
		N:            4,
		MemoryBytes:  2048,
		IOBytes:      5242880,
		IOUnreadable: 1,
		HasIO:        true,
		Processes:    []SampleProcess{{PID: 4242, AgeSec: 13, CPUUsec: 2500000, Name: "go test"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseSample = %+v, want %+v", got, want)
	}
}

// TestPulseBytesSampleWithoutIOReadsAsBefore checks that a sample with no io line parses as it did before the io key:
// HasIO is false and the io fields are zero, with its memory and processes read as usual.
func TestPulseBytesSampleWithoutIOReadsAsBefore(t *testing.T) {
	t.Parallel()
	data := "n=2\nmemory=1024\nproc=4 1 5 sh\n"
	got, err := ParseSample([]byte(data))
	if err != nil {
		t.Fatalf("ParseSample: %v", err)
	}
	want := Sample{
		N:           2,
		MemoryBytes: 1024,
		Processes:   []SampleProcess{{PID: 4, AgeSec: 1, CPUUsec: 5, Name: "sh"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseSample = %+v, want %+v", got, want)
	}
}

// TestPulseBytesSampleRefusesBadIO checks that an io line which is malformed is refused, and that an io line beside a
// waiting line is refused, each with its line numbered and named in the error.
func TestPulseBytesSampleRefusesBadIO(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		data string
		line int
		text string
	}{
		{"io with one field", "n=1\nmemory=0\nio=5\n", 3, "io=5"},
		{"io with three fields", "n=1\nmemory=0\nio=5 1 2\n", 3, "io=5 1 2"},
		{"io bytes not a number", "n=1\nmemory=0\nio=lots 0\n", 3, "io=lots 0"},
		{"io unreadable negative", "n=1\nmemory=0\nio=5 -1\n", 3, "io=5 -1"},
		{"io beside waiting", "n=1\nwaiting=queued\nio=5 0\n", 3, "io=5 0"},
		{"io before waiting", "n=1\nio=5 0\nwaiting=queued\n", 2, "io=5 0"},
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
}
