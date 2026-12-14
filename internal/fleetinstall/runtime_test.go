//go:build linux

package fleetinstall

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
)

type runtimeSite struct {
	Measurement
	pins fleet.ExecutionPins
}

func (s runtimeSite) Installed(context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
	return fleet.Authority{}, s.pins, nil
}

func TestFleetR9_ReleaseRuntime(t *testing.T) {
	const commit = "1234567890123456789012345678901234567890"
	system := map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH]
	digest := func(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }
	helper, runner := digest("worker"), digest("bubblewrap")
	approved := fmt.Sprintf("orrery-fleet-runtime-v1 %s 1 %s %s %s\n", system, commit, helper, runner)
	for _, name := range []string{
		"verified", "wrong-release", "altered-helper", "altered-runner", "stale-descriptor", "unsupported",
		"writable", "wrong-deployment", "wrong-commit-file", "site-mismatch",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			record := RuntimeRelease{Output: root, Commit: commit, DescriptorSHA256: digest(approved)}
			worker, bwrap, descriptor, marker := "worker", "bubblewrap", approved, commit+"\n"
			switch name {
			case "wrong-release":
				record.Commit = strings.Repeat("a", 40)
			case "altered-helper":
				worker = "replacement"
			case "altered-runner":
				bwrap = "replacement"
			case "stale-descriptor":
				record.DescriptorSHA256 = digest("new approved descriptor")
			case "unsupported":
				descriptor = strings.Replace(approved, system, "aarch64-darwin", 1)
				record.DescriptorSHA256 = digest(descriptor)
			case "wrong-deployment":
				record.Output = root + "-other"
			case "wrong-commit-file":
				marker = ""
			}
			write := func(relative, data string, mode os.FileMode) string {
				t.Helper()
				path := filepath.Join(root, relative)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(data), mode); err != nil {
					t.Fatal(err)
				}
				return path
			}
			hp := write("bin/orrery-fleet-worker", worker, 0o555)
			rp := write("libexec/orrery/bwrap", bwrap, 0o555)
			write("share/orrery/commit", marker, 0o444)
			write("share/orrery/fleet-runtime", descriptor, 0o444)
			for _, dir := range []string{".", "bin", "share", "share/orrery", "libexec", "libexec/orrery"} {
				path := filepath.Join(root, dir)
				if name == "writable" && dir == "bin" {
					continue
				}
				if err := os.Chmod(path, 0o555); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.Chmod(path, 0o700); err != nil {
						t.Error(err)
					}
				})
			}
			reader := RuntimeReader{
				Deployment: func(context.Context) (string, error) { return root, nil },
				Release:    func(context.Context) (RuntimeRelease, error) { return record, nil },
			}
			var verify VerifyRuntime = reader.Verify
			got, err := verify(t.Context(), commit)
			if name != "verified" && name != "site-mismatch" {
				if err == nil || got.Helper != "" || got.Provisioner != "" {
					t.Fatal("unapproved installation returned")
				}
				return
			}
			if err != nil || got.Commit != commit || got.Helper != hp || got.Provisioner != rp ||
				got.Pins.Helper.GetSha256() != helper || got.Pins.Runner.GetSha256() != runner ||
				got.Pins.Helper.GetVersion() != commit || got.Pins.Runner.GetVersion() != commit {
				t.Fatalf("runtime %+v: %v", got, err)
			}
			if name == "site-mismatch" {
				got.Pins.Runner.Sha256 = helper
			}
			var site Measurement = RuntimeMeasurement{Measurement: runtimeSite{pins: got.Pins}, Reader: reader, Commit: commit}
			if _, _, err = site.Installed(t.Context()); (err != nil) != (name == "site-mismatch") {
				t.Fatalf("destination verification: %v", err)
			}
			if name == "verified" {
				t.Logf("verified helper %s and runner %s", helper, runner)
				record.DescriptorSHA256 = ""
				if _, _, err = site.Installed(t.Context()); err == nil {
					t.Fatal("destination reused revoked approval")
				}
			}
		})
	}
}
