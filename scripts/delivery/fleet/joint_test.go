package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJoint(t *testing.T) {
	for _, path := range []string{"cancel", "reserved", "activated", "forward"} {
		t.Run(path, func(t *testing.T) {
			dir := t.TempDir()
			h := &host{name: "one"}
			h.State = dir
			h.Profile = h.path("profile")
			h.Current = h.path("current")
			h.Authority = []string{"true"}
			h.Nix = []string{"true"}
			h.SetProfile = []string{"sh", "-c", `ln -sfn "$4" "$2"`, "profile"}
			exe := h.path("sleep")

			sleep, err := exec.LookPath("sleep")
			if err != nil {
				t.Fatal(err)
			}
			if err = exec.CommandContext(t.Context(), "cp", sleep, exe).Run(); err != nil {
				t.Fatal(err)
			}
			process := exec.CommandContext(t.Context(), exe, "60")
			if err = process.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = process.Process.Kill(); _ = process.Wait() })
			h.Services = []service{{PID: []string{"echo", fmt.Sprint(process.Process.Pid)}, Exe: filepath.Base(exe)}}
			later := time.Now().Add(time.Hour).UnixMilli()
			o := operation{
				ID:       "first",
				Host:     h.name,
				Rollout:  "roll",
				Incident: "incident",
				Previous: h.path("old"),
				Desired:  h.path("new"),
				Package:  artifact{filepath.Dir(exe), strings.Repeat("a", 40), "hash"},
				Deadline: later,
				Permit:   permit{"permit", later},
				Diff:     "diff",
			}
			if err = os.MkdirAll(h.path("share", "orrery"), private); err != nil {
				t.Fatal(err)
			}
			writeRevision := func(revision string) {
				t.Helper()
				if e := os.WriteFile(h.path("share", "orrery", "commit"), []byte(revision), privateFile); e != nil {
					t.Fatal(e)
				}
			}
			writeRevision(o.Package.Revision)
			for _, system := range []string{o.Previous, o.Desired} {
				if err = os.MkdirAll(filepath.Dir(activation(system)), private); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(
					activation(system),
					fmt.Appendf(nil, "#!/bin/sh\nln -sfn %q %q\n", system, h.Current),
					private,
				); err != nil {
					t.Fatal(err)
				}
			}
			for _, link := range []string{h.Profile, h.Current} {
				if err = os.Symlink(o.Previous, link); err != nil {
					t.Fatal(err)
				}
			}
			p := preparation{
				verdict:         verdict{Outcome: outcomeReady},
				Previous:        o.Previous,
				Desired:         o.Desired,
				PreviousPackage: o.Package.Path,
				Package:         o.Package,
			}
			p.Diff.Digest = o.Diff
			if err = save(h.record("prepared", "one"), p); err != nil {
				t.Fatal(err)
			}
			callHost := func(name, want string) {
				t.Helper()
				data, e := json.Marshal(o)
				if e != nil {
					t.Fatal(e)
				}
				if name == "recover" {
					data = nil
				}
				out, e := h.command(t.Context(), name, o.ID, bytes.NewReader(data))
				if want == "" {
					if e == nil {
						t.Fatalf("%s allowed: %+v", name, out)
					}
					return
				}
				raw, _ := json.Marshal(out)
				var got struct {
					Phase     string
					Outcome   string
					Operation operation
				}
				if e != nil || json.Unmarshal(raw, &got) != nil || got.Phase != want || got.Outcome != outcomeReady ||
					got.Operation.ID != o.ID {
					t.Fatalf("%s: %s %v", name, raw, e)
				}
			}
			callHost("joint-reserve", "")
			h.JointGuard = []string{"true"}
			h.Controller = true
			callHost(jointReserve, "")
			if path == "reserved" {
				o.Package.Path = h.path("target")
				p.Package = o.Package
				if err = save(h.record("prepared", "one"), p); err != nil {
					t.Fatal(err)
				}
			}
			o.Watch = &watchReference{Host: "peer", ID: "watch"}
			h.all = map[string]settings{"peer": {Reach: []string{"sh", "-c", `cat "$0"`, h.path("watch")}}}
			peer := receipt{
				verdict: verdict{Outcome: outcomeRunning}, Joint: jointReserved,
				Operation: o, Switch: new(transition), PreviousPackage: p.PreviousPackage,
				Now: &observation{System: o.Previous, Profile: o.Previous},
			}
			peer.Operation.Host = "node"
			updatePeer := func(phase, system string) {
				t.Helper()
				peer.Joint = phase
				peer.Now.System, peer.Now.Profile = system, system
				if e := save(h.path("node"), peer); e != nil {
					t.Fatal(e)
				}
			}
			if path != "cancel" {
				o.After = []reference{{"node", o.ID}}
				h.all["node"] = settings{Reach: []string{"sh", "-c", `cat "$0"`, h.path("node")}}
				updatePeer(jointReserved, o.Previous)
			}
			watch := func(running bool) {
				t.Helper()
				w := watchRecord{
					verdict: verdict{Outcome: watchArmed},
					Running: running,
					Request: watchRequest{
						ID:        o.Watch.ID,
						Host:      o.Host,
						Operation: o.ID,
						Incident:  o.Incident,
						Deadline:  later + 1,
					},
				}
				if e := save(h.path("watch"), w); e != nil {
					t.Fatal(e)
				}
			}
			watch(true)
			if path == "cancel" {
				callHost("joint-cancel", "absent")
				if _, e := os.Stat(h.record(operations, o.ID)); !os.IsNotExist(e) {
					t.Fatal("absent cancellation wrote receipt")
				}
			}
			callHost("joint-reserve", "reserved")
			lock, lockErr := claim(h.lockPath(systemd, h.name))
			if lockErr != nil || lock == nil {
				t.Fatal("cannot simulate an active switch", lockErr)
			}
			callHost(jointStatus, jointReserved)
			o.ID = "missing"
			callHost("joint-cancel", "absent")
			o.ID = "first"
			lock.Close()
			callHost("joint-reserve", "reserved")
			o.Incident = "changed"
			callHost("joint-reserve", "")
			o.Incident = "incident"
			for _, cmd := range []string{"switch", "recover", "supervise", "joint-commit", "joint-finish"} {
				callHost(cmd, "")
			}
			o.ID = "second"
			callHost("switch", "")
			callHost("joint-reserve", "")
			o.ID = "first"
			checkHold := func(_ any, holdErr error) {
				t.Helper()
				if holdErr != nil {
					t.Fatal(holdErr)
				}
			}
			checkHold(h.hold("stop"))
			callHost("joint-activate", "")
			callHost("joint-return", "")
			if path == "cancel" {
				r, e := h.receipt(o.ID)
				if e != nil {
					t.Fatal(e)
				}
				r.Operation.Deadline = 1
				r.Switch.Deadline = 1
				r.Digest, e = digest(r.Operation)
				if e != nil {
					t.Fatal(e)
				}
				if e = h.store(r); e != nil {
					t.Fatal(e)
				}
				watch(false)
				h.Authority = []string{"false"}
				h.JointGuard = []string{"false"}
				callHost("joint-cancel", "")
				callHost(jointStatus, jointReserved)
				data, _ := json.Marshal(r.Operation)
				h.JointGuard = []string{"sh", "-c", `test "$1" = joint-cancel && test "$(cat)" = "$0"`, string(data)}
				callHost("joint-cancel", "cancelled")
				callHost("joint-cancel", "cancelled")
				callHost("joint-activate", "")
				r, e = h.receipt(o.ID)
				if e != nil || r.Restoration != nil || r.Switch.Phase != phaseSettled || r.Outcome != outcomeRefused ||
					h.noJoint() != nil {
					t.Fatalf("cancel: %+v %v", r, e)
				}
				return
			}
			checkHold(h.unhold("stop"))
			h.JointGuard = []string{"false"}
			callHost("joint-activate", "")
			h.JointGuard = []string{"true"}
			watch(false)
			callHost(jointActivate, "")
			watch(true)
			callHost("joint-check", "reserved")
			if path != "reserved" {
				updatePeer(jointActivated, o.Desired)
				callHost("joint-activate", "activated")
				callHost("joint-check", "activated")
				callHost("joint-cancel", "")
			}
			want, system := outcomeHealthy, o.Desired
			if path != "forward" {
				h.JointGuard = []string{"false"}
				callHost("joint-handback", "")
				h.JointGuard = []string{"true"}
				callHost("joint-handback", "reverted")
				callHost("joint-handback", "reverted")
				r, e := h.receipt(o.ID)
				if e != nil || r.Outcome != outcomeRunning || h.noJoint() == nil {
					t.Fatalf("premature release: %+v %v", r, e)
				}
				callHost("joint-cancel", "")
				callHost(jointCheck, "")
				updatePeer("reverted", o.Previous)
				checkHold(h.hold("stop"))
				callHost(jointCheck, "")
				checkHold(h.unhold("stop"))
				watch(false)
				callHost(jointCheck, "")
				watch(true)
				services := h.Services
				h.Services = nil
				callHost(jointCheck, "reverted")
				peer.Outcome = outcomeRestored
				peer.Now.Package, peer.Now.Healthy = peer.PreviousPackage, true
				updatePeer(jointReturned, o.Previous)
				callHost("joint-return", "")
				h.Services = services
				watch(false)
				callHost("joint-return", "")
				watch(true)
				h.Authority = []string{"false"}
				callHost("joint-return", "")
				h.Authority = []string{"true"}
				h.JointGuard = []string{"false"}
				callHost("joint-return", "")
				h.JointGuard = []string{"true"}
				callHost("joint-return", "returned")
				if e = h.noJoint(); e != nil {
					t.Fatal(e)
				}
				callHost("joint-commit", "")
				want, system = outcomeRestored, o.Previous
			} else {
				// A replacement sees the node's commit before the controller's.
				callHost(jointCommit, "")
				updatePeer(jointCommitted, o.Desired)
				watch(false)
				callHost(jointCheck, "")
				watch(true)
				callHost(jointCheck, jointActivated)
				callHost(jointHandback, "")
				callHost("joint-commit", "committed")
				callHost(jointCommit, jointCommitted)
				callHost("joint-status", "committed")
				callHost(jointCheck, jointCommitted)
				callHost("joint-return", "")
				callHost("joint-handback", "")
				peer.Outcome = outcomeHealthy
				peer.Now.Healthy = true
				peer.Now.Package = o.Package.Path
				peer.Now.Revision = o.Package.Revision
				updatePeer(jointFinished, o.Desired)
				writeRevision(strings.Repeat("b", 40))
				callHost(jointFinish, "")
				callHost(jointStatus, jointCommitted)
				writeRevision(o.Package.Revision)
				callHost("joint-finish", "finished")
				if _, e := h.recover(
					t.Context(),
					o.ID,
					&decision{
						ID:     "back",
						Action: actionRestore,
						Restore: &restoration{
							Permit:  o.Permit,
							From:    o.Desired,
							To:      o.Previous,
							Storage: []string{"old"},
							Seconds: 10,
						},
					},
				); e == nil {
					t.Fatal("ordinary recovery accepted post-commit restoration")
				}
				callHost("joint-handback", "")
			}
			r, err := h.status(t.Context(), o.ID)
			got, ok := r.(*receipt)
			if err != nil || !ok || got.Outcome != want || !got.Now.Healthy || !got.Now.at(system) {
				t.Fatalf("watch status: %+v %v", r, err)
			}
		})
	}
}

