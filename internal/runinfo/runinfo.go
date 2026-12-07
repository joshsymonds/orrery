// Package runinfo reads the machine information a process run writes to the file Env names: the machine the run ran on,
// its instance, and the machine's load when the run started and when it ended. The engine records it with the run.
package runinfo

import (
	"fmt"
	"strconv"
	"strings"
)

// Env is the environment variable that names the file a run writes its machine information to, in the format Parse
// reads.
const Env = "ORRERY_RUN_INFO"

// ReportEnv is the environment variable that names the file a gate's command writes its test report to, in the format
// the gate's [reports.<gate>] declaration in the project file gives.
const ReportEnv = "ORRERY_GATE_REPORT"

// Info is the machine information a run reported. A load is nil when the run did not report it.
//
// Machine is the machine's name and Instance its instance. LoadStart and LoadEnd are the one-minute load average at the
// start and at the end of the run, as a percent of the machine's CPUs: the same figure internal/hostload.Read computes
// as LoadPercent.
type Info struct {
	Machine   string
	Instance  string
	LoadStart *float64
	LoadEnd   *float64
}

// Parse reads the machine information in data and returns it.
//
// The file is one key=value pair per line, with these keys:
//
//	machine     the machine's name
//	instance    the machine's instance
//	load_start  the one-minute load at the start of the run, as a percent of the machine's CPUs
//	load_end    the one-minute load at the end of the run, as a percent of the machine's CPUs
//
// A load is a number, the same figure hostload.Read computes as LoadPercent. A later line for a key replaces an earlier
// one. Blank lines and unknown keys are ignored. A load that is not a number is an error.
func Parse(data []byte) (Info, error) {
	var info Info
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "machine":
			info.Machine = value
		case "instance":
			info.Instance = value
		case "load_start", "load_end":
			load, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return Info{}, fmt.Errorf("runinfo: %s: %w", key, err)
			}
			if key == "load_start" {
				info.LoadStart = &load
			} else {
				info.LoadEnd = &load
			}
		}
	}
	return info, nil
}
