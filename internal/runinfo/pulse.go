package runinfo

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// PulseEnv is the environment variable that names the file a run's one pulse sample is written to, in the format
// ParseSample reads. The file holds one sample, replaced whole each time a sample is taken, and not a log of them.
const PulseEnv = "ORRERY_RUN_PULSE"

// SampleProcess is one process of a run's scope as a sample saw it: its pid, its age in seconds at the sample, its CPU
// time in microseconds and its name.
type SampleProcess struct {
	PID     int64
	AgeSec  int64
	CPUUsec int64
	Name    string
}

// Sample is one pulse sample of a run. N is the sample's count, which rises with each sample. A run whose command has
// not started has Waiting, why it has not started, and no memory or processes. A run whose command has started has
// MemoryBytes, the bytes of its command's scope, and one entry in Processes for each of its processes. A sample with an
// io line has HasIO, IOBytes, the bytes the scope's processes have moved since the command started, and IOUnreadable,
// the number of its processes whose I/O could not be read; a sample with no io line has HasIO false.
type Sample struct {
	Signal       *fleetv1.FleetPulse
	N            int64
	Waiting      string
	MemoryBytes  int64
	Processes    []SampleProcess
	IOBytes      int64
	IOUnreadable int64
	HasIO        bool
}

// ParseSample reads the pulse sample in data and returns it.
//
// The file is one key=value pair per line, with these keys:
//
//	n        the sample's count, a non-negative integer that rises with each sample
//	waiting  why the run's command has not started; a waiting line with no reason is an error
//	memory   the bytes of the command's scope, a non-negative integer
//	proc     one process of the scope: its pid, its age in seconds at the sample, its CPU time in microseconds and
//	         its name, which is the rest of the line and may hold spaces
//	io       the bytes the scope's processes have moved since the command started, and the number of them whose I/O
//	         could not be read: two non-negative integers, separated by a space
//
// A sample has an n line and either a waiting line or a memory line. It may have proc lines and an io line only beside a
// memory line, one proc line for each process, and a waiting line may not be beside a memory, proc or io line. A later
// memory, io or n line replaces an earlier one. Blank lines and unknown keys are ignored, and so is a line with no equals
// sign. A line that is not what its key needs is an error naming its line number and the line, and so is a sample that
// has no n line, or neither a waiting line nor a memory line.
func ParseSample(data []byte) (Sample, error) {
	var reader sampleReader
	for index, raw := range strings.Split(string(data), "\n") {
		if err := reader.line(index+1, strings.TrimSpace(raw)); err != nil {
			return Sample{}, err
		}
	}
	return reader.finish()
}

// sampleReader collects the lines of one pulse sample as ParseSample reads them.
type sampleReader struct {
	sample     Sample
	processes  []SampleProcess
	hasN       bool
	hasWaiting bool
	hasMemory  bool
	// first is the first memory, proc or io line, the one a waiting line may not be beside.
	first *sampleLine
}

// sampleLine is a line of a pulse sample: its number, its text and its key.
type sampleLine struct {
	number int
	text   string
	key    string
}

// line reads the line numbered number, whose trimmed text is text. A line with no equals sign, and a key no sample has,
// is ignored.
func (r *sampleReader) line(number int, text string) error {
	key, value, ok := strings.Cut(text, "=")
	if !ok {
		return nil
	}
	key = strings.TrimSpace(key)
	value = strings.TrimSpace(value)
	switch key {
	case "signal":
		r.sample.Signal = new(fleetv1.FleetPulse)
		if err := protojson.Unmarshal([]byte(value), r.sample.Signal); err != nil {
			return sampleLineError(number, text, fmt.Errorf("signal: %w", err))
		}
		if !validScope(r.sample.Signal.Scope) || !validProgress(r.sample.Signal.Progress) {
			return sampleLineError(number, text, errors.New("invalid pulse measurement"))
		}
	case "n":
		return r.count(number, text, value)
	case "waiting":
		return r.waiting(number, text, value)
	case "memory":
		return r.memory(number, text, value)
	case "proc":
		return r.proc(number, text, value)
	case "io":
		return r.io(number, text, value)
	}
	return nil
}

// count reads an n line's value as the sample's count.
func (r *sampleReader) count(number int, text, value string) error {
	count, err := nonNegative(value)
	if err != nil {
		return sampleLineError(number, text, fmt.Errorf("n: %w", err))
	}
	r.sample.N = count
	r.hasN = true
	return nil
}

// waiting reads a waiting line's value as why the command has not started.
func (r *sampleReader) waiting(number int, text, value string) error {
	if value == "" {
		return sampleLineError(number, text, errors.New("waiting names no reason"))
	}
	r.sample.Waiting = value
	r.hasWaiting = true
	return nil
}

