package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/buildinfo"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// The facts a hosts command names: each host on the candidate or needing none, each host waiting on its inbox item,
// each host never heard on the fleet protocol waiting on its item, each host waiting on an inbox item for a commit that
// contains the candidate, each such host never heard, and each host that needs an update and has none queued.
const (
	factNoHosts     = "no hosts.toml hosts: nothing to switch"
	factOnCandidate = "host %s: on candidate %s"
	factNeedsNone   = "host %s: needs no update to candidate %s"
	factWaiting     = "host %s: waiting on inbox item %s, an UpdateOrrery for candidate %s"
	factNeverHeard  = "host %s: never heard on the fleet protocol, waiting on inbox item %s, an UpdateOrrery for " +
		"candidate %s: " + neverHeardTail
	factWaitingContains    = "host %s: waiting on inbox item %s, an UpdateOrrery for %s, which contains candidate %s"
	factNeverHeardContains = "host %s: never heard on the fleet protocol, waiting on inbox item %s, an UpdateOrrery " +
		"for %s, which contains candidate %s: " + neverHeardTail
	factNeedsUpdate = "host %s: needs an update to candidate %s and has none queued: %s"
)

// neverHeardTail says what a never-heard host's waiting item needs before the host takes it.
const neverHeardTail = "the item waits until the host's agent runs a build that speaks the fleet protocol, and an " +
	"agent older than the protocol takes no work and must be switched to it once outside the release"

// The flags of `orrery-deploy hosts`, beyond -candidate, which every subcommand takes.
const (
	flagPackage = "package"
	flagNix     = "nix"
)

// hostsUsageLine is the form of the hosts command line, which a refused one is answered with.
const hostsUsageLine = "usage: orrery-deploy hosts check|run -candidate SHA -package PACKAGE -nix FILE... -- RUN..."

// hostSlot is the placeholder the run argv holds where a host's name goes.
const hostSlot = "{host}"

// sessionBaseURL is the URL the Hosts client sends its calls to. Its transport dials the session socket for every
// request, so the host name is never resolved.
const sessionBaseURL = "http://orreryd"

// hostsInvocation is a parsed `hosts` command line: its mode, the candidate, the package whose build decides which
// hosts need an update, the nix files the package is built with, and the install argv each host is queued with.
type hostsInvocation struct {
	mode      string
	candidate string
	pkg       string
	nix       []string
	run       []string
}

// parseHosts reads `<mode> -candidate SHA -package PKG -nix FILE... -- RUN...` from args, the arguments after `hosts`.
// The mode is check or run. Every flag is required, at least one -nix is given, and the run argv after -- is required.
// Any refusal wraps errUsage.
func parseHosts(args []string) (hostsInvocation, error) {
	if len(args) == 0 {
		return hostsInvocation{}, fmt.Errorf("%w: %s takes check or run", errUsage, subcommandHosts)
	}
	inv := hostsInvocation{mode: args[0]}
	if inv.mode != modeCheck && inv.mode != modeRun {
		return hostsInvocation{}, fmt.Errorf("%w: unknown mode %q", errUsage, inv.mode)
	}
	flags := flag.NewFlagSet(subcommandHosts+" "+inv.mode, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&inv.candidate, flagCandidate, "", "the commit the release carries")
	flags.StringVar(&inv.pkg, flagPackage, "", "the Go package whose build decides which hosts need the candidate")
	var nix repeatedFlag
	flags.Var(&nix, flagNix, "a repository-relative file the package's nix build reads")
	if err := flags.Parse(args[1:]); err != nil {
		return hostsInvocation{}, fmt.Errorf("%w: %w", errUsage, err)
	}
	inv.nix = nix
	inv.run = flags.Args()
	if err := hostsProblem(inv); err != nil {
		return hostsInvocation{}, err
	}
	return inv, nil
}

