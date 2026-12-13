package holder

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/joshsymonds/orrery/internal/runinfo"
)

// PulseFileName is the file in a holder's directory that a gate's runner writes its pulse sample to, in the format
// runinfo.ParseSample reads. The runner replaces the file whole each time it takes a sample, and the holder reads it
// once each liveEvery.
const PulseFileName = "pulse"

// pulseReport reads the samples a gate's runner reports to PulseFileName in the holder's directory. A sample is new
// when its count is higher than the count of the newest sample read before it. Its zero value is ready to read, with
// no sample read yet.
type pulseReport struct {
	path string
	// seen is whether a sample has been read, and last is the count of the newest sample read.
	seen bool
	last int64
}

// read reads the file. It returns the sample and true when the sample is new. It returns false and no error when the
// file is missing or holds no new sample. It returns false and an error when the file is malformed, which reads as no
// sample.
func (r *pulseReport) read() (runinfo.Sample, bool, error) {
	data, err := os.ReadFile(filepath.Clean(r.path))
	if errors.Is(err, fs.ErrNotExist) {
		return runinfo.Sample{}, false, nil
	}
	if err != nil {
		return runinfo.Sample{}, false, fmt.Errorf("holder: read %s: %w", PulseFileName, err)
	}
	sample, err := runinfo.ParseSample(data)
	if err != nil {
		return runinfo.Sample{}, false, fmt.Errorf("holder: %s: %w", PulseFileName, err)
	}
	if r.seen && sample.N <= r.last {
		return runinfo.Sample{}, false, nil
	}
	r.seen, r.last = true, sample.N
	return sample, true, nil
}

// reportedObservation returns the observation a new sample of the runner's gives. Its arrival time and the child's
// output are left to observePulse. A started sample gives its processes, with their ages and CPU times, its memory and,
// with an io line, its byte total and unreadable count. A waiting sample gives only its reason.
func reportedObservation(sample runinfo.Sample) pulseObservation {
	procs := make([]sampledProc, 0, len(sample.Processes))
	for _, p := range sample.Processes {
		procs = append(procs, sampledProc{
			pid:     int(p.PID),
			name:    p.Name,
			ageUsec: p.AgeSec * usecPerSecond,
			cpuUsec: p.CPUUsec,
		})
	}
	return pulseObservation{
		reported: true, signal: sample.Signal,
		procs:        procs,
		memory:       sample.MemoryBytes,
		hasIO:        sample.HasIO,
		ioBytes:      sample.IOBytes,
		ioUnreadable: sample.IOUnreadable,
		waiting:      sample.Waiting,
	}
}

// pulseSampling is a gate child's pulse as its holder takes it each tick. The samples the child's runner reports are
// read from PulseFileName. The holder's own sampler of the child's scope takes the samples until the first one is read,
// and the reported samples replace it from then on. A holder with no scope has no sampler, and publishes a pulse only
// once a sample is read.
type pulseSampling struct {
	report pulseReport
	// scope samples the child's scope, and is nil for a holder with no scope of its own.
	scope  *pulseSampler
	logger *slog.Logger
}

// take takes the tick's pulse sample of child, at at. A new sample the runner reported is observed in place of the
// holder's own scope, and gives the child its pulse when it has none yet. A malformed file is logged and read as no
// sample. Until a sample has been read, the holder's own scope is sampled, when the holder has one. It returns the
// error of that sample.
func (p *pulseSampling) take(child *Child, at time.Time) error {
	if p.scope != nil && p.scope.tree {
		return p.scope.sample(child, at)
	}
	sample, fresh, err := p.report.read()
	if err != nil {
		p.logger.Warn("holder: read the runner's pulse sample", "err", err)
	}
	if fresh {
		if child.pulse == nil {
			child.pulse = &pulseTracker{}
		}
		child.observePulse(at, reportedObservation(sample))
		return nil
	}
	if p.report.seen || p.scope == nil {
		return nil
	}
	return p.scope.sample(child, at)
}
