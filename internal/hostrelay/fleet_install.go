package hostrelay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const installPurpose = "install"

type installFacts struct {
	Host    fleet.Authority
	Service fi.ServiceIdentity
}

func (e InstallEndpoint) matches(ctx context.Context, who node.WhoIs, socket, login string) bool {
	lookup, cancel := context.WithTimeout(ctx, whoIsTimeout)
	defer cancel()
	resp, err := who.WhoIs(lookup, socket)
	return err == nil && resp != nil && resp.Node != nil && !resp.Node.IsTagged() &&
		resp.UserProfile != nil && resp.UserProfile.LoginName == login && login != "" &&
		e.Principal != "" && string(resp.Node.StableID) == e.Principal && matches(resp.Node, e.Address)
}

type installation struct {
	conn      net.Conn
	reader    *bufio.Reader
	local     InstallLocal
	facts     installFacts
	release   fi.RuntimeRelease
	check     func(context.Context) bool
	challenge InstallChallenge
	chain     []byte
	secret    string
	binding   fi.FixedBinding
}

func (s *installation) current(ctx context.Context) bool {
	host, svc, release, err := s.local.Observe(ctx)
	return err == nil && release == s.release && svc == s.facts.Service &&
		fleetinventory.SameBinding(host, s.facts.Host) && s.check(ctx) && ctx.Err() == nil
}

func samePort(actual, configured string) bool {
	_, port, err := net.SplitHostPort(actual)
	_, expected, configErr := net.SplitHostPort(configured)
	return err == nil && configErr == nil && port == expected
}

func (local InstallLocal) checkSockets(who node.WhoIs, worker, controller, login string) func(context.Context) bool {
	return func(ctx context.Context) bool {
		return samePort(controller, local.Controller.Address) &&
			local.Worker.matches(ctx, who, worker, login) &&
			local.Controller.matches(ctx, who, controller, login)
	}
}

func (s *installation) start(ctx context.Context, who node.WhoIs, login string, server bool) bool {
	local := s.local
	worker, controller := s.conn.LocalAddr().String(), s.conn.RemoteAddr().String()
	endpoint, role := local.Worker, fi.FixedOwner
	if server {
		worker, controller = controller, worker
		endpoint, role = local.Controller, fi.FixedJournal
	}
	s.check = local.checkSockets(who, worker, controller, login)
	host, svc, release, err := local.Observe(ctx)
	if err != nil || !fleetinventory.Pinned(host) || host.Name != endpoint.Name || host.LaunchedClass != "" ||
		host.Controller != server || host.Worker == server || svc.Principal != endpoint.Principal || !svc.Fixed(role) ||
		release.Output == "" || !s.check(ctx) {
		return false
	}
	s.facts = installFacts{host.Snapshot(), svc}
	s.release = release
	s.chain, err = json.Marshal([]any{
		InstallProtocol,
		fleettransport.ProtocolVersion,
		protocol.FleetProtocolVersion,
		worker,
		controller,
		login,
		local.Worker.Name,
		local.Worker.Principal,
		local.Controller.Name,
		local.Controller.Principal,
		release.Commit,
		release.DescriptorSHA256,
	})
	return err == nil && s.authenticate(server) && s.current(ctx)
}

// Both proofs precede the first measurement. Every subsequent MAC includes
// the previous MAC and a unique direction-specific step, including receipts.
func (s *installation) authenticate(server bool) bool {
	var mine, theirs [sha256.Size]byte
	rand.Read(mine[:])
	send := func() bool { n, err := s.conn.Write(mine[:]); return err == nil && n == len(mine) }
	receive := func() bool { _, err := io.ReadFull(s.reader, theirs[:]); return err == nil }
	if server {
		if !receive() || !send() {
			return false
		}
	} else if !send() || !receive() {
		return false
	}
	worker, controller := mine, theirs
	if server {
		worker, controller = theirs, mine
	}
	s.challenge = InstallChallenge{Protocol: InstallProtocol, WorkerNonce: hex.EncodeToString(worker[:]),
		ControllerNonce: hex.EncodeToString(controller[:])}
	s.chain = append(s.chain, worker[:]...)
	s.chain = append(s.chain, controller[:]...)
	return s.frame(server, "journal", nil) && s.frame(!server, "owner", nil)
}