// hostsProblem returns why inv is refused, wrapping errUsage, or nil when inv is well formed: -candidate and -package
// are set, at least one -nix is given and none is blank, and the run argv after -- is given with no blank element.
func hostsProblem(inv hostsInvocation) error {
	switch {
	case isBlank(inv.candidate):
		return fmt.Errorf("%w: -%s: %s", errUsage, flagCandidate, reasonMissing)
	case isBlank(inv.pkg):
		return fmt.Errorf("%w: -%s: %s", errUsage, flagPackage, reasonMissing)
	case len(inv.nix) == 0:
		return fmt.Errorf("%w: -%s: %s", errUsage, flagNix, reasonMissing)
	case slices.ContainsFunc(inv.nix, isBlank):
		return fmt.Errorf("%w: -%s: %s", errUsage, flagNix, reasonBlank)
	case len(inv.run) == 0:
		return fmt.Errorf("%w: the run argv after -- is %s", errUsage, reasonMissing)
	case slices.ContainsFunc(inv.run, isBlank):
		return fmt.Errorf("%w: the run argv after --: %s", errUsage, reasonBlank)
	}
	return nil
}

// isBlank reports whether text is empty or only white space.
func isBlank(text string) bool {
	return strings.TrimSpace(text) == ""
}

// hostsMain runs the hosts subcommand. args are the arguments after `hosts`: the mode, then the flags and the run argv.
func (d *deploy) hostsMain(ctx context.Context, args []string) int {
	inv, err := parseHosts(args)
	if err != nil {
		return d.refuse(err)
	}
	label := subcommandHosts + " " + inv.mode
	candidate, err := d.resolveCandidate(ctx, inv.candidate)
	if err != nil {
		return d.fail(label, err)
	}
	hosts, err := d.hosts()
	if err != nil {
		return d.fail(label, err)
	}
	h := &updateHosts{d: d, candidate: candidate, pkg: inv.pkg, nix: inv.nix, run: inv.run, hosts: hosts}
	if inv.mode == modeCheck {
		return d.checkDeploy(ctx, h, label)
	}
	if err = d.carry(ctx, h); err != nil {
		return d.fail(label, err)
	}
	return exitHeld
}

// updateHosts is a hosts command's step: it queues, in the inbox of each host the controller lists, an UpdateOrrery
// that installs the candidate, for each host that needs one, and checks that each host runs the candidate or has it
// queued. It reads the hosts and queues through the controller's Hosts service, and the package's files from the
// candidate's worktree.
type updateHosts struct {
	d         *deploy
	candidate string
	pkg       string
	nix       []string
	run       []string
	hosts     fleetv1connect.HostsClient
	// queue names the hosts that need an update to the candidate and have none queued, each with the ids of the
	// unsettled updates its queued one supersedes, which act queues. check sets it.
	queue []hostQueue
}

// hostQueue is a host the step queues an update on: its name, and the ids of its unsettled updates the queued one
// supersedes.
type hostQueue struct {
	name       string
	supersedes []string
}

// check reads each host the controller lists. It holds when every host needs no update to the candidate or has an
// UpdateOrrery for it, or for a commit that contains it, unsettled in its inbox. With no host listed it holds with
// factNoHosts, and reads no file. It returns an error when git cannot read the ancestry of the commits an inbox names.
func (h *updateHosts) check(ctx context.Context) (verdict, error) {
	list, err := h.hosts.List(ctx, connect.NewRequest(&fleetv1.HostsListRequest{}))
	if err != nil {
		return verdict{}, fmt.Errorf("list the controller's hosts: %w", err)
	}
	records := list.Msg.GetHosts()
	if len(records) == 0 {
		return verdict{held: true, facts: []string{factNoHosts}}, nil
	}
	files, err := h.packageFiles()
	if err != nil {
		return verdict{}, err
	}
	h.queue = nil
	var facts, whys []string
	for _, record := range records {
		fact, why, hostErr := h.checkHost(ctx, record, files)
		if hostErr != nil {
			return verdict{}, hostErr
		}
		facts = append(facts, fact)
		if why != "" {
			whys = append(whys, why)
		}
	}
	return verdict{held: len(whys) == 0, facts: facts, why: strings.Join(whys, "; ")}, nil
}

