package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	sheet     = "orrery-cheatsheet-serve.service"
	prom      = "prometheus.service"
	bothUnits = sheet + ", " + prom
	dryRun    = "would stop the following units: " + bothUnits +
		"\nwould activate the configuration...\nwould restart the following units: home-manager-joshsymonds.service" +
		"\nwould start the following units: " + bothUnits
)

func fixtureFile(t *testing.T, name, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), private); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func fixtureLink(t *testing.T, name, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), private); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

// Mirror the two reference chains in the v0.99.1 stop, including the checked symlinks.
func fixtureSystem(t *testing.T, store, digit string) string {
	t.Helper()
	base := store + "/" + strings.Repeat(digit, 32) + "-"
	ref := "/nix/store/" + strings.Repeat(digit, 32) + "-"
	system := base + "nixos-system-test"
	fixtureLink(t, system+"/etc", base+"etc/etc")
	fixtureLink(t, base+"etc/etc/systemd/system", base+"system-units")
	unit := func(name, start string) {
		file := base + "unit-" + name + "/" + name
		fixtureLink(t, base+"system-units/"+name, file)
		fixtureFile(t, file, "[Service]\nExecStart="+start+"\n", 0o444)
	}
	const script = "unit-script-orrery-cheatsheet-serve-start/bin/orrery-cheatsheet-serve-start"
	unit(sheet, ref+script+" ")
	const tailscale = "/nix/store/73sq19m9qcr8fs8lkm9661bfclyz4y4s-tailscale-1.104.5/bin/tailscale"
	fixtureFile(t, base+script, "#!/bin/sh\n  if "+tailscale+" serve --bg --https=10003 "+
		ref+"orrery-cheatsheet.html; then\n    exit 0\n  fi\n", 0o555)
	fixtureFile(t, base+"orrery-cheatsheet.html", "<p>commands</p>", 0o444)

	const server = "/nix/store/xd2q7ix36b4p0nq8bd5x3hp1hp3fyg4n-prometheus-3.16.0/bin/prometheus"
	unit(prom, server+" \\\n  --config.file="+ref+"prometheus.yml-checkconfig-checked \\\n"+
		"  --web.listen-address=127.0.0.1:9090")
	fixtureLink(t, base+"prometheus.yml-checkconfig-checked", base+"prometheus.yml")
	fixtureFile(t, base+"prometheus.yml", "rule_files:\n- "+ref+"rules-checkrules-checked\nscrape_configs: []\n", 0o444)
	fixtureLink(t, base+"rules-checkrules-checked", base+"source/observability/orrery-rules.yml")
	fixtureFile(t, base+"source/observability/orrery-rules.yml", "groups: []\n", 0o444)
	return system
}

// Exercise the actual preparation gate with disposable Nix and dry-activate commands.
func prepareFixture(t *testing.T, dir, previous, desired, dry, closures string, optIn []string) preparation {
	t.Helper()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, activation(desired), "#!"+shell+"\n[ \"$1\" = dry-activate ] || exit 1\necho '"+dry+"' >&2\n", 0o755)
	config := dir + "/config"
	if err := save(config, map[string]any{"hosts": map[string]any{"test": map[string]any{
		"state": dir, "profile": previous, "current": previous, "services": []any{map[string]any{"name": "test"}},
		"expect": []string{"source", "home-manager-joshsymonds.service"}, "equivalentUnits": optIn,
	}}}); err != nil {
		t.Fatal(err)
	}
	h, err := loadHost(config, "test")
	if err != nil {
		t.Fatal(err)
	}
	h.storeDir = dir
	h.Nix = []string{shell, "-c", `case "$2" in
		build) echo "$0";;
		path-info) echo package;;
		store) echo "$1";;
		*) exit 1;;
	esac`, desired, closures}
	p := preparation{Previous: previous, verdict: verdict{Outcome: outcomeReady}}
	if err := h.system(t.Context(), prepareRequest{Package: artifact{Path: "package"}}, "test", &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEquivalentUnits(t *testing.T) {
	dir := t.TempDir()
	previous := fixtureSystem(t, dir, "1")
	desired := fixtureSystem(t, dir, "2")
	const closures = "source: 14.9 KiB"
	want := []string{sheet, prom}
	baseline := prepareFixture(t, dir, previous, desired, dryRun, closures, nil)
	if baseline.Outcome != outcomeStopped || !slices.Equal(baseline.Diff.Unexpected, want) {
		t.Fatalf("without opt-in: %+v", baseline)
	}
	got := prepareFixture(t, dir, previous, desired, dryRun, closures, want)
	if got.Outcome != outcomeReady || len(got.Diff.Unexpected) != 0 || got.Diff.Activation != dryRun ||
		!slices.Equal(got.Diff.EquivalentUnits, want) || got.Diff.Closures != closures ||
		got.Diff.Digest != baseline.Diff.Digest || !slices.Equal(got.Diff.Units, baseline.Diff.Units) {
		t.Fatalf("path-only changes: %+v", got)
	}
	for _, tc := range []struct {
		name, dry, packages string
		optIn, unexpected   []string
	}{
		{"exact names", dryRun, closures, []string{sheet, "*.service"}, []string{prom}},
		{"another action", dryRun + "\nwould reload the following units: " + prom, closures, want, []string{prom}},
		{"package collision", dryRun, prom + ": 1 -> 2", want, []string{prom}},
		{"mixed", dryRun + ", sshd.service", closures + "\nlinux: 1 -> 2", want, []string{"linux", "sshd.service"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := prepareFixture(t, dir, previous, desired, tc.dry, tc.packages, tc.optIn)
			if p.Outcome != outcomeStopped || !slices.Equal(p.Diff.Unexpected, tc.unexpected) ||
				p.Diff.Closures != tc.packages || p.Diff.Activation != tc.dry || !strings.Contains(p.Reason, p.Diff.Digest) {
				t.Fatalf("lost unexpected change: %+v", p)
			}
		})
	}
}

func editFixture(t *testing.T, file, change string) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	text := string(data)
	switch change {
	case "duplicate":
		text += text
	case "extra rule":
		text = strings.Replace(text, "scrape_configs:", "- other.yml\nscrape_configs:", 1)
	case "other hash":
		text = strings.Replace(text, "73sq19m9", "83sq19m9", 1)
	default:
		text += change
	}
	fixtureFile(t, file, text, info.Mode())
}

