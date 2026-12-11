package enginehost

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// machineListScript is the body of the list argv of the machine list tests' class. It prints the listing file named by $0,
// then fails when the failing file named by $1 exists, so a test makes the list print names and fail, or stand.
const machineListScript = `cat "$0"; [ ! -e "$1" ]`

// machineListNow is the time each machine list test lists machines at.
func machineListNow() time.Time {
	return time.Date(2026, time.December, 11, 10, 0, 0, 0, time.UTC)
}

// machineListedAt is the time the stored fleet hosts of the machine list tests were listed at, a whole second before
// machineListNow.
func machineListedAt() time.Time {
	return time.Date(2026, time.December, 11, 9, 0, 0, 0, time.UTC)
}

// listFixture is the launched class gates of the machine list tests: its list runs on the launcher ultraviolet, a store
// holding the fleet hosts the test gives, and a broker that has the class. The list prints the listing file, and fails
// while the failing file exists.
type listFixture struct {
	store     *store.Store
	broker    *grants.Broker
	class     hosts.Class
	reconcile Reconciler
	listing   string
	failing   string
}

// newListFixture returns a fixture whose store holds stored. The store and the broker close when the test ends.
func newListFixture(t *testing.T, stored ...store.FleetHost) *listFixture {
	t.Helper()
	dir := t.TempDir()
	f := &listFixture{listing: filepath.Join(dir, "listing"), failing: filepath.Join(dir, "failing")}
	f.store = epicTestStore(t)
	for _, host := range stored {
		if err := f.store.PutFleetHost(t.Context(), host); err != nil {
			t.Fatalf("PutFleetHost %s: %v", host.Name, err)
		}
	}
	f.broker = grants.NewBroker(grants.Config{
		Host: "ultraviolet", Store: f.store, Logger: slog.New(slog.DiscardHandler),
	})
	t.Cleanup(f.broker.Close)
	f.class = hosts.Class{
		Name: "gates", Address: "{name}.example.ts.net:7443", Reach: []string{"ultraviolet"}, Launcher: "ultraviolet",
		Launch: []string{"launch-gate"}, Retire: []string{"retire-gate"},
		List:  []string{"sh", "-c", machineListScript, f.listing, f.failing},
		Limit: 900 * time.Second,
		Most:  2,
	}
	f.broker.SetClasses([]hosts.Class{f.class}, "")
	f.reconcile = Reconciler{
		Lister: LauncherLister{Hosts: hostexec.Map{"ultraviolet": hostexec.NewLocal()}},
		Store:  f.store,
		Broker: f.broker,
		Now:    machineListNow,
	}
	return f
}

// list makes the class's list print text.
func (f *listFixture) list(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(f.listing, []byte(text), 0o600); err != nil {
		t.Fatalf("write listing: %v", err)
	}
}

// fail makes the class's list fail after it prints its listing.
func (f *listFixture) fail(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(f.failing, nil, 0o600); err != nil {
		t.Fatalf("write failing file: %v", err)
	}
}

// reconcileNow reconciles the class, and fails the test when the reconcile of a list that stands returns an error.
func (f *listFixture) reconcileNow(t *testing.T) {
	t.Helper()
	if err := f.reconcile.Reconcile(t.Context(), f.class); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
}

// rows returns the fleet hosts the store holds, by name.
func (f *listFixture) rows(t *testing.T) map[string]store.FleetHost {
	t.Helper()
	stored, err := f.store.FleetHosts(t.Context())
	if err != nil {
		t.Fatalf("FleetHosts: %v", err)
	}
	byName := make(map[string]store.FleetHost, len(stored))
	for _, host := range stored {
		byName[host.Name] = host
	}
	return byName
}

// boardClass returns the one launched class the broker's board lists, failing the test when it lists another number.
func (f *listFixture) boardClass(t *testing.T) grants.FleetBoardClass {
	t.Helper()
	board := f.broker.FleetBoard()
	if len(board.Classes) != 1 {
		t.Fatalf("board classes = %+v, want the one gates class", board.Classes)
	}
	return board.Classes[0]
}

