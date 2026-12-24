package peer

import "testing"

// The control groups of the lineages below. The controller and its unscoped sessions share controllerGroup.
const (
	initGroup       = "0::/init.scope\n"
	managerGroup    = "0::/user.slice/user@1000.service/init.scope\n"
	controllerGroup = "0::/user.slice/user@1000.service/app.slice/orreryd.service\n"
	loginGroup      = "0::/user.slice/session-3.scope\n"
	listenerGroup   = "0::/system.slice/sshd.service\n"
	rootGroup       = "0::/\n"
)

// proc is a process that leads its own session and group.
func proc(pid int, ticks uint64, cgroup string) process {
	return process{pid: pid, group: pid, session: pid, ticks: ticks, cgroup: cgroup}
}

// in returns p as a member of session, with a group of its own.
func in(p process, session int) process {
	p.session = session
	return p
}

// on returns p with a controlling terminal.
func on(p process) process {
	p.tty = 34816
	return p
}

// lineOf returns ps, each the child of the next.
func lineOf(ps ...process) []process {
	for i := range ps[:len(ps)-1] {
		ps[i].parent = ps[i+1].pid
	}
	return ps
}

// A line is detached when it reaches the root's line at a process that could have adopted it, and nothing else tells it
// from what the root started.
func TestDetached(t *testing.T) {
	first := proc(1, 1, initGroup)
	manager := proc(10, 10, managerGroup)
	service := lineOf(proc(100, 100, controllerGroup), manager, first)

	listener := proc(20, 5, listenerGroup)
	login := proc(30, 50, loginGroup)
	shell := on(proc(31, 51, loginGroup))
	manual := lineOf(in(proc(100, 100, loginGroup), 31), shell, login, listener, first)
	daemonized := lineOf(proc(100, 100, loginGroup), first)

	bare := proc(1, 1, rootGroup)
	container := lineOf(proc(100, 100, rootGroup), bare)

	// A terminal server that runs the controller in one of its panes.
	server := proc(40, 40, loginGroup)
	pane := lineOf(on(proc(100, 100, loginGroup)), server, first)

	for _, tc := range []struct {
		name       string
		line, root []process
		want       bool
	}{
		{"daemon in the service", lineOf(proc(200, 200, controllerGroup), manager, first), service, true},
		{
			"child of a daemon in the service",
			lineOf(in(proc(201, 201, controllerGroup), 200), proc(200, 200, controllerGroup), manager, first), service, true,
		},
		{
			"terminal under a daemon in the service",
			lineOf(on(proc(201, 201, controllerGroup)), proc(200, 200, controllerGroup), manager, first), service, true,
		},
		{"daemon as old as the controller", lineOf(proc(200, 100, controllerGroup), manager, first), service, true},
		{"daemon of a manual controller", lineOf(proc(200, 200, loginGroup), first), manual, true},
		{"daemon beside a container's first process", lineOf(proc(200, 200, rootGroup), bare), container, true},
		{"orphan in its old session in a container", lineOf(in(proc(200, 200, rootGroup), 1), bare), container, true},
		{"daemon adopted within the login", lineOf(proc(200, 200, loginGroup), server, first), pane, true},
		{"orphan adopted within the login", lineOf(in(proc(200, 200, loginGroup), 150), server, first), pane, true},
		{"terminal server started after the controller", lineOf(on(proc(201, 201, loginGroup)),
			proc(200, 200, loginGroup), first), daemonized, true},

		{"login shell beside the service", lineOf(shell, login, listener, first), service, false},
		{
			"later login shell beside the service",
			lineOf(on(proc(301, 301, loginGroup)), proc(300, 300, loginGroup), listener, first), service, false,
		},
		{
			"terminal server of a login beside the service",
			lineOf(on(proc(301, 301, loginGroup)), proc(300, 300, loginGroup), first), service, false,
		},
		{"login shell that started the controller", lineOf(shell, login, listener, first), manual, false},
		{
			"command in the shell that started the controller",
			lineOf(in(proc(200, 200, loginGroup), 31), shell, login, listener, first), manual, false,
		},
		{"login shell of a daemonized controller", lineOf(shell, login, listener, first), daemonized, false},
		{
			"terminal server older than a daemonized controller",
			lineOf(on(proc(201, 201, loginGroup)), server, first), daemonized, false,
		},
		{"another pane of the controller's terminal server",
			lineOf(on(proc(200, 200, loginGroup)), server, first), pane, false},
		{"process that entered a container", lineOf(proc(200, 200, rootGroup)), container, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := detached(tc.line, tc.root); got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
