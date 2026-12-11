package runinfo

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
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
// MemoryBytes, the bytes of its command's scope, and one entry in Processes for each of its processes.
type Sample struct {
	N           int64
	Waiting     string
	MemoryBytes int64
	Processes   []SampleProcess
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
//
// A sample has an n line and either a waiting line or a memory line. It may have proc lines only beside a memory line,
// one for each process, and a waiting line may not be beside a memory or proc line. A later memory or n line replaces
// an earlier one. Blank lines and unknown keys are ignored, and so is a line with no equals sign. A line that is not
// what its key needs is an error naming its line number and the line, and so is a sample that has no n line, or neither
// a waiting line nor a memory line.
func ParseSample(data []byte) (Sample, error) {
	var (
		sample     Sample
		processes  []SampleProcess
		hasN       bool
		hasWaiting bool
		hasMemory  bool
		// first is the first memory or proc line, the one a waiting line may not be beside.
		first *sampleLine
	)
	for index, raw := range strings.Split(string(data), "\n") {
		number := index + 1
		line := strings.TrimSpace(raw)
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "n":
			n, err := nonNegative(value)
			if err != nil {
				return Sample{}, sampleLineError(number, line, fmt.Errorf("n: %w", err))
			}
			sample.N = n
			hasN = true
		case "waiting":
			if value == "" {
				return Sample{}, sampleLineError(number, line, errors.New("waiting names no reason"))
			}
			sample.Waiting = value
			hasWaiting = true
		case "memory":
			bytes, err := nonNegative(value)
			if err != nil {
				return Sample{}, sampleLineError(number, line, fmt.Errorf("memory: %w", err))
			}
			sample.MemoryBytes = bytes
			hasMemory = true
			first = firstLine(first, sampleLine{number, line, "memory"})
		case "proc":
			process, err := parseProcess(value)
			if err != nil {
				return Sample{}, sampleLineError(number, line, err)
			}
			processes = append(processes, process)
			first = firstLine(first, sampleLine{number, line, "proc"})
		}
	}
	if !hasN {
		return Sample{}, errors.New("runinfo: pulse sample has no n line")
	}
	if hasWaiting && first != nil {
		return Sample{}, sampleLineError(first.number, first.text, fmt.Errorf("a %s line beside a waiting line", first.key))
	}
	if !hasWaiting && !hasMemory {
		return Sample{}, errors.New("runinfo: pulse sample has neither a waiting line nor a memory line")
	}
	sample.Processes = processes
	return sample, nil
}

// sampleLine is a line of a pulse sample: its number, its text and its key.
type sampleLine struct {
	number int
	text   string
	key    string
}

// firstLine returns first when one is already found, else next: the first line of its kind a sample has.
func firstLine(first *sampleLine, next sampleLine) *sampleLine {
	if first != nil {
		return first
	}
	return &next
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
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, err
	}
	if n < 0 {
		return 0, fmt.Errorf("%d is negative", n)
	}
	return n, nil
}

// sampleLineError is the error for the line of a pulse sample, numbered number and read as line, that err describes.
func sampleLineError(number int, line string, err error) error {
	return fmt.Errorf("runinfo: pulse line %d %q: %w", number, line, err)
}