// TestMachineListLaunchedLiveOnlyOnceListed checks that a launched instance is live only once the class's list names it.
// gates-1 is launching and the list does not name it, so it stays launching and the class counts no live machine. Once the
// list names it, it is live and the class counts it.
func TestMachineListLaunchedLiveOnlyOnceListed(t *testing.T) {
	t.Parallel()
	f := newListFixture(t, store.FleetHost{Name: "gates-1", Class: "gates", State: store.FleetHostLaunching})
	f.list(t, "")
	f.reconcileNow(t)
	if got := f.rows(t)["gates-1"].State; got != store.FleetHostLaunching {
		t.Fatalf("gates-1 state before its list names it = %s, want launching", got)
	}
	if got := f.boardClass(t); got.Live != 0 || got.Launching != 1 {
		t.Fatalf("class before its list names gates-1 = %+v, want no live machine and one launching", got)
	}
	f.list(t, "gates-1\n")
	f.reconcileNow(t)
	if got := f.rows(t)["gates-1"].State; got != store.FleetHostLive {
		t.Fatalf("gates-1 state once the list names it = %s, want live", got)
	}
	if got := f.boardClass(t); got.Live != 1 || got.Launching != 0 {
		t.Fatalf("class once the list names gates-1 = %+v, want one live machine and none launching", got)
	}
}

// TestMachineListUnlistedInstanceGone checks that a live instance the list does not name becomes gone, keeping the time it
// was listed at, and that a launching one the list does not name stays launching, since its launch may not show in the
// list yet. gates-1 is listed, so it stays live with its size.
func TestMachineListUnlistedInstanceGone(t *testing.T) {
	t.Parallel()
	f := newListFixture(t,
		store.FleetHost{
			Name: "gates-1", Class: "gates", State: store.FleetHostLive, CPUs: 8, MemBytes: 16 << 30,
			Listed: machineListedAt(),
		},
		store.FleetHost{Name: "gates-2", Class: "gates", State: store.FleetHostLive, Listed: machineListedAt()},
		store.FleetHost{Name: "gates-3", Class: "gates", State: store.FleetHostLaunching},
	)
	f.list(t, "gates-1\n")
	f.reconcileNow(t)
	rows := f.rows(t)
	if got := rows["gates-2"]; got.State != store.FleetHostGone || !got.Listed.Equal(machineListedAt()) {
		t.Fatalf("gates-2 once unlisted = %+v, want gone and listed at its first list", got)
	}
	if got := rows["gates-3"].State; got != store.FleetHostLaunching {
		t.Fatalf("gates-3 state unlisted = %s, want launching", got)
	}
	if got := rows["gates-1"]; got.State != store.FleetHostLive || got.CPUs != 8 || got.MemBytes != 16<<30 {
		t.Fatalf("gates-1 = %+v, want live with its 8 CPUs and 16 GiB kept", got)
	}
	if got := f.boardClass(t); got.Live != 1 {
		t.Fatalf("class after gates-2 is gone = %+v, want one live machine", got)
	}
}

// TestMachineListUnknownTakenInAndCounted checks that a machine the list names and the store does not hold is taken in as
// live of the class, and that the class counts it toward its most. gates-9 is not in the store, so it is put in as live of
// gates, with no size yet, and the board counts it live out of the class's most of two.
func TestMachineListUnknownTakenInAndCounted(t *testing.T) {
	t.Parallel()
	f := newListFixture(t)
	f.list(t, "gates-9\n")
	f.reconcileNow(t)
	got, ok := f.rows(t)["gates-9"]
	if !ok || got.Class != "gates" || got.State != store.FleetHostLive || got.CPUs != 0 {
		t.Fatalf("gates-9 taken in = %+v, want live of class gates with no size yet", got)
	}
	if board := f.boardClass(t); board.Live != 1 || board.Most != 2 {
		t.Fatalf("class with gates-9 = %+v, want one live machine of a most of two", board)
	}
}

