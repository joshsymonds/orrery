package releasestep

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// The facts a hosts step names: each host on the candidate or needing none, each host waiting on its inbox item, each
// host never heard on the fleet protocol waiting on its item, and each host that needs an update and has none queued.
const (
	factNoHosts     = "no hosts.toml hosts: nothing to switch"
	factOnCandidate = "host %s: on candidate %s"
	factNeedsNone   = "host %s: needs no update to candidate %s"
	factWaiting     = "host %s: waiting on inbox item %s, an UpdateOrrery for candidate %s"
	factNeverHeard  = "host %s: never heard on the fleet protocol, waiting on inbox item %s, an UpdateOrrery for " +
		"candidate %s: the item waits until the host's agent runs a build that speaks the fleet protocol, and an " +
		"agent older than the protocol takes no work and must be switched to it once outside the release"
	factNeedsUpdate = "host %s: needs an update to candidate %s and has none queued: %s"
)

// hostSlot is the placeholder the run argv holds where a host's name goes.
const hostSlot = "{host}"

// sessionBaseURL is the URL the Hosts client sends its calls to. Its transport dials the session socket for every
// request, so the host name is never resolved.
const sessionBaseURL = "http://orreryd"

// updateHosts is a hosts step. It queues, in the inbox of each host the controller lists, an UpdateOrrery that installs
// the candidate, for each host that needs one, and checks that each host runs the candidate or has it queued. It reads
// the hosts and queues through the controller's Hosts service, and the package's files from the candidate's worktree.
type updateHosts struct {
	s         *step
	candidate string
	pkg       string
	nix       []string
	run       []string
	hosts     fleetv1connect.HostsClient
	// queue names the hosts that need an update to the candidate and have none queued, which act queues. check sets it.
	queue []string
}

// check reads each host the controller lists. It holds when every host needs no update to the candidate or has an
// UpdateOrrery for it unsettled in its inbox. With no host listed it holds with factNoHosts, and reads no file.
func (h *updateHosts) check(ctx context.Context) (verdict, error) {
	list, err := h.hosts.List(ctx, connect.NewRequest(&fleetv1.HostsListRequest{}))
	if err != nil {
		return verdict{}, fmt.Errorf("list the controller's hosts: %w", err)
	}
	records := list.Msg.GetHosts()
	if len(records) == 0 {
		return verdict{held: true, facts: []string{factNoHosts}}, nil
	}
	files, err := h.packageFiles(ctx)
	if err != nil {
		return verdict{}, err
	}
	h.queue = nil
	var facts, whys []string
	for _, record := range records {
		fact, why := h.checkHost(ctx, record, files)
		facts = append(facts, fact)
		if why != "" {
			whys = append(whys, why)
		}
	}
	return verdict{held: len(whys) == 0, facts: facts, why: strings.Join(whys, "; ")}, nil
}

// checkHost returns the fact that names the host of record, and why the host needs an update that its inbox does not
// hold, or "" when it needs none or has one waiting. A host that needs an update and has none is added to the queue.
func (h *updateHosts) checkHost(
	ctx context.Context,
	record *fleetv1.HostRecord,
	files map[string]bool,
) (fact, why string) {
	name := record.GetName()
	need := h.needOf(ctx, record, files)
	if need == "" {
		if record.GetBuild() == h.candidate {
			return fmt.Sprintf(factOnCandidate, name, h.candidate), ""
		}
		return fmt.Sprintf(factNeedsNone, name, h.candidate), ""
	}
	if id, waiting := queuedFor(record, h.candidate); waiting {
		if record.GetHeard() == 0 {
			return fmt.Sprintf(factNeverHeard, name, id, h.candidate), ""
		}
		return fmt.Sprintf(factWaiting, name, id, h.candidate), ""
	}
	h.queue = append(h.queue, name)
	return fmt.Sprintf(factNeedsUpdate, name, h.candidate, need),
		fmt.Sprintf("host %s needs an update to candidate %s and has none queued: %s", name, h.candidate, need)
}

// needOf returns why the host of record needs an update to the candidate, or "" when it needs none. A host needs one
// when it has never been heard on the fleet protocol, when it reports a protocol other than the controller's, when it
// reports no build or a build that is not a commit of the repository, or when the difference from its build to the
// candidate changes a file the package is built from. A difference that cannot be computed counts as a change.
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
	if !commitPattern.MatchString(build) {
		return fmt.Sprintf("it reports build %q, which is not a full commit id", build)
	}
	held, err := h.s.hasCommit(ctx, h.s.repo, build)
	if err != nil {
		return fmt.Sprintf("its build %s cannot be read: %v", build, err)
	}
	if !held {
		return fmt.Sprintf("its build %s is not a commit of the repository", build)
	}
	changed, err := h.s.gitOut(ctx, h.s.repo, "diff", "--name-only", build, h.candidate)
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
// package and of the main module's packages it depends on, as go list reports them, with the nix files.
func (h *updateHosts) packageFiles(ctx context.Context) (map[string]bool, error) {
	var listing bytes.Buffer
	argv := []string{"go", "list", "-deps", "-json", h.pkg}
	if err := h.s.machine.Run(ctx, h.s.repo, argv, &listing, h.s.stderr); err != nil {
		return nil, fmt.Errorf("list the files of package %s: %w", h.pkg, err)
	}
	return packageFileSet(h.s.repo, listing.Bytes(), h.nix)
}

// act queues an UpdateOrrery that installs the candidate in the inbox of each host check named as needing one. The run
// argv is the install argv of each, with {host} replaced by its name. QueueUpdate answers with the item a host already
// has for the candidate, so a host is never queued twice for it.
func (h *updateHosts) act(ctx context.Context) error {
	for _, name := range h.queue {
		req := &fleetv1.HostsQueueUpdateRequest{Host: name, TargetBuild: h.candidate, Argv: hostArgv(h.run, name)}
		if _, err := h.hosts.QueueUpdate(ctx, connect.NewRequest(req)); err != nil {
			return fmt.Errorf("queue an update on host %s: %w", name, err)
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

// hostsDialer returns the dial a hosts step makes for its Hosts client when it runs. The client reaches the Hosts service
// on orreryd's session socket, the socket the orrery CLI's engine calls reach. The daemon socket is the one
// protocol.SocketPath resolves from getenv, and the session socket lies beside it. The cli package imports this package,
// so this dial is its own, to the same socket and in the same way.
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
