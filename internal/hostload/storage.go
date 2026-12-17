package hostload

import (
	"io/fs"
	"strings"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const diskFields = 14
const microsPerSecond = 1e6

// Read whole devices, excluding partitions and virtual layers which double count IO.
func storageFiles(root fs.FS, files map[string][]byte) {
	diskData, readErr := fs.ReadFile(root, "proc/diskstats")
	if readErr != nil {
		diskData = nil
	}
	for line := range strings.Lines(string(diskData)) {
		f := strings.Fields(line)
		if len(f) < diskFields || strings.Contains(f[2], "/") {
			continue
		}
		if _, err := fs.Stat(root, "sys/block/"+f[2]+"/device"); err == nil {
			files["disks"] = append(files["disks"], line...)
		}
	}
	cg, cgErr := fs.ReadFile(root, "proc/self/cgroup")
	if cgErr != nil {
		return
	}
	for line := range strings.Lines(string(cg)) {
		name, ok := strings.CutPrefix(strings.TrimSpace(line), "0::/")
		if ok && name != "" && fs.ValidPath(name) {
			if data, err := fs.ReadFile(root, "sys/fs/cgroup/"+name+"/io.pressure"); err == nil {
				files["node_io"] = data
			}
		}
	}
}

func storage(sample, prev *fleetv1.FleetSample, files map[string][]byte) {
	if data := files["node_io"]; len(data) > 0 {
		sample.NodeIo = psi(sample, "node_io", data)
	}
	for line := range strings.Lines(string(files["disks"])) {
		d := diskCounters(strings.Fields(line))
		if d == nil {
			continue
		}
		sample.Disks = append(sample.Disks, d)
		for _, old := range prev.GetDisks() {
			if old.GetDevice() == d.Device {
				diskWindow(d, old, sample.GetIntervalUsec())
				break
			}
		}
	}
}

func diskCounters(f []string) *fleetv1.FleetDisk {
	if len(f) < diskFields {
		return nil
	}
	var c [10]uint64
	for i := range c {
		n := number(f[3+i])
		if n == nil {
			return nil
		}
		c[i] = *n
	}
	return &fleetv1.FleetDisk{
		Device:        strings.Join(f[:3], ":"),
		Operations:    c[0] + c[4],
		Sectors:       c[2] + c[6],
		ServiceMillis: c[3] + c[7],
		InFlight:      c[8],
		BusyMillis:    c[9],
	}
}

func diskWindow(d, old *fleetv1.FleetDisk, usec int64) {
	if usec <= 0 || d.BusyMillis < old.BusyMillis || d.Sectors < old.Sectors || d.Operations < old.Operations ||
		d.ServiceMillis < old.ServiceMillis {
		return
	}
	seconds := float64(usec) / microsPerSecond
	d.BusyPercent = proto.Float64(float64(d.BusyMillis-old.BusyMillis) / 10 / seconds)
	d.BytesPerSecond = proto.Float64(float64(d.Sectors-old.Sectors) * 512 / seconds)
	if n := d.Operations - old.Operations; n > 0 {
		d.MeanMillis = proto.Float64(float64(d.ServiceMillis-old.ServiceMillis) / float64(n))
	}
}