func (s *installation) frame(send bool, step string, value any) bool {
	var data []byte
	var err error
	var proof [sha256.Size]byte
	if send {
		data, err = json.Marshal(value)
	} else {
		if _, err = io.ReadFull(s.reader, proof[:]); err != nil {
			return false
		}
		data, err = bufio.NewReader(io.LimitReader(s.reader, fleettransport.MaxFrameBytes)).ReadBytes('\n')
	}
	if err != nil {
		return false
	}
	if send {
		data = append(data, '\n')
	}
	mac := hmac.New(sha256.New, []byte(s.secret))
	mac.Write(s.chain)
	mac.Write([]byte(step))
	mac.Write(data)
	s.chain = mac.Sum(nil)
	if send {
		n, writeErr := s.conn.Write(append(s.chain, data...))
		return writeErr == nil && n == len(data)+sha256.Size
	}
	if !hmac.Equal(proof[:], s.chain) {
		return false
	}
	if value != nil && json.Unmarshal(data, value) != nil {
		return false
	}
	canonical, err := json.Marshal(value)
	return err == nil && bytes.Equal(data, append(canonical, '\n'))
}

func (s *installation) pair(worker, controller installFacts) bool {
	s.binding = fi.FixedBinding{
		Worker:     worker.Host,
		Controller: controller.Host,
		Owner:      worker.Service,
		Journal:    controller.Service,
	}
	return s.binding.Valid() && worker.Host.Name == s.local.Worker.Name &&
		controller.Host.Name == s.local.Controller.Name &&
		worker.Service.Principal == s.local.Worker.Principal &&
		controller.Service.Principal == s.local.Controller.Principal
}

func (s *installation) releaseMatches(id fi.DeploymentID) bool {
	return id.Commit == s.release.Commit &&
		id.DescriptorSHA256 == s.release.DescriptorSHA256 &&
		id.Generation != ""
}

func (s *installation) measurement() InstallMeasurement {
	return InstallMeasurement{Challenge: s.challenge, Machine: s.binding.Worker.Snapshot().Machine,
		Owner: s.binding.Owner, MeasurementSHA256: hex.EncodeToString(s.chain)}
}

func (s *installation) valid(d fi.DeploymentCommitment) bool {
	_, err := d.Canonical()
	return err == nil && d.Deployment == s.challenge.Deployment && proto.Equal(d.Destination, s.binding.Worker.Machine)
}

func (s *installation) snapshot() fi.FixedBinding {
	return (FixedPeer{Binding: s.binding}).snapshot().Binding
}

func (s *installation) receipt() InstallAck {
	return InstallAck{Challenge: s.challenge, TranscriptSHA256: hex.EncodeToString(s.chain)}
}

type remoteInstall struct {
	*installation
	controller InstallController
}

func (r *remoteInstall) Measure(ctx context.Context, ch InstallChallenge) (InstallMeasurement, error) {
	var digest string
	if ch != r.challenge || !r.current(ctx) || !r.frame(true, "generation", ch.Deployment) {
		return InstallMeasurement{}, errFixed
	}
	measurement := r.measurement()
	if !r.frame(false, "measured", &digest) || digest != measurement.MeasurementSHA256 {
		return InstallMeasurement{}, errFixed
	}
	return measurement, nil
}

func (r *remoteInstall) unchanged(ctx context.Context, expected []byte) bool {
	d, err := r.controller.Current(ctx, r.snapshot())
	if err != nil {
		return false
	}
	data, err := d.Canonical()
	return err == nil && d.Deployment == r.challenge.Deployment && bytes.Equal(data, expected) && r.current(ctx)
}

func (r *remoteInstall) Commit(ctx context.Context, commit InstallCommit) (InstallAck, error) {
	d := commit.Commitment
	data, err := d.Canonical()
	if err != nil || !r.valid(d) || !r.unchanged(ctx, data) || !r.frame(true, "commitment", d) ||
		!r.frame(false, "prepared", nil) || !r.unchanged(ctx, data) || !r.frame(true, "confirm", nil) {
		return InstallAck{}, errFixed
	}
	expected := r.receipt()
	var ack InstallAck
	if !r.frame(false, "published", &ack) || ack != expected || !r.unchanged(ctx, data) {
		return InstallAck{}, errFixed
	}
	return ack, nil
}

func (r *remoteInstall) Cancel(_ context.Context, ch InstallChallenge) error {
	if ch != r.challenge {
		return errFixed
	}
	closeFixed(r.conn)
	return nil
}

