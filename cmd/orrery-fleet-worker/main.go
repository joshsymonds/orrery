// Command orrery-fleet-worker is a disposable stdio session, not a daemon.
// Only a private launcher can hand it a connected destination owner on fd 4
// (fd 3 is reserved for the sealed executable). Neither side can name a path.
package main

import (
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/fleettransport"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "fleet-stdio" || session() != nil {
		os.Exit(1)
	}
}

func session() error {
	hello, err := fleettransport.ReadFrame(os.Stdin)
	if err != nil || hello.GetHello() == nil {
		return fleettransport.ErrFrame
	}
	const imageFD, ownerFD = 3, 4
	const required = unix.F_SEAL_WRITE | unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_SEAL
	seals, err := unix.FcntlInt(imageFD, unix.F_GET_SEALS, 0)
	var image, running unix.Stat_t
	if err != nil || seals&required != required || unix.Fstat(imageFD, &image) != nil ||
		unix.Stat("/proc/self/exe", &running) != nil || image.Dev != running.Dev || image.Ino != running.Ino {
		return fleettransport.ErrLinkLost
	}
	peer, err := unix.Getpeername(ownerFD)
	if _, ok := peer.(*unix.SockaddrUnix); err != nil || !ok {
		return fleettransport.ErrLinkLost
	}
	owner := os.NewFile(ownerFD, "destination")
	defer owner.Close()
	if err := fleettransport.WriteFrame(owner, hello); err != nil {
		return fleettransport.ErrLinkLost
	}
	// This process owns only these pipes. Exiting either pump closes the
	// subscription, never the supervisor or its process scope.
	done := make(chan error, 2)
	go func() { done <- relay(os.Stdin, owner) }()
	go func() { done <- relay(owner, os.Stdout) }()
	return <-done
}

func relay(from io.Reader, to io.Writer) error {
	for {
		frame, err := fleettransport.ReadFrame(from)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fleettransport.ErrLinkLost
		}
		if err := fleettransport.WriteFrame(to, frame); err != nil {
			return fleettransport.ErrLinkLost
		}
	}
}
