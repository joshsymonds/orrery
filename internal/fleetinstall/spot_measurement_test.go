package fleetinstall_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// premeasureLauncher is the authenticated launcher host. Its only command is
// the strict premeasurement query, served by the launcher's own handler over the
// state directory xdg names.
type premeasureLauncher struct {
	hostexec.Host
	xdg   string
	calls [][]string
}

func (l *premeasureLauncher) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	l.calls = append(l.calls, call.Argv)
	if len(call.Argv) != 4 || call.Argv[0] != "orrery" || call.Argv[1] != "fleet" ||
		call.Argv[2] != "launcher-premeasure-pin" {
		return nil, errors.New("unexpected launcher command")
	}
	var reply bytes.Buffer
	err := fleetinstall.ServeLauncherPremeasurePin(func(k string) string {
		if k == "XDG_STATE_HOME" {
			return l.xdg
		}
		return ""
	}, call.Argv[3], &reply)
	return reply.Bytes(), err
}

// replyLauncher answers every command with one fixed reply.
type replyLauncher struct {
	hostexec.Host
	reply []byte
}

func (l replyLauncher) Command(context.Context, hostexec.CommandCall) ([]byte, error) {
	return l.reply, nil
}

type premeasureRig struct {
	xdg string
	key string
	id  fleetinstall.PremeasureIdentity
}

// newPremeasureRig writes one ready launch record and its launcher key under
// the launcher's ec2-fleet state. No machine has been measured.
func newPremeasureRig(t *testing.T) premeasureRig {
	t.Helper()
	xdg := privateRoot(t)
	ec2 := filepath.Join(xdg, "ec2-fleet")
	const operation = "launch-premeasure"
	dir := filepath.Join(ec2, "operations", operation)
	custodyOK(t, os.MkdirAll(dir, 0700))
	record := fmt.Sprintf(
		`{"operation":%q,"action":"launch","events":[{"phase":"launched","region":"west","name":"worker-m","instance":"i-m"},{"phase":"ready","region":"west","name":"worker-m","instance":"i-m"}]}`,
		operation,
	)
	custodyOK(t, os.WriteFile(filepath.Join(dir, "record"), []byte(record), 0600))
	key := custodyKey(t)
	custodyOK(t, os.WriteFile(filepath.Join(ec2, "known_hosts"), []byte("worker-m "+key+"\n"), 0600))
	return premeasureRig{
		xdg: xdg,
		key: key,
		id: fleetinstall.PremeasureIdentity{
			Slot: "slot", Class: "spot", Launcher: "launcher", JournalRevision: 1, Generation: 1,
			LaunchOperation: operation, Region: "west", Instance: "i-m", Name: "worker-m",
		},
	}
}

func (r premeasureRig) serve(request string) (string, error) {
	var out bytes.Buffer
	err := fleetinstall.ServeLauncherPremeasurePin(func(k string) string {
		if k == "XDG_STATE_HOME" {
			return r.xdg
		}
		return ""
	}, request, &out)
	return out.String(), err
}

func (r premeasureRig) requestJSON(t *testing.T, id fleetinstall.PremeasureIdentity) string {
	t.Helper()
	return fmt.Sprintf(
		`{"Slot":%q,"Class":%q,"Launcher":%q,"JournalRevision":%d,"Generation":%d,"LaunchOperation":%q,"Region":%q,"Instance":%q,"Name":%q}`,
		id.Slot,
		id.Class,
		id.Launcher,
		id.JournalRevision,
		id.Generation,
		id.LaunchOperation,
		id.Region,
		id.Instance,
		id.Name,
	)
}

// The controller reads the pin only through the launcher's strict premeasurement
// query, which binds the identity's own launch record and key.
func TestLauncherPremeasurePinBindsTheIdentity(t *testing.T) {
	rig := newPremeasureRig(t)
	host := &premeasureLauncher{xdg: rig.xdg}
	pin, err := fleetinstall.ReadLauncherPremeasurePin(t.Context(), host, rig.xdg, rig.id)
	custodyOK(t, err)
	if pin.Key != rig.key || !pin.Binds(rig.id) {
		t.Fatalf("premeasure pin = %+v, want key %q bound to %+v", pin, rig.key, rig.id)
	}
	if len(host.calls) != 1 {
		t.Fatalf("launcher commands = %d, want 1", len(host.calls))
	}
	if _, statErr := os.Stat(filepath.Join(rig.xdg, "orrery", "fleet-launcher-pins")); statErr != nil {
		t.Fatalf("premeasure query did not use the launcher's private pin directory: %v", statErr)
	}
}

