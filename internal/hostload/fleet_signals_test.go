package hostload

import (
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR3_LinuxCounters(t *testing.T) {
	at := time.Unix(1800000000, 0)
	root := fstest.MapFS{
		bootFile:            {Data: []byte("boot-A\n")},
		statFile:            {Data: []byte("cpu 10 0 0 70 20 0 0 0 3 0\n")},
		"proc/meminfo":      {Data: []byte("MemTotal: 1024 kB\nMemAvailable: 500 kB\n")},
		"proc/pressure/cpu": {Data: []byte("some avg10=1 avg60=2\nfull avg10=0 avg60=4\n")},
		pressureFile:        {Data: []byte("some avg10=5 avg60=6\nfull avg10=7 avg60=8\n")},
		"proc/pressure/io":  {Data: []byte("some avg10=9 avg60=10\nfull avg10=11 avg60=12\n")},
		"proc/vmstat":       {Data: []byte("oom_kill 3\n")},
		netFile: {
			Data: []byte(" eth0: 100 1 0 0 0 0 0 0 70 0\n"),
		},
		tcpFile: {Data: []byte("Tcp: RetransSegs InSegs\nTcp: 8 555\n")},
	}
	var reader Linux
	read := func(raw fleet.RawSample, prev *fleetv1.FleetSample) *fleetv1.FleetSample {
		s, err := reader.Normalize(raw, prev)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	raw := NodeFiles(root, "box", at, 8)
	firstSample := read(raw, nil)
	if firstSample.BusyCores != nil || firstSample.Network[0].RxBytesPerSecond != nil ||
		firstSample.Missing[busyPath] != "first sample" {
		t.Fatal(firstSample)
	}
	root[statFile].Data = []byte("cpu 35 0 0 130 35 0 0 0 13 0\n")
	root[netFile].Data = []byte(" eth0: 300 0 0 0 0 0 0 0 70\n")
	root[tcpFile].Data = []byte("Tcp: RetransSegs InSegs\nTcp: 12 666\n")
	raw = NodeFiles(root, "box", at.Add(2*time.Second), 8)
	raw.Files[nvidiaSMI] = []byte("GPU-B, N/A, 100, 45\nGPU-A, 50, 200, 0\n")
	sample := read(raw, firstSample)
	if sample.GetBusyCores() != 2 || sample.GetAvailableRamBytes() != 512000 || sample.GetOomKills() != 3 ||
		sample.GetIntervalUsec() != 2000000 {
		t.Fatal(sample)
	}
	for i, p := range []*fleetv1.FleetPressure{sample.Cpu, sample.Memory, sample.Io} {
		for j, v := range []*float64{p.SomeAvg10, p.SomeAvg60, p.FullAvg10, p.FullAvg60} {
			want := float64(4*i + j + 1)
			if want == 3 {
				want = 0
			}
			if v == nil || *v != want {
				t.Fatalf("PSI[%d,%d]=%v want %g", i, j, p, want)
			}
		}
	}
	link := sample.Network[0]
	if link.InterfaceId != "eth0" || link.GetRxBytesPerSecond() != 100 || link.TxBytesPerSecond == nil ||
		*link.TxBytesPerSecond != 0 ||
		sample.Network[1].GetRetransmitsPerSecond() != 2 {
		t.Fatal(sample.Network)
	}
	a, b := sample.Devices[1], sample.Devices[0]
	if a.DeviceId != "GPU-A" || a.GetUtilization() != .5 || a.VramBytes == nil || *a.VramBytes != 0 ||
		b.DeviceId != "GPU-B" ||
		b.Utilization != nil ||
		b.GetVramBytes() != 45<<20 ||
		b.GetVramTotalBytes() != 100<<20 {
		t.Fatal(sample.Devices)
	}
	t.Logf(
		"%s %s boot=%s first busy=%s interval=%dus busy=%g cores available=%dB OOM=%d PSI cpu=%v memory=%v io=%v",
		sample.Source,
		sample.Machine.MachineId,
		sample.BootId,
		firstSample.Missing[busyPath],
		sample.GetIntervalUsec(),
		sample.GetBusyCores(),
		sample.GetAvailableRamBytes(),
		sample.GetOomKills(),
		sample.Cpu,
		sample.Memory,
		sample.Io,
	)
	t.Logf(
		"devices %v missing GPU-B utilization=%s network %v",
		sample.Devices,
		sample.Missing["devices.GPU-B.utilization"],
		sample.Network,
	)
	raw.Observed = at
	late := read(raw, sample)
	if late.GetMissing()[busyPath] != "out of order" || late.BusyCores != nil ||
		late.Network[0].RxBytesPerSecond != nil {
		t.Fatal(late)
	}
	raw.Observed = at.Add(4 * time.Second)
	// A remote source may hand the last received (late) row back as predecessor.
	var remote Linux
	afterLate, err := remote.Normalize(raw, late)
	if err != nil || afterLate.Network[0].TxBytesPerSecond != nil || afterLate.IntervalUsec != nil {
		t.Fatalf("late baseline produced a delta: %v err=%v", afterLate, err)
	}
	raw.Files[statFile] = []byte("cpu 5 0 0 10 0")
	raw.Files[netFile] = []byte("eth0: 1 0 0 0 0 0 0 0 110")
	raw.Files["proc/vmstat"] = []byte("oom_kill 0")
	delete(raw.Files, "proc/pressure/io")
	reset := read(raw, sample)
	if reset.BusyCores != nil ||
		!slices.Equal(reset.Reset_, []string{"busy_cores", "oom_kills", "network.eth0.rx_bytes"}) ||
		reset.Network[0].RxBytesPerSecond != nil ||
		reset.Network[0].GetTxBytesPerSecond() != 20 ||
		reset.Io.FullAvg60 != nil ||
		reset.OomKills == nil ||
		*reset.OomKills != 0 {
		t.Fatal(reset)
	}
	t.Logf(
		"late=%s reset=%v TX=%gB/s missing IO=%s measured OOM=%d",
		late.Missing[busyPath],
		reset.Reset_,
		reset.Network[0].GetTxBytesPerSecond(),
		reset.Missing["io.full_avg60"],
		*reset.OomKills,
	)
	testIncarnation(t, raw, reset)
}

func testIncarnation(t *testing.T, raw fleet.RawSample, prior *fleetv1.FleetSample) {
	t.Helper()
	var linux Linux
	raw.Observed = raw.Observed.Add(time.Second)
	raw.BootID = "boot-B"
	reboot, err := linux.Normalize(raw, prior)
	if err != nil || reboot.Network[0].TxBytesPerSecond != nil || !slices.Contains(reboot.Reset_, "identity") {
		t.Fatalf("reboot=%v err=%v", reboot, err)
	}
	raw.Source = "ssh"
	raw.Machine = &fleetv1.FleetMachine{MachineId: "edge", Incarnation: "i-1"}
	raw.Observed = raw.Observed.Add(time.Second)
	raw.Received = raw.Observed.Add(time.Second)
	delete(raw.Files, nvidiaSMI)
	raw.Health = &fleetv1.Health{
		Readings: &fleetv1.HostReadings{
			Sample: &fleetv1.FleetSample{
				Observed: timestamppb.New(raw.Observed),
				Source:   raw.Source,
				Machine:  raw.Machine,
				BootId:   raw.BootID,
				Devices: []*fleetv1.FleetDeviceUsage{
					{DeviceId: "igpu", HeapId: "system", SharedRam: proto.Bool(true), Utilization: proto.Float64(0)},
				},
			},
		},
	}
	integrated, err := linux.Normalize(raw, reboot)
	if err != nil || len(integrated.Devices) != 1 || !integrated.Devices[0].GetSharedRam() ||
		integrated.Devices[0].VramBytes != nil ||
		integrated.Capacity.VramBytes != nil ||
		integrated.Devices[0].Utilization == nil {
		t.Fatalf("integrated=%v err=%v", integrated, err)
	}
	raw.Health = nil
	raw.Observed = raw.Observed.Add(time.Second)
	raw.Machine.Incarnation = "i-2"
	changed, err := linux.Normalize(raw, integrated)
	if err != nil || changed.Network[0].TxBytesPerSecond != nil || changed.BusyCores != nil ||
		len(changed.Reset_) == 0 {
		t.Fatalf("replacement=%v err=%v", changed, err)
	}
	t.Logf(
		"reboot %s->%s reset=%v; %s %s/%s %v VRAM missing=%s; replacement=%s rate present=%t",
		prior.BootId,
		reboot.BootId,
		reboot.Reset_,
		integrated.Source,
		integrated.Machine.MachineId,
		integrated.Machine.Incarnation,
		integrated.Devices[0],
		integrated.Missing["devices.igpu.vram_bytes"],
		changed.Machine.Incarnation,
		changed.Network[0].TxBytesPerSecond != nil,
	)
}
