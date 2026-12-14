package hostexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
)

// ProcessDirectory reads a live process's working directory and start tick
// on the supplied host. Check the incarnation on both sides of the cwd lookup
// so that PID reuse cannot bind another process's directory to the caller.
func ProcessDirectory(ctx context.Context, host Files, pid int) (string, int64, error) {
	if pid <= 0 {
		return "", 0, errors.New("hostexec: invalid process id")
	}
	dir := fmt.Sprintf("/proc/%d", pid)
	start := func() (int64, error) {
		data, err := host.ReadFile(ctx, dir+"/stat")
		if err != nil {
			return 0, fmt.Errorf("hostexec: read process stat: %w", err)
		}
		end := bytes.LastIndexByte(data, ')')
		fields := bytes.Fields(data[end+1:])
		if end < 0 || len(fields) <= startIndex || string(fields[0]) == "Z" {
			return 0, errors.New("hostexec: cannot verify live process")
		}
		ticks, err := strconv.ParseInt(string(fields[startIndex]), 10, 64)
		if err != nil || ticks <= 0 {
			return 0, errors.New("hostexec: invalid process start tick")
		}
		return ticks, nil
	}
	before, err := start()
	if err != nil {
		return "", 0, err
	}
	cwd, err := host.EvalSymlinks(ctx, dir+"/cwd")
	if err != nil {
		return "", 0, fmt.Errorf("hostexec: resolve process directory: %w", err)
	}
	after, err := start()
	if err != nil {
		return "", 0, err
	}
	if before != after {
		return "", 0, errors.New("hostexec: process incarnation changed")
	}
	return cwd, before, nil
}
