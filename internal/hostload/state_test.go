package hostload

import (
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joshsymonds/orrery/internal/grants"
)

// testSlice is the gate slice of uid 1000 on a host, relative to the root of its filesystem.
const testSlice = "sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/app.slice/app-orrerygates.slice"

// admitFiles returns the files of a host with PSI: a memory pressure file whose some line has avg10 2.50 and whose
// full line differs, a meminfo of 1000 kB total and 250 kB available, and the gate slice with two scopes and a unit
// that is not a scope under it.
func admitFiles() fstest.MapFS {
	pressure := "some avg10=2.50 avg60=0.07 avg300=0.05 total=123456\n" +
		"full avg10=0.10 avg60=0.00 avg300=0.00 total=654\n"
	cpuStat := "usage_usec 987654\nuser_usec 800000\nsystem_usec 187654\n"
	return fstest.MapFS{
		"proc/pressure/memory":                      {Data: []byte(pressure)},
		"proc/meminfo":                              {Data: []byte(meminfo(1000, 250))},
		testSlice + "/cpu.stat":                     {Data: []byte(cpuStat)},
		testSlice + "/memory.current":               {Data: []byte("734003200\n")},
		testSlice + "/cgroup.procs":                 {Data: []byte("")},
		testSlice + "/run-u11.scope/memory.current": {Data: []byte("402653184\n")},
		testSlice + "/run-u12.scope/memory.current": {Data: []byte("100663296\n")},
		testSlice + "/run-u13.slice/memory.current": {Data: []byte("5\n")},
	}
}

// admitState returns the state admitFiles describes, read over 4 CPUs.
func admitState() grants.HostState {
	return grants.HostState{
		PressureSomeAvg10: 2.5,
		PressureRead:      true,
		MemTotal:          1000 * 1024,
		MemAvailable:      250 * 1024,
		CPUs:              4,
		GateSliceCPUUsec:  987654,
		GateSliceMemory:   734003200,
		Scopes: map[string]uint64{
			"run-u11.scope": 402653184,
			"run-u12.scope": 100663296,
		},
	}
}

func TestAdmitWhenItFitsReadsState(t *testing.T) {
	t.Parallel()
	got, err := ReadState(admitFiles(), testSlice, 4)
	if err != nil {
		t.Fatalf("ReadState: %v", err)
	}
	if want := admitState(); !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadState = %+v, want %+v", got, want)
	}
}

func TestAdmitWhenItFitsWithoutPSI(t *testing.T) {
	t.Parallel()
	fsys := admitFiles()
	delete(fsys, "proc/pressure/memory")
	got, err := ReadState(fsys, testSlice, 4)
	if err != nil {
		t.Fatalf("ReadState on a host without PSI: %v", err)
	}
	want := admitState()
	want.PressureSomeAvg10 = 0
	want.PressureRead = false
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadState = %+v, want %+v", got, want)
	}
}

func TestAdmitWhenItFitsMissingSlice(t *testing.T) {
	t.Parallel()
	fsys := admitFiles()
	for name := range fsys {
		if strings.HasPrefix(name, testSlice) {
			delete(fsys, name)
		}
	}
	got, err := ReadState(fsys, testSlice, 4)
	if err != nil {
		t.Fatalf("ReadState with no gate slice: %v", err)
	}
	want := admitState()
	want.GateSliceCPUUsec = 0
	want.GateSliceMemory = 0
	want.Scopes = map[string]uint64{}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadState = %+v, want %+v", got, want)
	}
}

func TestAdmitWhenItFitsRefusesMalformed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		edit func(fstest.MapFS)
		cpus int
		want string
	}{
		{
			name: "pressure avg10 not a number",
			edit: func(fsys fstest.MapFS) {
				fsys["proc/pressure/memory"] = &fstest.MapFile{Data: []byte("some avg10=lots avg60=0.07\n")}
			},
			cpus: 4,
			want: "proc/pressure/memory",
		},
		{
			name: "pressure without a some line",
			edit: func(fsys fstest.MapFS) {
				fsys["proc/pressure/memory"] = &fstest.MapFile{Data: []byte("full avg10=0.00 avg60=0.00\n")}
			},
			cpus: 4,
			want: "proc/pressure/memory",
		},
		{
			name: "cpu.stat usage_usec not a number",
			edit: func(fsys fstest.MapFS) {
				fsys[testSlice+"/cpu.stat"] = &fstest.MapFile{Data: []byte("usage_usec lots\n")}
			},
			cpus: 4,
			want: "cpu.stat",
		},
		{
			name: "cpu.stat without usage_usec",
			edit: func(fsys fstest.MapFS) {
				fsys[testSlice+"/cpu.stat"] = &fstest.MapFile{Data: []byte("user_usec 5\n")}
			},
			cpus: 4,
			want: "usage_usec",
		},
		{
			name: "cpu.stat missing from the slice",
			edit: func(fsys fstest.MapFS) {
				delete(fsys, testSlice+"/cpu.stat")
			},
			cpus: 4,
			want: "cpu.stat",
		},
		{
			name: "slice memory.current not a number",
			edit: func(fsys fstest.MapFS) {
				fsys[testSlice+"/memory.current"] = &fstest.MapFile{Data: []byte("lots\n")}
			},
			cpus: 4,
			want: "memory.current",
		},
		{
			name: "scope memory.current is a directory",
			edit: func(fsys fstest.MapFS) {
				delete(fsys, testSlice+"/run-u11.scope/memory.current")
				fsys[testSlice+"/run-u11.scope/memory.current/cgroup.procs"] = &fstest.MapFile{Data: []byte("")}
			},
			cpus: 4,
			want: "run-u11.scope/memory.current",
		},
		{
			name: "cpus of 0",
			cpus: 0,
			want: "cpus",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fsys := admitFiles()
			if tc.edit != nil {
				tc.edit(fsys)
			}
			_, err := ReadState(fsys, testSlice, tc.cpus)
			if err == nil {
				t.Fatalf("ReadState succeeded, want an error naming %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ReadState error = %q, want it to name %q", err, tc.want)
			}
		})
	}
}

func TestAdmitWhenItFitsGateSliceDir(t *testing.T) {
	t.Parallel()
	if got := GateSliceDir(1000); got != testSlice {
		t.Fatalf("GateSliceDir(1000) = %q, want %q", got, testSlice)
	}
}