// checkHost returns the fact that names the host of record, and why the host needs an update that its inbox does not
// hold, or "" when it needs none or has one waiting. A host that needs an update and has none that holds the candidate
// or a commit containing it is added to the queue, with the ids of the updates a queued one supersedes. It returns an
// error when git cannot read the ancestry of the commits its inbox names.
func (h *updateHosts) checkHost(
	ctx context.Context,
	record *fleetv1.HostRecord,
	files map[string]bool,
) (fact, why string, err error) {
	name := record.GetName()
	need := h.needOf(ctx, record, files)
	if need == "" {
		if record.GetBuild() == h.candidate {
			return fmt.Sprintf(factOnCandidate, name, h.candidate), "", nil
		}
		return fmt.Sprintf(factNeedsNone, name, h.candidate), "", nil
	}
	if id, waiting := queuedFor(record, h.candidate); waiting {
		if record.GetHeard() == 0 {
			return fmt.Sprintf(factNeverHeard, name, id, h.candidate), "", nil
		}
		return fmt.Sprintf(factWaiting, name, id, h.candidate), "", nil
	}
	containing, superseded, err := h.readUpdates(ctx, record)
	if err != nil {
		return "", "", fmt.Errorf("read the updates of host %s: %w", name, err)
	}
	if containing != nil {
		target := containing.GetTargetBuild()
		if record.GetHeard() == 0 {
			return fmt.Sprintf(factNeverHeardContains, name, containing.GetId(), target, h.candidate), "", nil
		}
		return fmt.Sprintf(factWaitingContains, name, containing.GetId(), target, h.candidate), "", nil
	}
	h.queue = append(h.queue, hostQueue{name: name, supersedes: superseded})
	return fmt.Sprintf(factNeedsUpdate, name, h.candidate, need),
		fmt.Sprintf("host %s needs an update to candidate %s and has none queued: %s", name, h.candidate, need), nil
}

// readUpdates reads the unsettled updates of record that the candidate bears on. It returns the first whose target is
// a descendant of the candidate, which contains it, or nil when none is, and otherwise the ids of those whose target is
// a proper ancestor of the candidate, which a queued update supersedes. An update whose target is not a full commit, or
// is not a commit the repository holds, bears on neither. A git failure reading ancestry is returned.
func (h *updateHosts) readUpdates(
	ctx context.Context,
	record *fleetv1.HostRecord,
) (containing *fleetv1.QueuedUpdate, superseded []string, err error) {
	for _, update := range record.GetUpdates() {
		target := update.GetTargetBuild()
		if !buildinfo.IsCommit(target) {
			continue
		}
		held, holdErr := h.d.hasCommit(ctx, h.d.repo, target)
		if holdErr != nil {
			return nil, nil, fmt.Errorf("read whether the repository holds %s: %w", target, holdErr)
		}
		if !held {
			continue
		}
		descends, descErr := h.d.isAncestor(ctx, h.d.repo, h.candidate, target)
		if descErr != nil {
			return nil, nil, fmt.Errorf("read whether %s contains the candidate: %w", target, descErr)
		}
		if descends {
			return update, nil, nil
		}
		ancestor, ancErr := h.d.isAncestor(ctx, h.d.repo, target, h.candidate)
		if ancErr != nil {
			return nil, nil, fmt.Errorf("read whether %s is an ancestor of the candidate: %w", target, ancErr)
		}
		if ancestor {
			superseded = append(superseded, update.GetId())
		}
	}
	return nil, superseded, nil
}

