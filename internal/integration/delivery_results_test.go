package integration_test

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProbeFollow(t *testing.T) {
	for _, tc := range []struct {
		outcome, verdict string
		alerts           int
	}{{"complete", "pass", 0}, {"loss", "fail", 1}, {"stale", "unknown", 0}} {
		outcome := tc.outcome
		t.Run(outcome, func(t *testing.T) {
			f := newProbeFleet(t)
			f.record = t.TempDir()
			// The only original holder is local. No further canary calls are needed after health.
			shell := filepath.Join(f.root, "canary-shell")
			writeFile(t, shell, "#!"+f.shell+"\nexec sh -c \"$1\"\n", 0o700)
			hosts, _ := f.plan["hosts"].(fields)
			canary, _ := hosts[probeCanary].(fields)
			canary["shell"] = []string{shell}
			f.startController(t, priorBuild)
			f.startCanary(t, priorBuild)
			f.settles(t, f.request("baseline", "canary", probeCanary, shippedBuild), "passed")
			f.replaceCanary(t, shippedBuild)
			f.settles(t, f.request("health", "canary", probeCanary, shippedBuild), "passed")
			id, dir := f.working(t, "original", "")
			f.settles(t, f.following("switch", "canary"), "passed")
			f.stopController(t)
			f.startController(t, shippedBuild)
			health := f.request("health", "switch", testHost, shippedBuild)
			f.settles(t, health, "passed", "outstanding", id)
			calls := filepath.Join(f.root, "after-health")
			writeFile(t, shell, "#!"+f.shell+"\necho called >>"+calls+"\nexec sh -c \"$1\"\n", 0o700)

			record := followFiles(t, f.record, "*.json", 1)[0]
			before := strings.Join(readLines(t, record), "\n")
			args := []string{"--rollout", health.Rollout, "--operation", health.Operation}
			for _, wrong := range [][]string{
				{"--rollout", "other", "--operation", health.Operation},
				{"--rollout", health.Rollout, "--operation", "canary"},
			} {
				f.followOutcome(t, "stale", wrong...)
			}
			if strings.Join(readLines(t, record), "\n") != before {
				t.Fatal("a stale request changed the record")
			}

			cmd := f.command(t, "follow", args...)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			log := bufio.NewReader(out)
			line, err := log.ReadString('\n')
			if err != nil || !strings.Contains(line, "pending") || !strings.Contains(line, id) {
				t.Fatalf("want pending original result, got %q (%v)", line, err)
			}
			// The supervisor can still take the lock and replay the healthy answer.
			f.answers(t, health, "passed", id)
			switch outcome {
			case "stale":
				show := f.hideCanary(t)
				f.answers(t, health.window(1), "unknown")
				show()
			case "complete":
				f.working(t, "later", "")
				stepReadoptTouch(t, filepath.Join(dir, "fakeclaude.release"))
				f.finishedOnce(t, id, dir)
			case "loss":
				f.stopController(t)
				f.killHolder(t, id)
			}
			rest, err := io.ReadAll(log)
			if err != nil {
				t.Fatal(err)
			}
			if err = cmd.Wait(); err != nil || !strings.Contains(string(rest), outcome) {
				t.Fatalf("want %s, got %q (%v)", outcome, rest, err)
			}

			saved := strings.Join(readLines(t, record), "\n")
			var evidence struct {
				Phases map[string][]probeReport `json:"phases"`
			}
			if err = json.Unmarshal([]byte(saved), &evidence); err != nil {
				t.Fatal(err)
			}
			attempts := evidence.Phases["follow"]
			if len(attempts) == 0 || attempts[0].Verdict != "unknown" ||
				attempts[len(attempts)-1].Verdict != tc.verdict {
				t.Fatalf("missing original observations: %+v", attempts)
			}
			if outcome == "loss" {
				alert := followFiles(t, f.record, "*.alert", 1)[0]
				message := strings.Join(readLines(t, alert), "\n")
				for _, want := range []string{health.Rollout, health.Operation, id} {
					if !strings.Contains(message, want) {
						t.Fatalf("alert missing %s: %s", want, message)
					}
				}
				// Simulate a restart between saving the loss and writing the alert.
				if err = os.Remove(alert); err != nil {
					t.Fatal(err)
				}
			} else {
				f.stopController(t)
			}
			f.followOutcome(t, outcome, args...)
			followFiles(t, f.record, "*.alert", tc.alerts)
			if _, err = os.Stat(calls); outcome != "stale" && !os.IsNotExist(err) {
				t.Fatal("follow contacted a host with no original work")
			}
			if strings.Join(readLines(t, record), "\n") != saved {
				t.Fatal("replaying a settled follow changed its evidence")
			}
		})
	}
}

func followFiles(t *testing.T, dir, pattern string, count int) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil || len(files) != count {
		t.Fatalf("want %d %s, got %v (%v)", count, pattern, files, err)
	}
	return files
}

func (f *probeFleet) followOutcome(t *testing.T, outcome string, args ...string) {
	t.Helper()
	out, err := f.command(t, "follow", args...).CombinedOutput()
	if err != nil || !strings.Contains(string(out), outcome) {
		t.Fatalf("want %s, got %q (%v)", outcome, out, err)
	}
}