func TestJointPredecessor(t *testing.T) {
	t.Parallel()
	h := &host{name: "controller"}
	ref := reference{"peer", "peer-op"}
	r := &receipt{
		Operation: operation{
			After:   []reference{ref},
			Rollout: "roll",
			Package: artifact{Path: "pkg", NarHash: "hash", Revision: "revision"},
		},
		Switch: new(transition),
		Joint:  jointReserved,
	}
	peer := receipt{
		verdict:   verdict{Outcome: outcomeRunning},
		Joint:     jointReserved,
		Operation: r.Operation,
		Switch:    new(transition),
		Now:       &observation{System: "old", Profile: "old"},
	}
	peer.Operation.ID = ref.Operation
	peer.Operation.Host = ref.Host
	peer.Operation.Previous = "old"
	peer.Operation.Desired = "new"
	checkPeer := func(verb string, want bool) {
		t.Helper()
		if got := jointPrecedes(&peer, verb, r.Joint); got != want {
			t.Errorf("%s from %s with peer %+v at %+v: got %t", verb, r.Joint, peer, peer.Now, got)
		}
	}
	// Exercise transport and identity separately from the phase matrix.
	checkRemote := func(verb string, want bool) {
		t.Helper()
		data, err := json.Marshal(peer)
		if err != nil {
			t.Fatal(err)
		}
		const status = `test "$5 $6 $7" = "peer status peer-op" && printf %s "$0"`
		h.all = map[string]settings{"peer": {Reach: []string{"sh", "-c", status, string(data)}}}
		if err := h.jointPeers(t.Context(), r, verb); (err == nil) != want {
			t.Errorf("%s with peer %s: %v", verb, peer.Joint, err)
		}
	}
	h.Controller = true
	after := r.Operation.After
	r.Operation.After = nil
	r.Joint = "reverted"
	checkRemote(jointCheck, false)
	checkRemote("joint-return", false)
	r.Operation.After = after
	r.Joint = jointReserved
	checkRemote(jointReserve, true)
	checkPeer(jointActivate, false)
	peer.Joint = jointActivating
	peer.Now.Profile = "new"
	checkPeer(jointHandback, true)
	checkPeer(jointActivate, false)
	peer.Joint = jointActivated
	checkPeer(jointActivate, false)
	peer.Now.System = "new"
	checkPeer(jointActivate, true)
	peer.Operation.Package.NarHash = "other"
	checkRemote(jointActivate, false)
	peer.Operation.Package = r.Operation.Package
	peer.Operation.ID = "stale"
	checkRemote(jointActivate, false)
	peer.Operation.ID = ref.Operation
	r.Joint = jointActivated
	checkPeer(jointCommit, false)
	checkPeer(jointCheck, true)
	peer.Joint = jointCommitted
	peer.Now.Profile = "old"
	checkPeer(jointCheck, false)
	peer.Now.Profile = "new"
	checkPeer(jointActivate, false)
	checkRemote(jointCheck, true)
	checkPeer(jointCommit, true)
	checkPeer(jointHandback, false)
	r.Joint = jointCommitted
	checkPeer(jointCheck, true)
	checkPeer(jointFinish, false)
	peer.Joint = jointFinished
	peer.Outcome = outcomeHealthy
	peer.Now.Healthy = true
	peer.Now.Package = peer.Operation.Package.Path
	checkPeer(jointFinish, false)
	peer.Now.Revision = "stale"
	checkPeer(jointFinish, false)
	peer.Now.Revision = peer.Operation.Package.Revision
	checkPeer(jointFinish, true)
	r.Joint = "reverted"
	peer.Joint = jointActivated
	peer.Outcome = outcomeRunning
	checkPeer(jointCheck, false)
	peer.Joint = "reverted"
	peer.Now.System, peer.Now.Profile = "old", "old"
	checkPeer(jointCheck, true)
	checkPeer("joint-return", false)
	peer.Joint = jointReturned
	peer.Outcome = outcomeRestored
	peer.PreviousPackage = "oldpkg"
	checkPeer("joint-return", false)
	peer.Now.Package = peer.PreviousPackage
	checkPeer("joint-return", true)
	peer.Now.Healthy = false
	checkPeer("joint-return", false)
}