// needOf returns why the host of record needs an update to the candidate, or "" when it needs none. A host needs one
// when it has never been heard on the fleet protocol, when it reports a protocol other than the controller's, when it
// reports no build or a build that is not a commit of the repository, or when the difference from its build to the
// candidate changes a file the package is built from. A difference that cannot be computed counts as a change. A host
// whose build contains the candidate, the candidate itself or a commit after it, needs none, so a host that has moved
// past the release's commit is never moved back.
func (h *updateHosts) needOf(ctx context.Context, record *fleetv1.HostRecord, files map[string]bool) string {
	if record.GetHeard() == 0 {
		return "it has never been heard on the fleet protocol"
	}
	if record.GetProtocol() != protocol.FleetProtocolVersion {
		return fmt.Sprintf("it reports protocol %d, and the controller speaks %d", record.GetProtocol(),
			protocol.FleetProtocolVersion)
	}
	build := record.GetBuild()
	if build == "" {
		return "it reports no build"
	}
	if !buildinfo.IsCommit(build) {
		return fmt.Sprintf("it reports build %q, which is not a full commit id", build)
	}
	held, err := h.d.hasCommit(ctx, h.d.repo, build)
	if err != nil {
		return fmt.Sprintf("its build %s cannot be read: %v", build, err)
	}
	if !held {
		return fmt.Sprintf("its build %s is not a commit of the repository", build)
	}
	contains, err := h.d.isAncestor(ctx, h.d.repo, h.candidate, build)
	if err != nil {
		return fmt.Sprintf("whether its build %s contains the candidate cannot be read: %v", build, err)
	}
	if contains {
		return ""
	}
	changed, err := h.d.gitOut(ctx, h.d.repo, "diff", "--name-only", build, h.candidate)
	if err != nil {
		return fmt.Sprintf("the difference from its build %s cannot be computed: %v", build, err)
	}
	for _, file := range strings.Split(changed, "\n") {
		if files[file] {
			return fmt.Sprintf("the difference from its build %s changes %s, a file the package is built from",
				build, file)
		}
	}
	return ""
}

// queuedFor returns the id of the unsettled UpdateOrrery of record for target, and true when there is one.
func queuedFor(record *fleetv1.HostRecord, target string) (string, bool) {
	for _, update := range record.GetUpdates() {
		if update.GetTargetBuild() == target {
			return update.GetId(), true
		}
	}
	return "", false
}

// packageFiles returns the repository-relative files the package's build reads at the candidate: the files of the
// package and of the main module's packages it depends on, read in-process from the import graph with go/build, with
// the nix files. It runs no go command.
func (h *updateHosts) packageFiles() (map[string]bool, error) {
	files, err := packageFileSet(h.d.repo, h.pkg, h.nix)
	if err != nil {
		return nil, fmt.Errorf("list the files of package %s: %w", h.pkg, err)
	}
	return files, nil
}

// act queues an UpdateOrrery that installs the candidate in the inbox of each host check named as needing one. The run
// argv is the install argv of each, with {host} replaced by its name, and the request names the unsettled updates the
// host's queued one supersedes. QueueUpdate answers with the item a host already has for the candidate, so a host is
// never queued twice for it.
func (h *updateHosts) act(ctx context.Context) error {
	for _, queued := range h.queue {
		req := &fleetv1.HostsQueueUpdateRequest{
			Host:        queued.name,
			TargetBuild: h.candidate,
			Argv:        hostArgv(h.run, queued.name),
			Supersedes:  queued.supersedes,
		}
		if _, err := h.hosts.QueueUpdate(ctx, connect.NewRequest(req)); err != nil {
			return fmt.Errorf("queue an update on host %s: %w", queued.name, err)
		}
	}
	return nil
}

// hostArgv returns run with {host} replaced by the name of the host it installs on.
func hostArgv(run []string, host string) []string {
	out := make([]string, 0, len(run))
	for _, word := range run {
		out = append(out, strings.ReplaceAll(word, hostSlot, host))
	}
	return out
}

// hostsDialer returns the dial a hosts command makes for its Hosts client when it runs. The client reaches the Hosts
// service on orreryd's session socket, the socket the orrery CLI's engine calls reach. The daemon socket is the one
// protocol.SocketPath resolves from getenv, and the session socket lies beside it.
func hostsDialer(getenv func(string) string) func() (fleetv1connect.HostsClient, error) {
	return func() (fleetv1connect.HostsClient, error) {
		client, err := sessionHTTPClient(getenv)
		if err != nil {
			return nil, err
		}
		return fleetv1connect.NewHostsClient(client, sessionBaseURL), nil
	}
}

// sessionHTTPClient returns an HTTP client whose every connection dials the session socket beside the daemon socket
// that getenv resolves.
func sessionHTTPClient(getenv func(string) string) (*http.Client, error) {
	daemon, err := protocol.SocketPath("", getenv)
	if err != nil {
		return nil, fmt.Errorf("resolve the daemon socket: %w", err)
	}
	socket := protocol.SessionSocketPath(daemon)
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", socket)
		},
	}
	return &http.Client{Transport: transport}, nil
}
