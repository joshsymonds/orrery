package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// nodeModuleFile is the home-manager module, relative to this package's directory, which go test runs in.
const nodeModuleFile = "../../nix/home-manager.nix"

// nodeModuleBranches matches the if of the orrery-node ExecStart: the text after its then, which lists the controller
// form, and the text after its else, which lists the remote form and the flags both forms share.
var nodeModuleBranches = regexp.MustCompile(`(?s)\bthen\b(.*)\belse\b(.*)`)

// nodeModuleForms reads the ExecStart of the orrery-node unit of the home-manager module, and returns its controller
// form and its remote form, each with its whitespace collapsed to single spaces.
func nodeModuleForms(t *testing.T) (controller, remote string) {
	t.Helper()
	raw, err := os.ReadFile(nodeModuleFile)
	if err != nil {
		t.Fatalf("read the home-manager module: %v", err)
	}
	_, rest, ok := strings.Cut(string(raw), "ExecStart = lib.escapeShellArgs (")
	if !ok {
		t.Fatal("the module has no ExecStart of the orrery-node unit")
	}
	unit, _, ok := strings.Cut(rest, "Restart = ")
	if !ok {
		t.Fatal("the module's ExecStart is not followed by Restart")
	}
	branches := nodeModuleBranches.FindStringSubmatch(unit)
	if branches == nil {
		t.Fatal("the orrery-node ExecStart has no if between the controller form and the remote form")
	}
	return strings.Join(strings.Fields(branches[1]), " "), strings.Join(strings.Fields(branches[2]), " ")
}

// TestNodeModuleOnController reads the orrery-node ExecStart of the controller form. The controller's own node runs
// orrery node with its controller's name and --session-socket, the controller's sessions.sock. It takes neither --relay
// nor --secret-file, since it is on the session socket's machine.
func TestNodeModuleOnController(t *testing.T) {
	controller, _ := nodeModuleForms(t)
	for _, want := range []string{`"--controller" node.controller`, `"--session-socket" node.sessionSocket`} {
		if !strings.Contains(controller, want) {
			t.Errorf("the controller form's ExecStart lacks %s, want the controller's name and session socket; got %q",
				want, controller)
		}
	}
	for _, flag := range []string{"--relay", "--secret-file"} {
		if strings.Contains(controller, flag) {
			t.Errorf("the controller form's ExecStart passes %s, want no relay and no secret file; got %q",
				flag, controller)
		}
	}
}

// TestNodeModuleOnControllerRemoteUnchanged reads the orrery-node ExecStart of the remote form. A remote host's node
// still dials the controller's relay at the controller's address and relayPort, and it still passes the fleet secret
// file. It passes no --session-socket.
func TestNodeModuleOnControllerRemoteUnchanged(t *testing.T) {
	_, remote := nodeModuleForms(t)
	for _, want := range []string{
		`"--relay" "${node.addresses.${node.controller}}:${toString node.relayPort}"`,
		`"--secret-file" node.secretFile`,
	} {
		if !strings.Contains(remote, want) {
			t.Errorf(
				"the remote form's ExecStart lacks %s, want it as the module passed it before; got %q",
				want,
				remote,
			)
		}
	}
	if strings.Contains(remote, "--session-socket") {
		t.Errorf(
			"the remote form's ExecStart passes --session-socket, want only the controller form to; got %q",
			remote,
		)
	}
}
