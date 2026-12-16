package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

type deniedLaunchHost struct {
	hostexec.Host
	launches atomic.Int32
}

func (h *deniedLaunchHost) Launch(context.Context, hostexec.Launch) (hostexec.Held, error) {
	h.launches.Add(1)
	return nil, errors.New("unexpected runner launch")
}

func futureHome(t *testing.T, reports map[string]string) *disclosureHome {
	t.Helper()
	d := newDisclosureHome(t, reports)
	lock, err := os.ReadFile("../../devenv.lock")
	stagingCheck(t, err)
	d.git.git(t, "checkout", "-q", "--detach", d.base)
	d.base = d.git.commit(t, "devenv.lock", string(lock))
	d.git.git(t, "update-ref", "refs/remotes/origin/main", d.base)
	d.code = d.git.commit(t, "source", "changed")
	d.execute(t, "UPDATE epics SET stored_base=? WHERE id=?", d.code, disclosureChange)
	// Rebuild the synthetic release's two immutable lock disclosures with
	// the exact candidate lock. The runtime reader remeasures both files.
	d.output, err = d.reader.Deployment(t.Context())
	stagingCheck(t, err)
	dir := filepath.Join(d.output, "share/orrery")
	stagingCheck(t, os.Chmod(dir, 0700))
	var hashes []string
	for _, file := range []string{"fleet-bootstrap", "fleet-disclosure", "fleet-runtime"} {
		path := filepath.Join(dir, file)
		raw, readErr := os.ReadFile(path)
		stagingCheck(t, readErr)
		body := string(raw)
		if file == "fleet-runtime" {
			body = strings.SplitN(body, "\n", 2)[0] + "\n" + strings.Join(hashes, " ") + "\n"
		} else {
			body = strings.ReplaceAll(body, policyHash("locked"), policyHash(string(lock)))
			hashes = append(hashes, policyHash(body))
		}
		stagingCheck(t, os.Remove(path))
		stagingCheck(t, os.WriteFile(path, []byte(body), 0555))
	}
	stagingCheck(t, os.Chmod(dir, 0555))
	d.connections.Release = d.reader.Release
	return d
}

func TestFleetR9_FutureBase(t *testing.T) {
	reports := map[string]string{
		"check":         "test-artifacts/check.json",
		"check_changed": "test-artifacts/check-changed.json",
		"command":       "",
		"capture":       "",
	}
	d := futureHome(t, reports)
	p := d.openReaders(t)
	for _, name := range []string{"check", "check_changed", "capture", "command"} {
		t.Run(name, func(t *testing.T) {
			work := d.publishWork(t, p, name, reports[name])
			b := work.Binding
			if b.Checkout.Comparison != d.base || b.Selection.CodeCommit != d.code ||
				!slices.Equal(b.Argv, d.manifest.Profiles[name].Argv) ||
				work.Profile.Toolchain.Entry != "devenv" {
				t.Fatalf("unverified %s comparison=%s step=%s", name, b.Checkout.Comparison, b.Checkout.StepBase)
			}
			t.Logf(
				"argv=%q entry=%s comparison=%s step base=%s report=%q",
				b.Argv,
				work.Profile.Toolchain.Entry,
				b.Checkout.Comparison,
				b.Checkout.StepBase,
				reports[name],
			)
		})
	}
	t.Run("missing_route", testMissingRoute)
}