// TestMachineListFailingNeverEmpty checks that a list which fails is never read as an empty one. The store holds gates-1
// as live, and a list that prints nothing and fails leaves it live, not gone. A list that prints a name and fails adds
// nothing to the store either. Each failure is given to the broker as the class's list error, and the class counts no
// live machine while it stands.
func TestMachineListFailingNeverEmpty(t *testing.T) {
	t.Parallel()
	f := newListFixture(t, store.FleetHost{
		Name: "gates-1", Class: "gates", State: store.FleetHostLive, CPUs: 8, MemBytes: 16 << 30,
	})
	f.list(t, "")
	f.fail(t)
	if err := f.reconcile.Reconcile(t.Context(), f.class); err == nil {
		t.Fatal("Reconcile of a failing list returned nil, want its error")
	}
	if got := f.rows(t)["gates-1"].State; got != store.FleetHostLive {
		t.Fatalf("gates-1 after a failing empty list = %s, want live", got)
	}
	board := f.boardClass(t)
	if board.ListErr == "" || board.Live != 0 {
		t.Fatalf("class after a failing list = %+v, want its list error and no live machine", board)
	}

	f.list(t, "gates-1\ngates-2\n")
	if err := f.reconcile.Reconcile(t.Context(), f.class); err == nil {
		t.Fatal("Reconcile of a failing list that prints names returned nil, want its error")
	}
	if _, ok := f.rows(t)["gates-2"]; ok {
		t.Fatal("gates-2 taken in from a list that failed, want the store to hold no machine of it")
	}
}

// TestMachineListNamesOnePerLine checks that the launcher's list reads one instance name a line: a blank line is skipped
// and a name is trimmed, while a line that is more than one word, or a name that repeats, fails the list.
func TestMachineListNamesOnePerLine(t *testing.T) {
	t.Parallel()
	f := newListFixture(t)
	f.list(t, "gates-1\n\n  gates-2  \n")
	names, err := f.reconcile.Lister.List(t.Context(), f.class)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if want := []string{"gates-1", "gates-2"}; !slices.Equal(names, want) {
		t.Fatalf("List = %v, want %v", names, want)
	}
	for _, listing := range []string{"gates-1 gates-2\n", "gates-1\ngates-1\n"} {
		f.list(t, listing)
		if names, err := f.reconcile.Lister.List(t.Context(), f.class); err == nil {
			t.Fatalf("List of %q = %v, want an error", listing, names)
		}
	}
}

// TestMachineListStatusCarriesReason checks that the pools status gives each launched class the reason its last list
// failed, and that a class whose list did not fail gives none.
func TestMachineListStatusCarriesReason(t *testing.T) {
	t.Parallel()
	const reason = "list machines of class gates on ultraviolet: exit status 255"
	class := hosts.Class{Name: "gates", Launcher: "ultraviolet", Launch: []string{"launch-gate"}, Most: 2}
	other := hosts.Class{Name: "vermissian-box", Hosts: []string{"vermissian"}}
	resp, err := statusResponse(grants.Status{
		Classes: []hosts.Class{class, other}, ListErrs: map[string]string{"gates": reason},
	})
	if err != nil {
		t.Fatalf("statusResponse: %v", err)
	}
	if len(resp.GetClasses()) != 2 {
		t.Fatalf("pools status classes = %v, want both classes", resp.GetClasses())
	}
	if got := resp.GetClasses()[0].GetListError(); got != reason {
		t.Fatalf("gates list error in the pools status = %q, want %q", got, reason)
	}
	if got := resp.GetClasses()[1].GetListError(); got != "" {
		t.Fatalf("class with no failed list has list error %q, want none", got)
	}
}
