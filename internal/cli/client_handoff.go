package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"syscall"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

const localHeader = "Orrery-Client-Local"

type localRequest struct {
	Arm        *hostrelay.ClientHandoff `json:"arm,omitempty"`
	BeforeReap *hostrelay.ClientRecord  `json:"beforeReap,omitempty"`
}

// SessionClientLocal confines both exchanges to the sessions Unix socket.
func SessionClientLocal(socket string) *ClientLocal {
	client := SessionHTTPClient(socket)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &ClientLocal{edges: ClientLocalEdges{
		Arm: func(ctx context.Context, h hostrelay.ClientHandoff) (hostrelay.ClientRecord, error) {
			var r hostrelay.ClientRecord
			err := postLocal(ctx, client, localRequest{Arm: &h}, &r)
			return r, err
		},
		BeforeReap: func(ctx context.Context, r hostrelay.ClientRecord) error {
			var end hostrelay.ClientRecord
			if err := postLocal(ctx, client, localRequest{BeforeReap: &r}, &end); err != nil {
				return err
			}
			if !end.Attempt.Matches(r.Attempt) || end.Child != r.Child || end.EventID == "" ||
				(end.State != hostrelay.ClientExited && end.State != hostrelay.ClientStopped) {
				return fleet.ErrStaleRuling
			}
			return nil
		},
	}}
}

func postLocal(ctx context.Context, client *http.Client, value, result any) (err error) {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode local handoff: %w", err)
	}
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		SessionBaseURL+hostrelay.ClientLocalPath,
		bytes.NewReader(data),
	)
	if err != nil {
		return fmt.Errorf("create local handoff: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("post local handoff: %w", err)
	}
	defer func() { err = errors.Join(err, resp.Body.Close()) }()
	if resp.StatusCode != http.StatusOK {
		return fleet.ErrRulingsUnavailable
	}

	if err = json.NewDecoder(resp.Body).Decode(result); err != nil {
		return fmt.Errorf("read local binding: %w", err)
	}
	return nil
}

type clientRun struct {
	host              string
	grant             *v1.AcquireGranted
	observed, settled bool
}

// notify runs after Wait and before closing any surviving grant stream.
func (c *clientRun) notify(ctx context.Context, cfg RunConfig) {
	if c == nil {
		return
	}
	if !c.observed {
		fmt.Fprintln(cfg.Stderr, "orrery run: client exit observation unconfirmed, grant needs reconciliation")
		return
	}
	c.settled = reportClientExit(ctx, cfg, c.grant.GetGrantId())
}

func (c *clientRun) start(ctx context.Context, cfg RunConfig, cmd *exec.Cmd) (<-chan error, error) {
	request := proto.CloneOf(cfg.Request)
	selector, err := hostrelay.SelectClient(request, false)
	if err != nil || cfg.ClientLocal == nil || int(request.GetClientPid()) != os.Getpid() ||
		!slices.Equal(request.GetCommand(), cmd.Args) {
		return nil, fleet.ErrStaleRuling
	}
	handoff := hostrelay.ClientHandoff{Version: hostrelay.ClientProtocol, Request: request, Work: selector.Work,
		GrantID: c.grant.GetGrantId(), RequestID: c.grant.GetRequestId()}
	handoff.Members = c.members(request)
	var record hostrelay.ClientRecord
	arm := func(pid int) error {
		start, parent := hostexec.LocalPeerProcess(pid)
		group, groupErr := syscall.Getpgid(pid)
		if groupErr != nil || group != pid || parent != os.Getpid() {
			return fleet.ErrStaleRuling
		}
		handoff.Child = hostrelay.ClientChild{PID: pid, Start: start, Group: group}
		bound, armErr := cfg.ClientLocal.Arm(ctx, handoff)
		if armErr != nil {
			return armErr
		}
		peer := bound.Attempt.Lease.Process
		ticks, _ := hostexec.LocalPeerProcess(os.Getpid())
		if peer.Start != ticks || peer.Host != c.host || int(peer.UID) != os.Geteuid() {
			return fleet.ErrStaleRuling
		}
		record = bound
		return nil
	}
	waited, err := childproc.StartObserved(cmd, arm, func() error {
		observeErr := cfg.ClientLocal.BeforeReap(context.WithoutCancel(ctx), record)
		c.observed = observeErr == nil
		return observeErr
	})
	if err != nil {
		return nil, fmt.Errorf("start observed child: %w", err)
	}
	return waited, nil
}

func (c *clientRun) matches(host string, g *v1.AcquireGranted) bool {
	return c.host == host && c.grant.GetRequestId() == g.GetRequestId() &&
		slices.EqualFunc(c.grant.GetPools(), g.GetPools(), func(a, b *v1.PoolMembers) bool { return proto.Equal(a, b) })
}

func (c *clientRun) members(request *v1.AcquireRequest) []fleet.Member {
	hosts := make(map[string]string)
	for _, def := range request.GetPools() {
		hosts[def.GetName()] = def.GetHost()
	}
	var members []fleet.Member
	for _, pool := range c.grant.GetPools() {
		host := hosts[pool.GetPool()]
		if host == "" {
			host = c.host
		}
		for _, name := range pool.GetMembers() {
			members = append(members, fleet.Member{Host: host, Pool: pool.GetPool(), Name: name})
		}
	}
	return members
}

func (c *clientRun) freshOffer(next heldGrant) bool {
	return next.stream.ResponseHeader().Get(localHeader) == c.host &&
		next.granted.GetRequestId() == c.grant.GetRequestId() &&
		next.granted.GetGrantId() != c.grant.GetGrantId()
}