func TestJointWatchGuidance(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ phase, id, want string }{
		{"reverted", "op", "joint-status"}, {"", "wrong", "status"}, {"", "op", "recover"},
	} {
		h := &host{name: "watch"}
		h.State = t.TempDir()
		h.Receiver = []string{"sh", "-c", `cat > "$0"; echo '{"id":"incident","receipt":"ok"}'`, h.path("alert")}
		h.all = map[string]settings{"peer": {Reach: []string{"sh", "-c", `cat "$0"`, h.path("peer")}}}
		r := receipt{
			Joint:     test.phase,
			Operation: operation{ID: test.id, Incident: "incident"},
			verdict:   verdict{Outcome: outcomeFailed},
		}
		if err := save(h.path("peer"), r); err != nil {
			t.Fatal(err)
		}
		w := &watchRecord{Request: watchRequest{ID: "w", Incident: "incident", Host: "peer", Operation: "op"}, Read: 1}
		if err := h.advance(t.Context(), w); err != nil {
			t.Fatal(err)
		}
		var m message
		if found, err := load(
			h.path("alert"),
			&m,
		); err != nil || !found ||
			!strings.HasPrefix(m.Text, "Vada's switch on peer is "+m.Outcome+".") ||
			!strings.Contains(m.Recovery, " "+test.want+" op < /dev/null") {
			t.Errorf("%+v: %+v %v", test, m, err)
		}
	}
}

