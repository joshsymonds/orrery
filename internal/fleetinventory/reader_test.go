package fleetinventory_test

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

func TestFleetR1_PrivateSnapshot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "controller.db")
	storetest.Seed(t, path)
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	// The controller already records reports and health, but not fleet hosts.
	_, err = db.ExecContext(t.Context(), `DROP TABLE fleet_hosts;
		DELETE FROM goose_db_version WHERE version_id>220;
		INSERT INTO host_reports VALUES ('desk',42,X'')`)
	if err = errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "orrery")
	if err = os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"hosts.toml": `name="control"
		default="desk"
		[[hosts]]
		name="desk"
		address="private.invalid:7443"`,
		"classes.toml": `[[classes]]
		name="cloud"
		address="{name}.invalid"
		reach=["desk"]
		launcher="desk"
		launch=["private-launch"]
		list=["private-list"]
		retire=["private-retire"]
		limit=30
		most=1`,
		"pools.toml": `[pools.lab]
		host="desk"
		members=["kit"]
		cap=1
		wake=["private-wake"]
		wake_limit=10
		status=["private-status"]
		status_limit=10
		admit=["private-admit"]
		admit_limit=10`,
	}
	write := func(name, body string) {
		t.Helper()
		if writeErr := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	for name, body := range files {
		write(name, body)
	}
	reader := fleetinventory.Reader{Getenv: func(string) string { return dir }, Store: store.NewReader(path)}
	facts := fleet.Facts{Origin: fleet.Observation{Host: "desk"}}
	inv, err := reader.ReadInventory(t.Context(), facts)
	if err != nil {
		t.Fatal(err)
	}
	if !inv.StoreUnavailable || len(inv.Recorded) != 0 || len(inv.Facts.Providers) != 0 ||
		len(inv.Facts.Machines) != 0 || len(inv.Routes) != 0 || inv.Policy != nil || inv.Facts.Origin.Host != "desk" {
		t.Fatal("incomplete snapshot changed origin or supplied recorded facts, providers or authority")
	}
	if len(inv.Hosts) != 2 || !inv.Hosts[0].Controller || inv.Hosts[0].Worker || inv.Hosts[1].Name != "desk" ||
		inv.Hosts[1].Machine != nil || inv.Hosts[1].Worker || inv.Hosts[1].OriginPC || len(inv.Classes) != 1 ||
		len(inv.Pools) != 1 || inv.Pools[0].Host != "desk" || !slices.Equal(inv.Pools[0].Members, []string{"kit"}) {
		t.Fatal("private hosts, trust or pool changed")
	}
	class := inv.Classes[0]
	if class.Name != "cloud" || class.Launcher != "desk" || !slices.Equal(class.Reach, []string{"desk"}) ||
		!class.SpotOnly || class.Most == nil || *class.Most != 1 || class.BudgetUSD != nil {
		t.Fatal("private reach, launcher or spending bounds changed")
	}
	t.Log("pre-fleet observations unavailable; private hosts, reach, spot cap and pool retained")
	t.Log("no inferred provider, worker or spending authority")
	facts.Providers = []fleet.Provider{{Class: "cloud", ListFailed: true}}
	withFacts, err := reader.ReadInventory(t.Context(), facts)
	providers := withFacts.Facts.Providers
	if err != nil || len(providers) != 1 || providers[0].Class != "cloud" || !providers[0].ListFailed {
		t.Fatalf("independent provider failure lost: %v", err)
	}
	t.Log("independent provider failure retained")
	for name, body := range files {
		write(name, body+"\nprivate_secret=\"private-value\"")
		_, err = reader.ReadInventory(t.Context(), facts)
		if err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "private_secret") ||
			strings.Contains(err.Error(), "private-value") || strings.Contains(err.Error(), dir) {
			t.Fatalf("malformed %s not rejected safely", name)
		}
		t.Logf("malformed private %s rejected and redacted", name)
		write(name, body)
	}
}

