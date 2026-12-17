package holder

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

type scopeSnapshot struct {
	dir      string
	counters map[string]blockPair
}

type blockPair struct{ read, write uint64 }

func (m memoryCap) blockSnapshot() scopeSnapshot {
	dir, ok := m.dir()
	if !ok {
		return scopeSnapshot{}
	}
	return scopeSnapshot{dir: dir, counters: readBlocks(dir)}
}

func readBlocks(dir string) map[string]blockPair {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	data, err := root.ReadFile("io.stat")
	if root.Close() != nil {
		return nil
	}
	if err != nil {
		return nil
	}
	counters := make(map[string]blockPair)
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		name := fields[0]
		major, minor, ok := strings.Cut(name, ":")
		if !ok {
			return nil
		}
		if _, err = strconv.ParseUint(major, 10, 32); err != nil {
			return nil
		}
		if _, err = strconv.ParseUint(minor, 10, 32); err != nil {
			return nil
		}
		if _, dup := counters[name]; dup {
			return nil
		}
		pair, valid := parseBlockPair(fields[1:])
		if !valid {
			return nil
		}
		counters[name] = pair
	}
	return counters
}

func parseBlockPair(fields []string) (blockPair, bool) {
	const readKey = "rbytes"
	var pair blockPair
	var read, write bool
	for _, field := range fields {
		key, value, _ := strings.Cut(field, "=")
		if key != readKey && key != "wbytes" {
			continue
		}
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil || key == readKey && read || key == "wbytes" && write {
			return pair, false
		}
		if key == readKey {
			pair.read, read = n, true
		} else {
			pair.write, write = n, true
		}
	}
	return pair, read && write
}

// A new device starts at zero. Losing a device invalidates the interval.
func (s scopeSnapshot) finish(limit memoryCap, r *fleetv1.FleetReadings) {
	end := limit.blockSnapshot()
	if end.dir != "" && s.dir == end.dir {
		if v, ok := readCount(filepath.Join(end.dir, "memory.peak")); ok {
			r.ScopeMemoryPeakBytes = proto.Int64(v)
		}
		r.ScopeBlockIo = s.delta(end)
	}
	if len(r.ScopeBlockIo) == 0 {
		if r.Scope == nil {
			r.Scope = new(fleetv1.FleetSample)
		}
		mergeGaps(
			r.Scope,
			&fleetv1.FleetSample{
				Missing: map[string]string{"scope_block_io": "scope counters unavailable or discontinuous"},
			},
		)
	}
}

func (s scopeSnapshot) delta(end scopeSnapshot) []*fleetv1.ScopeBlockIO {
	if s.counters == nil {
		return nil
	}
	for name, p := range s.counters {
		next, ok := end.counters[name]
		if !ok || next.read < p.read || next.write < p.write {
			return nil
		}
	}
	var out []*fleetv1.ScopeBlockIO
	for _, name := range slices.Sorted(maps.Keys(end.counters)) {
		a, b := s.counters[name], end.counters[name]
		out = append(
			out,
			&fleetv1.ScopeBlockIO{Device: name, ReadBytes: b.read - a.read, WriteBytes: b.write - a.write},
		)
	}
	return out
}
