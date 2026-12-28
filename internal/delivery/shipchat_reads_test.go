package delivery

import (
	"log/slog"
	"path/filepath"
	"strconv"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

func TestShipperReadsLocalDesigns(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "private")
	storetest.Seed(t, file)
	option, counter := storetest.Counting()
	db, err := store.Open(t.Context(), file, option)
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	c := New(db, nil, dir, "local", slog.Default(), nil)
	reads := func(id string) int {
		t.Helper()
		if _, err := c.threadSources(t.Context()); err != nil {
			t.Fatal(err)
		}
		before := counter.Reads("GetDelivery")
		if _, _, err := c.shipperTurn(t.Context(), dir, id, "Why is publication held?", "[]"); err != nil {
			t.Fatal(err)
		}
		return counter.Reads("GetDelivery") - before
	}
	want := reads("empty")
	for i := range 8 {
		id := "other" + strconv.Itoa(i)
		s, err := c.load(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		s.Agreements = []*v1.AgreeRequest{{DesignId: id, Repository: filepath.Join(dir, id)}}
		s.Execution = paused
		if err := c.save(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"one", "two"} {
		if got := reads(id); got != want {
			t.Errorf("warm Shipper read %d records, want %d", got, want)
		}
	}
}
