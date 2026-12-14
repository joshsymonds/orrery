package holder

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// LiveFileName is the file a holder writes a running gate child's output to, in its directory, while the child runs.
const LiveFileName = "live.json"

// liveEvery is how often, on the holder's clock, a holder writes a running gate child's output to LiveFileName.
const liveEvery = time.Second

// liveTailBytes is the newest bytes of each of the child's streams a live write carries.
const liveTailBytes = 8 << 10

// MaxPulseProcesses bounds the processes a Pulse lists.
const MaxPulseProcesses = 20

// PulseProcess is one process of a running gate's scope, as a pulse sample saw it.
type PulseProcess struct {
	// Name is the process's name.
	Name string `json:"name"`
	// AgeUsec is the process's age in microseconds at the sample.
	AgeUsec int64 `json:"ageUsec"`
	// CPUUsec is the process's CPU time in microseconds.
	CPUUsec int64 `json:"cpuUsec"`
}

// Pulse is a running gate's pulse as its holder publishes it in LiveFileName: how long the run has stalled, the longest
// stall that ended before it, what the run waits for, and what its scope has used and printed.
type Pulse struct {
	Signal *fleetv1.FleetPulse `json:"signal,omitempty"`
	// StallUsec is the current stall in microseconds.
	StallUsec int64 `json:"stallUsec"`
	// LongestEarlierStallUsec is the longest stall in microseconds that ended before the current one.
	LongestEarlierStallUsec int64 `json:"longestEarlierStallUsec"`
	// StallPointUsec is the stall point the holder was launched with, in microseconds. Zero for none.
	StallPointUsec int64 `json:"stallPointUsec,omitempty"`
	// StallPointRuns is the count of passing runs the stall point is read from.
	StallPointRuns int `json:"stallPointRuns,omitempty"`
	// SampledAt is when the newest sample came, on the holder's clock.
	SampledAt time.Time `json:"sampledAt"`
	// WaitingFor names what the run waits for. It is set only while its command has not started.
	WaitingFor string `json:"waitingFor,omitempty"`
	// WaitingSince is when the run began waiting for WaitingFor. It is set only while its command has not started.
	WaitingSince time.Time `json:"waitingSince,omitzero"`
	// CPUMinuteUsec is the CPU time in microseconds the scope used over the last minute.
	CPUMinuteUsec int64 `json:"cpuMinuteUsec"`
	// IOMinuteBytes is the bytes the scope's processes read and wrote over the last minute.
	IOMinuteBytes int64 `json:"ioMinuteBytes"`
	// IOUnreadable is the number of the scope's processes whose /proc/<pid>/io could not be read at the newest sample. It
	// is zero, and absent from the file, when every process could be read.
	IOUnreadable int `json:"ioUnreadable,omitempty"`
	// MemoryBytes is the scope's memory in bytes.
	MemoryBytes int64 `json:"memoryBytes"`
	// OutputBytes is the number of output bytes the run has written so far.
	OutputBytes int64 `json:"outputBytes"`
	// OutputAt is when output last came.
	OutputAt time.Time `json:"outputAt"`
	// ProcessCount is the number of processes in the scope.
	ProcessCount int `json:"processCount"`
	// Processes lists the scope's processes, at most MaxPulseProcesses of them.
	Processes []PulseProcess `json:"processes"`
}

// LiveOutput is a running gate child's output as its holder publishes it in LiveFileName: the newest bytes of its stdout
// and of its stderr, the total bytes each stream has carried so far, the key lines of both so far, the time of the write
// on the holder's clock, and the child's pulse. Pulse is nil, and absent from the file, for a holder with no scope of its
// own; a holder with one publishes a Pulse with each write, sampled on the same tick.
type LiveOutput struct {
	Stdout      string    `json:"stdout"`
	StdoutBytes int64     `json:"stdoutBytes"`
	Stderr      string    `json:"stderr"`
	StderrBytes int64     `json:"stderrBytes"`
	KeyLines    []string  `json:"keyLines"`
	At          time.Time `json:"at"`
	Pulse       *Pulse    `json:"pulse,omitempty"`
}

// ParseLive decodes the JSON form of a LiveOutput, as LiveFileName holds it.
func ParseLive(data []byte) (LiveOutput, error) {
	var live LiveOutput
	if err := json.Unmarshal(data, &live); err != nil {
		return LiveOutput{}, fmt.Errorf("holder: parse %s: %w", LiveFileName, err)
	}
	return live, nil
}

// writeLive replaces LiveFileName in dir with live. It writes the JSON form to a temporary file in dir and renames that
// over LiveFileName, so a reader sees either the previous file or the new one, never a partial one. The temporary file
// is removed when the write fails.
func writeLive(dir string, live LiveOutput) error {
	data, err := json.Marshal(live)
	if err != nil {
		return fmt.Errorf("holder: encode %s: %w", LiveFileName, err)
	}
	tmp, err := os.CreateTemp(dir, LiveFileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("holder: create temporary %s: %w", LiveFileName, err)
	}
	tmpPath := tmp.Name()
	err = writeAndClose(tmp, data)
	if err == nil {
		err = os.Rename(tmpPath, filepath.Join(dir, LiveFileName))
	}
	if err != nil {
		if rmErr := os.Remove(tmpPath); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = errors.Join(err, rmErr)
		}
		return fmt.Errorf("holder: write %s: %w", LiveFileName, err)
	}
	return nil
}

// writeAndClose writes data to f and closes it, and joins the errors of both.
func writeAndClose(f *os.File, data []byte) error {
	_, err := f.Write(data)
	return errors.Join(err, f.Close())
}
