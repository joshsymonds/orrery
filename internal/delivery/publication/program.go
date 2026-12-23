package publication

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
)

// Capture runs the accepted program as its owner does at the destination, and returns what capture.Run returns. argv[0]
// must be the destination, and the command runs in the destination's directory. Nothing runs, and ExitCode is -1, unless
// the destination then holds the artifact in a file its owner can run.
//
// What runs is a copy of the artifact in sealed memory, so neither a program that takes the destination's place after
// that check, before or during the run, nor a write to the installed file changes it. Only the artifact is held this
// way: its interpreter, its libraries and other files it opens are what the machine has at the time. The copy takes as
// much memory as the artifact until the program ends, and needs Linux 6.3 with executable memory files allowed
// (vm.memfd_noexec below 2).
//
// The program has no path of its own. A compiled program gets argv as given, but /proc/self/exe does not lead to the
// destination, so it finds no file or library relative to that. The kernel gives a script the name of an open file,
// /proc/self/fd/3, in place of argv[0]. The script can read or run itself by that name, and finds the files beside the
// destination in its working directory, not beside $0. An interpreter that insists on its script's real path, as Node.js
// does, fails to find it.
func (t Target) Capture(ctx context.Context, argv []string) (capture.Result, error) {
	program, err := t.pin(ctx, argv)
	if err != nil {
		return capture.Result{ExitCode: capture.NoExit}, err
	}
	defer program.Close()
	result, err := capture.RunProgram(ctx, filepath.Dir(t.Destination), program, argv)
	if err != nil {
		return result, fmt.Errorf("publication: run %s: %w", t.Destination, err)
	}
	return result, nil
}

// pin checks that argv runs the destination and that the destination holds the artifact, and returns the artifact ready
// to run.
func (t Target) pin(ctx context.Context, argv []string) (*os.File, error) {
	if len(argv) == 0 || argv[0] != t.Destination {
		return nil, fmt.Errorf("publication: the command must start with the destination %s", t.Destination)
	}
	program, err := t.resolve(ctx)
	if err != nil {
		return nil, err
	}
	found, err := t.observe(program)
	if err != nil {
		return nil, err
	}
	if !found.confirmed {
		return nil, fmt.Errorf("publication: %s does not hold %q of revision %s as a program its owner can run",
			t.Destination, t.Artifact, t.Revision)
	}
	return t.seal(ctx, program)
}

// seal returns program in a memory file that nothing can change any more.
func (t Target) seal(ctx context.Context, program artifact) (*os.File, error) {
	fd, err := unix.MemfdCreate("orrery-publication", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING|unix.MFD_EXEC)
	if err != nil {
		return nil, fmt.Errorf("publication: create a memory file for %s: %w", t.Destination, err)
	}
	file := os.NewFile(uintptr(fd), "memory file")
	if _, err = t.copyBlob(ctx, program, file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	const seals = unix.F_SEAL_WRITE | unix.F_SEAL_GROW | unix.F_SEAL_SHRINK | unix.F_SEAL_SEAL
	if _, err = unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, seals); err != nil {
		return nil, errors.Join(
			fmt.Errorf("publication: seal the memory file for %s: %w", t.Destination, err), file.Close())
	}
	return file, nil
}
