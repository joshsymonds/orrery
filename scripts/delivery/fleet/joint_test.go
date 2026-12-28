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
	t.Parallel()
	for _, back := range []bool{true, false} {
		t.Run(fmt.Sprintf("handback=%t", back), func(t *testing.T) {
			t.Parallel()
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
			if err = os.WriteFile(
				h.path("share", "orrery", "commit"),
				[]byte(o.Package.Revision),
				privateFile,
			); err != nil {
				t.Fatal(err)
			}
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
			o.Watch = &watchReference{Host: "peer", ID: "watch"}
			h.all = map[string]settings{"peer": {Reach: []string{"sh", "-c", `cat "$0"`, h.path("watch")}}}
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
			callHost("joint-reserve", "reserved")
			lock, lockErr := claim(h.lockPath(systemd, h.name))
			if lockErr != nil || lock == nil {
				t.Fatal("cannot simulate an active switch", lockErr)
			}
			callHost(jointStatus, jointReserved)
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
			if _, err = h.hold("stop"); err != nil {
				t.Fatal(err)
			}
			callHost("joint-activate", "")
			if _, err = h.unhold("stop"); err != nil {
				t.Fatal(err)
			}
			h.JointGuard = []string{"false"}
			callHost("joint-activate", "")
			h.JointGuard = []string{"true"}
			watch(false)
			callHost(jointActivate, "")
			watch(true)
			callHost("joint-check", "reserved")
			callHost("joint-activate", "activated")
			callHost("joint-check", "activated")
			want, system := outcomeHealthy, o.Desired
			if back {
				h.JointGuard = []string{"false"}
				callHost("joint-handback", "")
				h.JointGuard = []string{"true"}
				callHost("joint-handback", "returned")
				callHost("joint-commit", "")
				want, system = outcomeRestored, o.Previous
			} else {
				callHost("joint-commit", "committed")
				callHost("joint-status", "committed")
				callHost("joint-handback", "")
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
			if err != nil || !ok || got.Outcome != want || !got.Now.at(system) {
				t.Fatalf("watch status: %+v %v", r, err)
			}
		})
	}
}

func TestJointPredecessor(t *testing.T) {
	t.Parallel()
	h := &host{name: "controller"}
	h.State = t.TempDir()
	h.all = map[string]settings{"peer": {Reach: []string{"sh", "-c", `cat "$0"`, h.path("peer")}}}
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
		if err := save(h.path("peer"), peer); err != nil {
			t.Fatal(err)
		}
		if err := h.jointPeers(t.Context(), r, verb); (err == nil) != want {
			t.Fatalf("%s with peer %s: %v", verb, peer.Joint, err)
		}
	}
	checkPeer(jointReserve, true)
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
	checkPeer(jointActivate, false)
	peer.Operation.Package = r.Operation.Package
	peer.Operation.ID = "stale"
	checkPeer(jointActivate, false)
	peer.Operation.ID = ref.Operation
	r.Joint = jointActivated
	checkPeer(jointCommit, false)
	peer.Joint = jointCommitted
	checkPeer(jointCommit, true)
	checkPeer(jointHandback, false)
	r.Joint = jointCommitted
	checkPeer(jointFinish, false)
	peer.Joint = jointFinished
	peer.Outcome = outcomeHealthy
	peer.Now.Healthy = true
	checkPeer(jointFinish, true)
}