func (r *remoteInstall) run(ctx context.Context) error {
	var worker installFacts
	if !r.frame(true, "controller", r.facts) || !r.frame(false, "worker", &worker) ||
		!r.pair(worker, r.facts) || !r.current(ctx) {
		return errFixed
	}
	policy, err := r.controller.Current(ctx, r.snapshot())
	if err != nil {
		return fmt.Errorf("installation generation: %w", err)
	}
	r.challenge.Deployment = policy.Deployment
	if !r.releaseMatches(policy.Deployment) || !r.valid(policy) {
		return errFixed
	}
	port := InstallPort{Protocol: r.challenge.Protocol, Authenticated: r}
	if err = r.exchange(ctx, port, policy); err != nil {
		return errors.Join(err, port.Authenticated.Cancel(ctx, r.challenge))
	}
	return nil
}

func (r *remoteInstall) exchange(ctx context.Context, port InstallPort, policy fi.DeploymentCommitment) error {
	if err := port.Check(); err != nil {
		return err
	}
	measurement, err := port.Authenticated.Measure(ctx, r.challenge)
	if err != nil {
		return errFixed
	}
	commit := InstallCommit{Measurement: measurement, Commitment: policy, Journal: r.binding.Journal}
	ack, err := port.Authenticated.Commit(ctx, commit)
	if err != nil {
		return errFixed
	}
	if err = r.controller.Complete(ctx, r.snapshot(), commit, ack); err != nil {
		return fmt.Errorf("complete installation: %w", err)
	}
	if !r.frame(true, "complete", nil) {
		return errFixed
	}
	return nil
}

func (s *installation) measured(ctx context.Context) (InstallCommit, error) {
	if !s.frame(false, "generation", &s.challenge.Deployment) || !s.releaseMatches(s.challenge.Deployment) ||
		!s.current(ctx) {
		return InstallCommit{}, errFixed
	}
	measurement := s.measurement()
	if !s.frame(true, "measured", measurement.MeasurementSHA256) {
		return InstallCommit{}, errFixed
	}
	return InstallCommit{Measurement: measurement, Journal: s.binding.Journal}, nil
}

func (s *installation) accept(ctx context.Context, worker InstallWorker) error {
	var controller installFacts
	if !s.frame(false, "controller", &controller) || !s.pair(s.facts, controller) ||
		!s.current(ctx) || !s.frame(true, "worker", s.facts) {
		return errFixed
	}
	commit, err := s.measured(ctx)
	if err != nil {
		return errFixed
	}
	if !s.frame(false, "commitment", &commit.Commitment) || !s.valid(commit.Commitment) || !s.current(ctx) ||
		!s.frame(true, "prepared", nil) || !s.frame(false, "confirm", nil) || !s.current(ctx) {
		return errFixed
	}
	if err = worker.Publish(ctx, s.snapshot(), commit); err != nil {
		return fmt.Errorf("publish installation: %w", err)
	}
	return s.acknowledge(ctx)
}

func (s *installation) acknowledge(ctx context.Context) error {
	if !s.current(ctx) || !s.frame(true, "published", s.receipt()) || !s.frame(false, "complete", nil) ||
		!s.current(ctx) {
		return errFixed
	}
	return nil
}

// InstallFixed performs one worker-initiated exchange. On loss after Publish,
// reconcile durable state before calling again. There is no automatic retry.
func InstallFixed(ctx context.Context, cfg ForwardConfig, who node.WhoIs, worker InstallWorker) error {
	if who == nil || cfg.Secret == "" || cfg.Address != worker.Controller.Address || worker.Observe == nil ||
		worker.Publish == nil {
		return errFixed
	}
	dial := cfg.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	conn, err := dial(ctx, "tcp", cfg.Address)
	if err != nil {
		return fmt.Errorf("connect installation: %w", err)
	}
	defer closeFixed(conn)
	stop := context.AfterFunc(ctx, func() { closeFixed(conn) })
	defer stop()
	login, err := ownLogin(ctx, who, conn.LocalAddr().String())
	if err != nil {
		return errFixed
	}
	req, err := http.NewRequestWithContext(ctx, fixedMethod, "http://"+cfg.Address+fixedPath+"?"+installPurpose, nil)
	if err != nil {
		return errFixed
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "orrery-owner")
	s := installation{conn: conn, reader: bufio.NewReader(conn), local: worker.InstallLocal, secret: cfg.Secret}
	if req.Write(conn) != nil || !ready(s.reader) || !s.start(ctx, who, login, false) {
		return errFixed
	}
	return s.accept(ctx, worker)
}

