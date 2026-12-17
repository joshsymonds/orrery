package hostload

import (
	"testing"
	"testing/fstest"
	"time"
)

func TestStorageWindow(t *testing.T) {
	t.Parallel()
	fs := fstest.MapFS{
		bootFile:                               {Data: []byte("boot")},
		"sys/block/sda/device/model":           {},
		"proc/self/cgroup":                     {Data: []byte("0::/node.scope\n")},
		"sys/fs/cgroup/node.scope/io.pressure": {Data: []byte("some avg10=3.50 avg60=2.00\n")},
	}
	var l Linux
	now := time.Now()
	fs["proc/diskstats"] = &fstest.MapFile{Data: []byte("8 0 sda 1 0 0 0 1 0 0 0 0 0 0")}
	prev, err := l.Normalize(NodeFiles(fs, "host", now, 4), nil)
	if err != nil {
		t.Fatal(err)
	}
	fs["proc/diskstats"].Data = []byte("8 0 sda 2 0 2 4 2 0 2 6 3 100 200\n8 1 sda1 2 0 2 4 2 0 2 6 3 100 200")
	cur, err := l.Normalize(NodeFiles(fs, "host", now.Add(2*time.Second), 4), prev)
	if err != nil || len(cur.Disks) != 1 || cur.NodeIo.GetSomeAvg10() != 3.5 {
		t.Fatal(err, cur)
	}
	d := cur.Disks[0]
	if d.GetBusyPercent() != 5 || d.GetBytesPerSecond() != 1024 || d.GetMeanMillis() != 5 || d.InFlight != 3 {
		t.Fatal(d)
	}
	fs[bootFile].Data = []byte("new")
	reset, err := l.Normalize(NodeFiles(fs, "host", now.Add(3*time.Second), 4), cur)
	if err != nil || reset.Disks[0].BusyPercent != nil {
		t.Fatal("rate across reboot")
	}
}