func TestWatchNeedsPairedCancellation(t *testing.T) {
	t.Parallel()
	h := &host{name: "watch"}
	h.State = t.TempDir()
	h.all = map[string]settings{"peer": {Reach: []string{"sh", "-c", `cat "$0"`, h.path("peer")}}}
	r := receipt{
		Joint: jointCancelled, Operation: operation{ID: "op", Host: "peer", Incident: "incident"},
		verdict: verdict{Outcome: outcomeRefused},
	}
	if err := save(h.path("peer"), r); err != nil {
		t.Fatal(err)
	}
	w := &watchRecord{verdict: verdict{Outcome: watchArmed}, Request: watchRequest{
		ID: "w", Incident: "incident", Host: "peer", Operation: "op", Deadline: time.Now().Add(time.Hour).UnixMilli(),
	}}
	h.JointGuard = []string{"false"}
	if err := h.advance(t.Context(), w); err != nil || w.Outcome != watchArmed {
		t.Fatal("watch lost before paired cancellation", w, err)
	}
	data, err := json.Marshal(r.Operation)
	if err != nil {
		t.Fatal(err)
	}
	h.JointGuard = []string{"sh", "-c", `test "$1" = joint-cancelled && test "$(cat)" = "$0"`, string(data)}
	if err = h.advance(t.Context(), w); err != nil || w.Outcome != watchDisarmed {
		t.Fatal(w, err)
	}
}
