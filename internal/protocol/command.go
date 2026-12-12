package protocol

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

// CommandLine describes orrery's global flags and the arguments starting at its subcommand.
type CommandLine struct {
	Name, Socket, DaemonSocket string
	Args                       []string
}

// ParseCommand identifies the subcommand for both dispatch and orreryd's verification of an orrery serve peer.
// The caller supplies the words after argv[0]. A global flag's value must never be mistaken for the subcommand.
func ParseCommand(args []string) (CommandLine, error) {
	var cmd CommandLine
	flags := flag.NewFlagSet("orrery", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&cmd.Name, "L", "", "tmux server name")
	flags.StringVar(&cmd.Socket, "S", "", "tmux server socket path")
	flags.StringVar(&cmd.DaemonSocket, "socket", "", "orreryd socket path")
	if err := flags.Parse(args); err != nil {
		return CommandLine{}, fmt.Errorf("%w", err)
	}
	if cmd.Name != "" && cmd.Socket != "" {
		return CommandLine{}, errors.New("-L and -S are mutually exclusive")
	}
	cmd.Args = flags.Args()
	return cmd, nil
}