func testMissingRoute(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := newDisclosureHome(
		t,
		map[string]string{
			"check":         "test-artifacts/check.json",
			"check_changed": "test-artifacts/check-changed.json",
			"command":       "",
			"capture":       "",
		},
	)
	lock, err := os.ReadFile("../../devenv.lock")
	stagingCheck(t, err)
	base := d.git.commit(t, "devenv.lock", string(lock))
	d.git.git(t, "update-ref", "refs/remotes/origin/main", base)
	code := d.git.commit(t, "source", "changed")
	d.execute(t, "UPDATE epics SET stored_base=? WHERE id=?", base, disclosureChange)
	stagingCheck(t, os.Mkdir(filepath.Join(d.State, "fleet"), 0700))
	stagingCheck(
		t,
		os.WriteFile(
			filepath.Join(d.Config, "pools.toml"),
			[]byte(strings.Replace(d.Files["pools.toml"], "pools.kit", "pools.gate", 1)),
			0600,
		),
	)
	host := &deniedLaunchHost{Host: d.originHost}
	hm, ok := d.state.Hosts.(hostexec.Map)
	if !ok {
		t.Fatal("missing hosts")
	}
	hm[d.origin.Name] = host
	d.originHost.boot = "different"
	services, err := productionController(ctx, d.state, d.connections, d.executable)
	services = awaitControllerSettled(t, services)
	stagingCheck(t, err)
	cfg := enginehost.FleetCutoverConfig{StateDir: d.State, Getenv: d.Getenv}
	cfg.Controller.Broker = grants.Config{Store: d.Store, Host: d.state.Controller, Clock: d.state.Clock}
	cfg.Controller.Checks = enginehost.NodeChecksConfig{
		Hosts:        hm,
		Controller:   d.state.Controller,
		StateDir:     d.State,
		GateStateDir: filepath.Join(d.State, "gates"),
		Environ:      []string{"XDG_CONFIG_HOME=" + filepath.Dir(d.Config)},
	}
	var effects atomic.Int32
	cfg.Barrier = func(context.Context, ft.Key, ft.Boundary) error {
		effects.Add(1)
		return errors.New("unexpected transport")
	}
	observed := make(chan fleet.WaitingRequest)
	answer := make(chan struct{})
	cfg.Controller.Driver.Rulings = &enginehost.FleetRulingConfig{
		Judge: func(call context.Context, page fleet.BoardPage, _ fleet.PageReader) (fleet.Batch, error) {
			b := fleet.Batch{Snapshot: page.Snapshot}
			for _, r := range page.Reasons {
				if !r.Due.After(page.AsOf) {
					b.Ack = append(b.Ack, r.ID)
				}
			}
			for _, w := range page.Waiting {
				select {
				case observed <- w:
				case <-call.Done():
					return fleet.Batch{}, call.Err()
				}
				select {
				case <-answer:
				case <-call.Done():
					return fleet.Batch{}, call.Err()
				}
				b.Actions = append(
					b.Actions,
					fleet.Action{
						Kind:   fleet.Decline,
						Target: &w.Version,
						Reason: "no verified route",
						Remedy: "restore origin identity",
					},
				)
			}
			return b, nil
		},
	}
	stagingCheck(t, services.Configure(ctx, &cfg))
	daemon := newSessionHost(slog.New(slog.DiscardHandler))
	daemon.controllerHosts = hm
	c, err := daemon.OpenFleetRuntime(ctx, cfg)
	stagingCheck(t, err)
	defer c.Close()
	defer cancel()
	check := store.NodeCheck{
		ID:       strings.Repeat("a", 32),
		Epic:     disclosureChange,
		Gate:     "check_changed",
		Revision: code,
		Argv:     d.manifest.Profiles["check_changed"].Argv,
		Limit:    1800,
	}
	_, err = daemon.checks.Run(ctx, check)
	stagingCheck(t, err)
	type outcome struct {
		row store.NodeCheck
		err error
	}
	done := make(chan outcome, 1)
	go func() { r, e := daemon.checks.Await(ctx, check.ID); done <- outcome{r, e} }()
	var waiting fleet.WaitingRequest
	select {
	case result := <-done:
		t.Fatalf("before Warden: %v %s", result.err, result.row.NotRun)
	case waiting = <-observed:
	}
	if len(waiting.Findings) == 0 || len(waiting.Eligible) != 0 || len(waiting.Keys) != 1 ||
		waiting.Keys[0].WorkId != check.ID {
		t.Fatal("missing Warden diagnostic")
	}
	current, err := d.Store.NodeCheck(ctx, check.ID)
	stagingCheck(t, err)
	if current.State != store.NodeRunning || current.Grant != "" {
		t.Fatal("not held for judgment")
	}
	close(answer)
	result := <-done
	stagingCheck(t, result.err)
	if result.row.Grant != "" || result.row.NotRun == "" || effects.Load() != 0 || host.launches.Load() != 0 {
		t.Fatalf("unexpected grant or execution: %q %q", result.row.Grant, result.row.NotRun)
	}
	t.Logf(
		"base=%s work=%s Warden diagnostic=%q transport effects=%d legacy launches=%d",
		base,
		waiting.Keys[0].WorkId,
		waiting.Findings[0].Summary,
		effects.Load(),
		host.launches.Load(),
	)
}
