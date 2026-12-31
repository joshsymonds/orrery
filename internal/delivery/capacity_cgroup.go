package delivery

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
)

// A controller and its workers can share a parent cgroup even if their
// immediate scopes have no limit. Bound both size and headroom at each
// visible level of the unified hierarchy.
func boundedMemory(fsys fs.FS, total, available int64) (int64, int64, error) {
	data, err := fs.ReadFile(fsys, "proc/self/cgroup")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, 0, fmt.Errorf("read worker cgroup: %w", err)
	}
	for line := range strings.Lines(string(data)) {
		name, ok := strings.CutPrefix(strings.TrimSpace(line), "0::/")
		if !ok {
			continue
		}
		const root = "sys/fs/cgroup"
		for dir := filepath.Join(root, filepath.Clean("/"+name)); dir != "sys/fs"; dir = filepath.Dir(dir) {
			total, available, err = groupMemory(fsys, dir, total, available)
			if err != nil {
				return 0, 0, err
			}
		}
	}
	return total, available, nil
}

func groupMemory(fsys fs.FS, dir string, total, available int64) (int64, int64, error) {
	limit, readErr := fs.ReadFile(fsys, filepath.Join(dir, "memory.max"))
	if errors.Is(readErr, fs.ErrNotExist) || strings.TrimSpace(string(limit)) == "max" {
		return total, available, nil
	}
	if readErr != nil {
		return 0, 0, fmt.Errorf("read memory limit: %w", readErr)
	}
	n, parseErr := strconv.ParseInt(strings.TrimSpace(string(limit)), 10, 64)
	if parseErr != nil || n < 0 {
		return 0, 0, errors.New("invalid cgroup memory limit")
	}
	current, readErr := fs.ReadFile(fsys, filepath.Join(dir, "memory.current"))
	if readErr != nil {
		return 0, 0, fmt.Errorf("read cgroup memory use: %w", readErr)
	}
	used, parseErr := strconv.ParseInt(strings.TrimSpace(string(current)), 10, 64)
	if parseErr != nil || used < 0 {
		return 0, 0, errors.New("invalid cgroup memory use")
	}
	total = min(n, total)
	available = min(available, max(n-used, 0))
	return total, available, nil
}