// RegisterInstallation adds only the installation purpose for one admitted
// worker. Cancel the supplied lifetime to remove it and close active sockets.
func (r *Relay) RegisterInstallation(ctx context.Context, controller InstallController) error {
	if controller.Observe == nil || controller.Current == nil ||
		controller.Complete == nil || ctx.Err() != nil {
		return errFixed
	}
	for _, agent := range r.agents {
		if agent.Name != controller.Worker.Name || agent.Address != controller.Worker.Address {
			continue
		}
		if _, loaded := r.install.LoadOrStore(agent.Name, r.installHandler(controller, registrationStop(ctx))); loaded {
			return errFixed
		}
		context.AfterFunc(ctx, func() { r.install.Delete(agent.Name) })
		return nil
	}
	return errFixed
}

func (r *Relay) installHandler(controller InstallController, onStop func(func()) func() bool) fixedHandlerFunc {
	return func(w http.ResponseWriter, req *http.Request, peer *peerConn) {
		if string(peer.stable) != controller.Worker.Principal ||
			req.Header.Values(protocol.HeaderSecret) != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		stop := onStop(cancel)
		defer stop()
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			r.logger.WarnContext(ctx, "hijack installation", "err", err)
			return
		}
		defer closeFixed(conn)
		interrupt := context.AfterFunc(ctx, func() { closeFixed(conn) })
		defer interrupt()
		s := installation{conn: conn, reader: rw.Reader, local: controller.InstallLocal, secret: r.secret}
		if _, err = io.WriteString(conn, fixedReady); err != nil || !s.start(ctx, r.whoIs, r.login, true) {
			return
		}
		remote := remoteInstall{&s, controller}
		if err = remote.run(ctx); err != nil {
			r.logger.WarnContext(ctx, "fixed installation", "err", err)
		}
	}
}

// InstallationEndpoint resolves the configured address independently of the
// installation socket. start repeats the check on both actual socket ends.
func InstallationEndpoint(ctx context.Context, who node.WhoIs, name, address string) (InstallEndpoint, error) {
	if who == nil || name == "" {
		return InstallEndpoint{}, errFixed
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return InstallEndpoint{}, errFixed
	}
	ips, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil {
		return InstallEndpoint{}, fmt.Errorf("resolve service: %w", err)
	}
	endpoint := InstallEndpoint{Name: name, Address: address}
	for _, ip := range ips {
		resp, lookupErr := who.WhoIs(ctx, net.JoinHostPort(ip, port))
		if lookupErr != nil || resp == nil || resp.Node == nil || resp.Node.IsTagged() ||
			!matches(resp.Node, address) ||
			resp.Node.StableID == "" {
			return InstallEndpoint{}, errFixed
		}
		principal := string(resp.Node.StableID)
		if endpoint.Principal != "" && endpoint.Principal != principal {
			return InstallEndpoint{}, errFixed
		}
		endpoint.Principal = principal
	}
	if endpoint.Principal == "" {
		return InstallEndpoint{}, errFixed
	}
	return endpoint, nil
}

// InstallationPair uses only the listening relay and an admitted host.
func (r *Relay) InstallationPair(ctx context.Context, controller, worker string) (InstallLocal, error) {
	if r == nil || r.listener == nil {
		return InstallLocal{}, errFixed
	}
	for _, agent := range r.agents {
		if agent.Name != worker {
			continue
		}
		remote, err := InstallationEndpoint(ctx, r.whoIs, worker, agent.Address)
		if err != nil {
			return InstallLocal{}, err
		}
		c, err := InstallationEndpoint(ctx, r.whoIs, controller, r.Addr().String())
		if err != nil {
			return InstallLocal{}, err
		}
		return InstallLocal{Worker: remote, Controller: c}, nil
	}
	return InstallLocal{}, errFixed
}

// JournalEndpoint binds the listener selected by the controller service.
func (r *Relay) JournalEndpoint(ctx context.Context, name string) (InstallEndpoint, error) {
	if r == nil || r.listener == nil {
		return InstallEndpoint{}, errFixed
	}
	return InstallationEndpoint(ctx, r.whoIs, name, r.Addr().String())
}