func TestFleetR1_PrivateReader(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "orrery")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "must-not-run")
	files := map[string]string{
		"hosts.toml": `name = "control"
		default = "desk"
		[[hosts]]
		name = "desk"
		address = "private.invalid:7443"
		[[hosts]]
		name = "worker"
		address = "other.invalid:7443"`,
		"classes.toml": `[[classes]]
		name = "studio"
		address = "{name}.invalid"
		reach = ["desk"]
		hosts = ["worker"]
		[[classes]]
		name = "cloud"
		address = "{name}.invalid"
		reach = ["worker"]
		launcher = "desk"
		launch = ["touch", "MARKER"]
		retire = ["touch", "MARKER"]
		list = ["touch", "MARKER"]
		limit = 120
		most = 1`,
		"pools.toml": `[pools.lab]
		host = "desk"
		members = ["kit1", "kit2"]
		cap = 1
		wake = ["touch", "MARKER"]
		wake_limit = 10
		status = ["touch", "MARKER"]
		status_limit = 12
		admit = ["touch", "MARKER"]
		admit_limit = 15`,
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(
			filepath.Join(root, name),
			[]byte(strings.ReplaceAll(text, "MARKER", marker)),
			0o600,
		); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range files {
		write(name, text)
	}
	write("project.toml", "[pools.lab]\ncap=999")
	getenv := func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return dir
		}
		return ""
	}
	pc := &fleetv1.FleetMachine{MachineId: "pinned", Incarnation: "version"}
	var reader fleet.InventoryReader = fleetinventory.Reader{Getenv: getenv, Trust: fleetinventory.Trust{
		Bindings: []fleet.Authority{
			{Name: "control", Worker: true}, {Name: "desk", Machine: pc, OriginPC: true}, {Name: "alias", Worker: true},
		},
		BudgetsUSD: map[string]float64{"cloud": 60},
	}}
	facts := fleet.Facts{Machines: []fleet.Observation{{Host: "worker", Machine: pc}, {Host: "alias", Machine: pc}}}
	inventory, err := reader.ReadInventory(t.Context(), facts)
	if err != nil {
		t.Fatal(err)
	}
	hosts := inventory.Hosts
	if len(hosts) != 3 || !hosts[0].Controller || hosts[0].Worker || !hosts[1].OriginPC || hosts[1].Machine != pc ||
		hosts[2].Machine != nil || hosts[2].Worker || len(inventory.Routes) != 0 {
		t.Fatalf("discovery, alias or controller granted authority: %+v", hosts)
	}
	fixed, cloud := inventory.Classes[0], inventory.Classes[1]
	if fixed.Most != nil || !slices.Equal(fixed.Hosts, []string{"worker"}) ||
		!slices.Equal(fixed.Reach, []string{"desk"}) {
		t.Fatalf("lost fixed membership or reach: %+v", fixed)
	}
	if cloud.Launcher != "desk" || *cloud.Most != 1 || !cloud.SpotOnly || *cloud.BudgetUSD != 60 ||
		!slices.Equal(cloud.Reach, []string{"worker"}) {
		t.Fatalf("lost private launcher bounds: %+v", cloud)
	}
	pool := inventory.Pools[0]
	if len(inventory.Pools) != 1 || pool.Name != "lab" || pool.Host != "desk" || pool.Cap != 1 ||
		!slices.Equal(pool.Members, []string{"kit1", "kit2"}) {
		t.Fatalf("machine pool changed: %+v", inventory.Pools)
	}
	if strings.Contains(fmt.Sprint(inventory), marker) || strings.Contains(fmt.Sprint(inventory), ".invalid") {
		t.Fatal("private commands or addresses retained")
	}
	t.Logf(
		"hosts.toml hosts=%d controller worker=%t; classes.toml reach=%v membership=%v spot cap=%d; pools.toml members=%d project cap=%d",
		len(hosts),
		hosts[0].Worker,
		fixed.Reach,
		fixed.Hosts,
		*cloud.Most,
		len(pool.Members),
		pool.Cap,
	)
	for name, text := range files {
		write(name, text+"\nforged = \"secret\"")
		if _, err = reader.ReadInventory(
			t.Context(),
			facts,
		); err == nil || !strings.Contains(err.Error(), name) ||
			strings.Contains(err.Error(), "secret") {
			t.Fatalf("%s unknown key not rejected safely: %v", name, err)
		}
		write(name, text)
	}
	if _, err = os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("command executed: %v", err)
	}
}