// memory reads a memory line's value as the bytes of the command's scope.
func (r *sampleReader) memory(number int, text, value string) error {
	bytes, err := nonNegative(value)
	if err != nil {
		return sampleLineError(number, text, fmt.Errorf("memory: %w", err))
	}
	r.sample.MemoryBytes = bytes
	r.hasMemory = true
	r.noteStarted(number, text, "memory")
	return nil
}

// proc reads a proc line's value as one process of the scope.
func (r *sampleReader) proc(number int, text, value string) error {
	process, err := parseProcess(value)
	if err != nil {
		return sampleLineError(number, text, err)
	}
	r.processes = append(r.processes, process)
	r.noteStarted(number, text, "proc")
	return nil
}

// ioFields is the number of fields an io line's value holds: the bytes moved and the count of unreadable processes.
const ioFields = 2

// io reads an io line's value as the bytes the scope's processes have moved and the number of them whose I/O could not
// be read: exactly two fields, each a non-negative integer.
func (r *sampleReader) io(number int, text, value string) error {
	fields := strings.Fields(value)
	if len(fields) != ioFields {
		return sampleLineError(number, text, errors.New("an io line needs two fields: bytes and unreadable count"))
	}
	bytes, err := nonNegative(fields[0])
	if err != nil {
		return sampleLineError(number, text, fmt.Errorf("bytes: %w", err))
	}
	unreadable, err := nonNegative(fields[1])
	if err != nil {
		return sampleLineError(number, text, fmt.Errorf("unreadable: %w", err))
	}
	r.sample.IOBytes = bytes
	r.sample.IOUnreadable = unreadable
	r.sample.HasIO = true
	r.noteStarted(number, text, "io")
	return nil
}

// noteStarted records the line as the first memory, proc or io line, when none is recorded yet.
func (r *sampleReader) noteStarted(number int, text, key string) {
	if r.first == nil {
		r.first = &sampleLine{number: number, text: text, key: key}
	}
}

// finish returns the sample the lines read, or the error for what it lacks or holds beside a waiting line.
func (r *sampleReader) finish() (Sample, error) {
	if !r.hasN {
		return Sample{}, errors.New("runinfo: pulse sample has no n line")
	}
	if r.hasWaiting && r.first != nil {
		return Sample{}, sampleLineError(r.first.number, r.first.text,
			fmt.Errorf("a %s line beside a waiting line", r.first.key))
	}
	if !r.hasWaiting && !r.hasMemory {
		return Sample{}, errors.New("runinfo: pulse sample has neither a waiting line nor a memory line")
	}
	r.sample.Processes = r.processes
	return r.sample, nil
}

// parseProcess reads the value of a proc line: a pid, an age in seconds, a CPU time in microseconds, and the name that
// is the rest of the value.
func parseProcess(value string) (SampleProcess, error) {
	fields, name, ok := splitProcess(value)
	if !ok {
		return SampleProcess{}, errors.New("a proc line needs four fields: pid, age in seconds, cpu_usec and name")
	}
	pid, err := nonNegative(fields[0])
	if err != nil {
		return SampleProcess{}, fmt.Errorf("pid: %w", err)
	}
	age, err := nonNegative(fields[1])
	if err != nil {
		return SampleProcess{}, fmt.Errorf("age: %w", err)
	}
	cpu, err := nonNegative(fields[2])
	if err != nil {
		return SampleProcess{}, fmt.Errorf("cpu_usec: %w", err)
	}
	return SampleProcess{PID: pid, AgeSec: age, CPUUsec: cpu, Name: name}, nil
}

// splitProcess splits the value of a proc line into its first three fields and the name the rest of it holds. It
// reports false when the value has fewer than four fields, a name counting as the fourth.
func splitProcess(value string) ([]string, string, bool) {
	var fields []string
	rest := value
	for range 3 {
		rest = strings.TrimLeft(rest, " \t")
		end := strings.IndexAny(rest, " \t")
		if end < 0 {
			return nil, "", false
		}
		fields = append(fields, rest[:end])
		rest = rest[end:]
	}
	name := strings.TrimLeft(rest, " \t")
	return fields, name, name != ""
}

// nonNegative reads value as a non-negative integer. It is an error when value is not an integer or is negative.
func nonNegative(value string) (int64, error) {
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("not an integer: %w", err)
	}
	if number < 0 {
		return 0, fmt.Errorf("%d is negative", number)
	}
	return number, nil
}

// sampleLineError is the error for the line of a pulse sample, numbered number and read as line, that err describes.
func sampleLineError(number int, line string, err error) error {
	return fmt.Errorf("runinfo: pulse line %d %q: %w", number, line, err)
}