func TestEquivalentUnitsRefusals(t *testing.T) {
	const script = "unit-script-orrery-cheatsheet-serve-start/bin/orrery-cheatsheet-serve-start"
	const rules = "source/observability/orrery-rules.yml"
	for _, tc := range []struct{ name, unit, path, change string }{
		{"HTML", sheet, "orrery-cheatsheet.html", "edited"},
		{"rules", prom, rules, "edited"},
		{"other store hash", sheet, script, "other hash"},
		{"script", sheet, script, "echo another change\n"},
		{"config", prom, "prometheus.yml", "global: {}\n"},
		{"unit", prom, "unit-" + prom + "/" + prom, "User=root\n"},
		{"missing", sheet, "orrery-cheatsheet.html", "remove"},
		{"directory", prom, rules, "directory"},
		{"executable mode", sheet, script, "mode"},
		{"extra rule", prom, "prometheus.yml", "extra rule"},
		{"duplicate rule", prom, "prometheus.yml", "duplicate"},
		{"duplicate command", sheet, script, "duplicate"},
		{"drop-in", prom, "system-units/" + prom + ".d/override.conf", "override"},
		{"link outside store", prom, "rules-checkrules-checked", "escape"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			previous := fixtureSystem(t, dir, "1")
			desired := fixtureSystem(t, dir, "2")
			file := dir + "/" + strings.Repeat("2", 32) + "-" + tc.path
			switch tc.change {
			case "mode":
				if err := os.Chmod(file, 0o444); err != nil {
					t.Fatal(err)
				}
			case "remove", "directory", "escape":
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
				if tc.change == "directory" {
					if err := os.Mkdir(file, private); err != nil {
						t.Fatal(err)
					}
				}
				if tc.change == "escape" {
					outside := t.TempDir() + "/" + strings.Repeat("2", 32) + "-" + rules
					fixtureFile(t, outside, "groups: []\n", 0o444)
					fixtureLink(t, file, outside)
				}
			case "override":
				fixtureFile(t, file, "[Service]\nUser=root\n", 0o444)
			default:
				editFixture(t, file, tc.change)
				// Even the same ambiguity on both sides should stop.
				if tc.change == "extra rule" || tc.change == "duplicate" {
					editFixture(t, dir+"/"+strings.Repeat("1", 32)+"-"+tc.path, tc.change)
				}
			}
			p := prepareFixture(t, dir, previous, desired, dryRun, "", []string{sheet, prom})
			if p.Outcome != outcomeStopped || !slices.Equal(p.Diff.Unexpected, []string{tc.unit}) ||
				len(p.Diff.EquivalentUnits) != 1 || p.Diff.Activation != dryRun {
				t.Fatalf("wrong decision for %s: %+v", tc.name, p)
			}
		})
	}
}

func TestEquivalentUnitsReuse(t *testing.T) {
	dir := t.TempDir()
	previous := fixtureSystem(t, dir, "1")
	desired := fixtureSystem(t, dir, "2")
	names := []string{sheet, prom}
	p := prepareFixture(t, dir, previous, desired, dryRun, "", names)
	p.Package = artifact{Path: "package", NarHash: "hash"}
	h := host{storeDir: dir, settings: settings{EquivalentUnits: names, Nix: []string{
		"sh", "-c", `printf '{"package":{"narHash":"hash"},"%s":{"narHash":"system"}}' "$0"`, desired,
	}}}
	if p.Outcome != outcomeReady || !h.holds(t.Context(), p) {
		t.Fatal("could not reuse a preparation with the same evidence")
	}
	h.EquivalentUnits = []string{sheet}
	if h.holds(t.Context(), p) {
		t.Fatal("reused the preparation after withdrawing the Prometheus opt-in")
	}
	h.EquivalentUnits = names
	if err := os.Remove(dir + "/" + strings.Repeat("1", 32) + "-orrery-cheatsheet.html"); err != nil {
		t.Fatal(err)
	}
	if h.holds(t.Context(), p) {
		t.Fatal("reused the preparation after losing the previous HTML")
	}
}