// A re-read repeats the same binding, and a launcher whose key changed since
// the first read is refused rather than replaced.
func TestLauncherPremeasurePinRefusesChangedKey(t *testing.T) {
	rig := newPremeasureRig(t)
	host := &premeasureLauncher{xdg: rig.xdg}
	if _, err := fleetinstall.ReadLauncherPremeasurePin(t.Context(), host, rig.xdg, rig.id); err != nil {
		t.Fatal(err)
	}
	custodyOK(t, os.WriteFile(
		filepath.Join(rig.xdg, "ec2-fleet", "known_hosts"),
		[]byte("worker-m "+custodyKey(t)+"\n"),
		0600,
	))
	if _, err := fleetinstall.ReadLauncherPremeasurePin(t.Context(), host, rig.xdg, rig.id); err == nil {
		t.Fatal("premeasure query accepted a changed launcher key")
	}
}

// Another operation, instance or name has no ready record under this identity,
// so the launcher refuses before any key is returned.
func TestLauncherPremeasureRefusesOtherOperationAndGuest(t *testing.T) {
	rig := newPremeasureRig(t)
	host := &premeasureLauncher{xdg: rig.xdg}
	cases := map[string]func(*fleetinstall.PremeasureIdentity){
		"operation": func(id *fleetinstall.PremeasureIdentity) { id.LaunchOperation = "launch-other" },
		"instance":  func(id *fleetinstall.PremeasureIdentity) { id.Instance = "i-other" },
		"name":      func(id *fleetinstall.PremeasureIdentity) { id.Name = "worker-other" },
		"region":    func(id *fleetinstall.PremeasureIdentity) { id.Region = "east" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			id := rig.id
			change(&id)
			if _, err := fleetinstall.ReadLauncherPremeasurePin(t.Context(), host, rig.xdg, id); err == nil {
				t.Fatalf("premeasure query accepted a changed %s", name)
			}
		})
	}
}

// An incomplete identity or a relative directory is refused on the controller
// before the launcher is asked anything.
func TestLauncherPremeasureRefusesBeforeQuery(t *testing.T) {
	rig := newPremeasureRig(t)
	incomplete := rig.id
	incomplete.Name = ""
	host := &premeasureLauncher{xdg: rig.xdg}
	if _, err := fleetinstall.ReadLauncherPremeasurePin(t.Context(), host, rig.xdg, incomplete); err == nil {
		t.Fatal("premeasure query accepted an incomplete identity")
	}
	if _, err := fleetinstall.ReadLauncherPremeasurePin(t.Context(), host, "relative", rig.id); err == nil {
		t.Fatal("premeasure query accepted a relative directory")
	}
	if _, err := fleetinstall.ReadLauncherPremeasurePin(t.Context(), host, rig.xdg, rig.id); err != nil {
		// Without the refusal above, the valid identity must still read.
		t.Fatal(err)
	}
	if len(host.calls) != 1 {
		t.Fatalf("launcher commands = %d, want only the valid read", len(host.calls))
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fleetinstall.ReadLauncherPremeasurePin(cancelled, host, rig.xdg, rig.id); err == nil {
		t.Fatal("premeasure query ignored a cancelled context")
	}
}

// The launcher side is strict: unknown fields, trailing data, a relative state
// root and an incomplete identity are all refused.
func TestServeLauncherPremeasurePinIsStrict(t *testing.T) {
	rig := newPremeasureRig(t)
	valid := rig.requestJSON(t, rig.id)
	if _, err := rig.serve(valid); err != nil {
		t.Fatalf("valid premeasure request refused: %v", err)
	}
	refused := map[string]string{
		"unknown field": valid[:len(valid)-1] + `,"Path":"/etc/passwd"}`,
		"trailing data": valid + ` {}`,
		"not json":      `{"Slot":`,
		"incomplete":    `{"Slot":"slot"}`,
	}
	for name, request := range refused {
		t.Run(name, func(t *testing.T) {
			if _, err := rig.serve(request); err == nil {
				t.Fatal("launcher served a refused premeasure request")
			}
		})
	}
	var out bytes.Buffer
	relative := func(k string) string {
		if k == "XDG_STATE_HOME" {
			return "relative-state"
		}
		return ""
	}
	if err := fleetinstall.ServeLauncherPremeasurePin(relative, valid, &out); err == nil {
		t.Fatal("launcher served from a relative state root")
	}
}

// The controller refuses a reply that is not exactly one authorized key, even
// when the launcher returned something that looks like a key.
func TestLauncherPremeasurePinRefusesMalformedReply(t *testing.T) {
	rig := newPremeasureRig(t)
	replies := map[string][]byte{
		"not json":     []byte(`not-json`),
		"not a key":    []byte(`"ssh-ed25519 AAAA"`),
		"extra key":    []byte(fmt.Sprintf(`"%s extra"`, rig.key)),
		"trailing":     []byte(fmt.Sprintf(`"%s"\n{}`, rig.key)),
		"unterminated": []byte(fmt.Sprintf(`"%s`, rig.key)),
	}
	for name, reply := range replies {
		t.Run(name, func(t *testing.T) {
			host := replyLauncher{reply: reply}
			if _, err := fleetinstall.ReadLauncherPremeasurePin(t.Context(), host, rig.xdg, rig.id); err == nil {
				t.Fatalf("controller accepted reply %q", reply)
			}
		})
	}
}
