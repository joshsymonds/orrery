package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func TestFleetR7_Worker(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "helper")
	build := exec.CommandContext(t.Context(), "go", "build", "-buildmode=exe", "-o", exe, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build helper: %s: %v", data, err)
	}
	hello := &wire.Frame{Version: 1, Operation: &wire.Frame_Hello{Hello: &wire.Hello{Challenge: []byte("invented")}}}
	var input bytes.Buffer
	if err := fleettransport.WriteFrame(&input, hello); err != nil {
		t.Fatal(err)
	}
	newer := bytes.Clone(input.Bytes())
	newer[5] = 2
	for _, tc := range []struct {
		name, arg string
		data      []byte
	}{
		{"unsupported-command", "start", input.Bytes()},
		{"no-private-owner", "fleet-stdio", input.Bytes()},
		{"malformed", "fleet-stdio", []byte("\x00\x00\x00\x01!")},
		{"unsupported-version", "fleet-stdio", newer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), exe, tc.arg)
			cmd.Env = []string{}
			cmd.Stdin = bytes.NewReader(tc.data)
			var owner, session *os.File
			if tc.name != "no-private-owner" {
				pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
				if err != nil {
					t.Fatal(err)
				}
				owner, session = os.NewFile(uintptr(pair[0]), "owner"), os.NewFile(uintptr(pair[1]), "peer")
				defer owner.Close()
				cmd.ExtraFiles = []*os.File{nil, session}
			}
			var exit *exec.ExitError
			if out, err := cmd.CombinedOutput(); !errors.As(err, &exit) || exit.ExitCode() != 1 || len(out) != 0 {
				t.Fatal("expected silent refusal")
			}
			if owner != nil {
				if err := session.Close(); err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(owner)
				if err != nil || len(data) != 0 {
					t.Fatal("invalid request reached destination")
				}
			}
			t.Log("actual helper refused with exit 1; zero stdout/stderr bytes, nothing forwarded")
		})
	}
}
