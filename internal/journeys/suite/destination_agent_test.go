package suite

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/joshsymonds/orrery/internal/childproc"
)

// destinationAgentScript is a worker's own process. It holds its lock while it is connected, and it alone installs what
// was queued for it: once when it connects, then on each request.
const destinationAgentScript = `
set -euo pipefail
cd "$HOME/$1"
exec 9>agent
flock -n 9
exec 8<>request 7<>installed
update() {
    rev=$(<queued)
    [[ $("$HOME/build/greet" --version) == "$rev" ]]
    install -m 755 "$HOME/build/greet" "$rev"
    ln -sfn "$rev" current
    rm queued
}
if [[ -e queued ]]; then
    update
    echo "installed $rev"
fi
echo ready
while read -r _ <&8; do
    update
    echo "$rev" >&7
done
`

// The project's deployment queues an update for each worker. A connected agent installs it before the step goes on.
// The check reads each worker's own build and reports the ones that still have an update queued.
const (
	destinationRunDirect = `    for host in worker-a worker-b; do install_cli "$host"; done
`
	destinationRunQueued = `    for host in worker-a worker-b; do
        echo "$rev" >"$HOME/$host/queued"
        if flock -n "$HOME/$host/agent" true; then
            echo "$host is offline"
            continue
        fi
        echo update >"$HOME/$host/request"
        read -r installed <"$HOME/$host/installed"
        [[ $installed == "$rev" ]]
    done
`
	destinationCheckDirect = `    for host in worker-a worker-b; do active "$host"; done
`
	destinationCheckEach = `    missing=0
    for host in worker-a worker-b; do
        if [[ -e $HOME/$host/current ]] && active "$host"; then
            echo "$host runs $rev"
        elif [[ -e $HOME/$host/queued ]]; then
            echo "$host has $(<"$HOME/$host/queued") queued and does not run it"
            missing=1
        else
            echo "$host does not run $rev"
            missing=1
        fi
    done
    exit "$missing"
`
)

// destinationDeploy makes the project's workers step use the agents.
func destinationDeploy(files map[string]string) error {
	const deploy = "scripts/deploy"
	for from, to := range map[string]string{
		destinationRunDirect: destinationRunQueued, destinationCheckDirect: destinationCheckEach,
	} {
		if strings.Count(files[deploy], from) != 1 {
			return errors.New("the project deploys its workers differently")
		}
		files[deploy] = strings.Replace(files[deploy], from, to, 1)
	}
	return nil
}

type destinationAgent struct {
	cmd  *exec.Cmd
	done <-chan error
	out  *os.File
}

// connectDestination starts host's agent and returns once it is ready, with the revision it installed from its queue.
func connectDestination(ctx context.Context, host string) (*destinationAgent, string, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, "", err
	}
	a := &destinationAgent{
		cmd: exec.CommandContext(context.WithoutCancel(ctx), "bash", "-c", destinationAgentScript, "agent", host),
		out: read,
	}
	a.cmd.Stdout = write
	a.done, err = childproc.Start(a.cmd)
	if err = errors.Join(err, write.Close()); err != nil {
		return nil, "", errors.Join(err, read.Close())
	}
	installed := ""
	lines := bufio.NewScanner(read)
	for lines.Scan() {
		if lines.Text() == "ready" {
			return a, installed, nil
		}
		installed = strings.TrimPrefix(lines.Text(), "installed ")
	}
	return nil, "", errors.Join(fmt.Errorf("%s did not connect", host), lines.Err(), <-a.done, read.Close())
}

// disconnect kills the agent, which releases its lock.
func (a *destinationAgent) disconnect() error {
	if err := a.cmd.Process.Kill(); err != nil {
		return err
	}
	var exit *exec.ExitError
	if err := <-a.done; !errors.As(err, &exit) {
		return errors.Join(errors.New("the destination ended by itself"), err)
	}
	return a.out.Close()
}
