package enginehost

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// PoolCommands is the set of pool operations the pools service answers with. Broker satisfies it.
type PoolCommands interface {
	Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error
	Status() grants.Status
	// Hold and Free place and end an owner hold on member of host. An empty host is the pools' own host.
	Hold(ctx context.Context, host, member string) error
	Free(ctx context.Context, host, member string) error
}

// maxLimitSeconds is the largest limit, in seconds, whose duration fits in a time.Duration.
const maxLimitSeconds = math.MaxInt64 / int64(time.Second)

// poolService implements the Pools RPCs over pools. A nil pools refuses every RPC as unavailable. callerHost is the
// orrery name the listener stamps on its own machine's calls (ServeConfig.CallerHost), so a hold from that machine that
// names no host holds a member of the pools' own host.
type poolService struct {
	relay      bool
	pools      PoolCommands
	callerHost string
}

// newPoolService returns the Pools service over cfg's pools. relay is true only for the relay handler, where Acquire
// binds the client it admits and fleet acquisitions check the client's origin.
func newPoolService(cfg ServeConfig, relay bool) *poolService {
	return &poolService{pools: cfg.Pools, relay: relay, callerHost: cfg.CallerHost}
}

// holdHost returns the host whose member a Hold or Free names: the host the request names, or else the host the call
// comes from. A call from this machine, which names its own orrery name or none, names the pools' own host, empty.
func (s *poolService) holdHost(named string, header http.Header) string {
	if named != "" {
		return named
	}
	caller := header.Get(protocol.HeaderHost)
	if caller == s.callerHost {
		return ""
	}
	return caller
}

// Acquire sends the request's place in line, then its grant, and holds the grant until the client closes the stream.
// A hold on a granted member sends the grant's stop. A request with no valid client pid or limit is refused before it
// reaches the pools.
func (s *poolService) Acquire(
	ctx context.Context,
	req *connect.Request[v1.AcquireRequest],
	stream *connect.ServerStream[v1.AcquireResponse],
) error {
	if s.pools == nil {
		return poolsUnavailable()
	}
	if req.Msg.GetClientPid() < 1 {
		return errors.Join(connect.NewError(
			connect.CodeInvalidArgument,
			fmt.Errorf("client pid %d is below 1", req.Msg.GetClientPid()),
		))
	}
	grant, err := grantRequest(req.Msg, req.Header().Get(protocol.HeaderHost))
	if err != nil {
		return errors.Join(connect.NewError(connect.CodeInvalidArgument, err))
	}
	local := false
	send := func(event grants.Event) error {
		resp, respErr := acquireResponse(event)
		if respErr != nil {
			return respErr
		}
		if local && event.Grant != nil {
			resp.GetGranted().RequestId = event.Grant.Fleet.Use.Attempt.RequestID
		}
		if sendErr := stream.Send(resp); sendErr != nil {
			return fmt.Errorf("send acquire event: %w", sendErr)
		}
		return nil
	}
	if FleetRuled(s.pools) {
		stream.ResponseHeader().Set("Orrery-Ruled", "1")
		afterStop := req.Header().Get("Orrery-After-Stop") == "1"
		if s.relay {
			ctx = hostrelay.BindClient(ctx, req.Msg, afterStop)
		}
		local = s.advertiseClient(stream, grant.ClientHost)
		err = s.acquireShell(ctx, grant, req.Msg, afterStop, send)
	} else {
		err = s.pools.Acquire(ctx, grant, send)
	}
	if err != nil {
		return poolError(err)
	}
	return nil
}

// advertiseClient distinguishes the legacy terminal notification from local custody.
func (s *poolService) advertiseClient(stream *connect.ServerStream[v1.AcquireResponse], host string) bool {
	adapter, ok := s.pools.(*ShellPools)
	if !ok || adapter.Clients == nil {
		return false
	}
	stream.ResponseHeader().Set("Orrery-Client-Terminal", "1")
	if adapter.Clients.Lifecycle == nil {
		return false
	}
	stream.ResponseHeader().Set("Orrery-Client-Local", host)
	return true
}

// Status answers with the pools in use and every owner hold.
func (s *poolService) Status(
	ctx context.Context,
	req *connect.Request[v1.PoolsStatusRequest],
) (*connect.Response[v1.PoolsStatusResponse], error) {
	if s.pools == nil {
		return nil, poolsUnavailable()
	}
	// A negotiated terminal notification carries only an untrusted selector.
	// Only the private session observer can redeem the separate event.
	if id := req.Header().Get("Orrery-Client-Terminal"); id != "" {
		adapter, ok := s.pools.(*ShellPools)
		if !ok || adapter.Clients == nil {
			return nil, poolsUnavailable()
		}
		broker, ok := adapter.PoolCommands.(*grants.Broker)
		if !ok || broker.ClientTerminal(ctx, id) != nil {
			return nil, poolError(grants.ErrRefused)
		}
		reply := connect.NewResponse(&v1.PoolsStatusResponse{})
		reply.Header().Set("Orrery-Client-Settled", id)
		return reply, nil
	}
	resp, err := statusResponse(s.pools.Status())
	if err != nil {
		return nil, errors.Join(connect.NewError(connect.CodeInternal, err))
	}
	return connect.NewResponse(resp), nil
}

// Hold holds the member of the host the request names, so no grant takes it until it is freed. A request that names no
// host holds the member of the host the call comes from (see holdHost).
func (s *poolService) Hold(
	ctx context.Context,
	req *connect.Request[v1.PoolsHoldRequest],
) (*connect.Response[v1.PoolsHoldResponse], error) {
	if s.pools == nil {
		return nil, poolsUnavailable()
	}
	if err := s.pools.Hold(ctx, s.holdHost(req.Msg.GetHost(), req.Header()), req.Msg.GetMember()); err != nil {
		return nil, poolError(err)
	}
	return connect.NewResponse(&v1.PoolsHoldResponse{}), nil
}

// Free frees the member of the host the request names, which must be held there. A request that names no host frees
// the member of the host the call comes from, as Hold does.
func (s *poolService) Free(
	ctx context.Context,
	req *connect.Request[v1.PoolsFreeRequest],
) (*connect.Response[v1.PoolsFreeResponse], error) {
	if s.pools == nil {
		return nil, poolsUnavailable()
	}
	if err := s.pools.Free(ctx, s.holdHost(req.Msg.GetHost(), req.Header()), req.Msg.GetMember()); err != nil {
		return nil, poolError(err)
	}
	return connect.NewResponse(&v1.PoolsFreeResponse{}), nil
}

// poolsUnavailable returns the error every Pools RPC answers with when there is no pools to serve.
func poolsUnavailable() error {
	return errors.Join(connect.NewError(connect.CodeUnavailable, errors.New(unavailableMessage)))
}

// grantRequest returns the broker request that msg names, for a caller on host: host is the orrery name of the host the
// call comes from, empty for this controller's own callers. The caller's client runs on that host, so the request names
// it as both the host its grant follows and the place its client runs.
func grantRequest(msg *v1.AcquireRequest, host string) (grants.Request, error) {
	defs := make([]pools.Pool, 0, len(msg.GetPools()))
	for _, def := range msg.GetPools() {
		pool, err := poolOf(def)
		if err != nil {
			return grants.Request{}, err
		}
		defs = append(defs, pool)
	}
	needs := make([]grants.Need, 0, len(msg.GetNeeds()))
	for _, need := range msg.GetNeeds() {
		needs = append(needs, grants.Need{Pool: need.GetPool(), Count: int(need.GetCount())})
	}
	return grants.Request{
		Submitted:  msg.GetEstimate(),
		Project:    msg.GetProject(),
		Pools:      defs,
		Needs:      needs,
		ClientPID:  int(msg.GetClientPid()),
		GrantID:    msg.GetGrantId(),
		Command:    msg.GetCommand(),
		Host:       host,
		ClientHost: host,
	}, nil
}

// poolOf returns the pool that def defines, with each limit as a duration.
func poolOf(def *v1.PoolDefinition) (pools.Pool, error) {
	wakeLimit, err := limitOf("wake_limit_seconds", def.GetWakeLimitSeconds())
	if err != nil {
		return pools.Pool{}, err
	}
	statusLimit, err := limitOf("status_limit_seconds", def.GetStatusLimitSeconds())
	if err != nil {
		return pools.Pool{}, err
	}
	admitLimit, err := limitOf("admit_limit_seconds", def.GetAdmitLimitSeconds())
	if err != nil {
		return pools.Pool{}, err
	}
	return pools.Pool{
		Name:        def.GetName(),
		Host:        def.GetHost(),
		Cap:         int(def.GetCap()),
		Members:     def.GetMembers(),
		Wake:        def.GetWake(),
		WakeLimit:   wakeLimit,
		Status:      def.GetStatus(),
		StatusLimit: statusLimit,
		Admit:       def.GetAdmit(),
		AdmitLimit:  admitLimit,
	}, nil
}

// limitOf returns a limit in whole seconds as a duration. The limit must be from 1 to maxLimitSeconds, so the
// duration is positive and does not overflow.
func limitOf(field string, seconds int64) (time.Duration, error) {
	if seconds < 1 || seconds > maxLimitSeconds {
		return 0, fmt.Errorf("%s %d is outside 1 to %d", field, seconds, maxLimitSeconds)
	}
	return time.Duration(seconds) * time.Second, nil
}

// acquireResponse returns the response that carries event. A stop event names the held members of a grant the broker
// stops, and carries no grant and no position. A queued event is the request's place in line. A granted event carries
// the grant's id and its members, grouped by pool in the order the grant lists them.
func acquireResponse(event grants.Event) (*v1.AcquireResponse, error) {
	switch {
	case event.Stop != nil:
		return &v1.AcquireResponse{Event: &v1.AcquireResponse_Stop{
			Stop: &v1.AcquireStop{Members: memberNames(event.Stop)},
		}}, nil
	case event.Grant == nil:
		position, err := int32Of("queue position", event.Position)
		if err != nil {
			return nil, err
		}
		return &v1.AcquireResponse{Event: &v1.AcquireResponse_Queued{
			Queued: &v1.AcquireQueued{Position: position},
		}}, nil
	}
	granted := &v1.AcquireGranted{GrantId: event.Grant.ID}
	for _, member := range event.Grant.Members {
		i := slices.IndexFunc(granted.Pools, func(pm *v1.PoolMembers) bool { return pm.GetPool() == member.Pool })
		if i < 0 {
			granted.Pools = append(granted.Pools, &v1.PoolMembers{Pool: member.Pool})
			i = len(granted.Pools) - 1
		}
		granted.Pools[i].Members = append(granted.Pools[i].Members, member.Name)
	}
	return &v1.AcquireResponse{Event: &v1.AcquireResponse_Granted{Granted: granted}}, nil
}

// memberNames returns the names of members, in order.
func memberNames(members []grants.Member) []string {
	names := make([]string, 0, len(members))
	for _, member := range members {
		names = append(names, member.Name)
	}
	return names
}

// statusResponse returns the response that carries st. Each time is unix seconds, and a zero time is 0.
func statusResponse(st grants.Status) (*v1.PoolsStatusResponse, error) {
	resp := &v1.PoolsStatusResponse{}
	for _, pool := range st.Pools {
		ps, err := poolStatusOf(pool)
		if err != nil {
			return nil, err
		}
		resp.Pools = append(resp.Pools, ps)
	}
	for _, hold := range st.Holds {
		resp.Holds = append(resp.Holds, &v1.PoolHold{
			Member: hold.Member, Since: unixSeconds(hold.Since), Host: hold.Host,
		})
	}
	for _, sample := range st.Hosts {
		hs, err := hostSampleOf(sample)
		if err != nil {
			return nil, err
		}
		resp.Hosts = append(resp.Hosts, hs)
	}
	for _, class := range st.Classes {
		pc, err := poolClassOf(class)
		if err != nil {
			return nil, err
		}
		pc.ListError = st.ListErrs[class.Name]
		resp.Classes = append(resp.Classes, pc)
	}
	resp.ClassesError = st.ClassesErr
	return resp, nil
}

// poolClassOf returns a class of the classes file as the pools status shows it: its name, address and reach, its hosts
// or its launcher with the argvs and limit that launch it, and its most.
func poolClassOf(class hosts.Class) (*v1.PoolClass, error) {
	most, err := int32Of("most", class.Most)
	if err != nil {
		return nil, err
	}
	return &v1.PoolClass{
		Name: class.Name, Address: class.Address, Reach: class.Reach, Hosts: class.Hosts, Launcher: class.Launcher,
		Launch: class.Launch, Retire: class.Retire, List: class.List,
		LimitSeconds: int64(class.Limit / time.Second), Most: most,
	}, nil
}

// hostSampleOf returns the last sample of a host: when it was taken, whether its state was read and, when not, why, and
// the state it read. Memory is in bytes.
func hostSampleOf(sample grants.HostSample) (*v1.HostSample, error) {
	cpus, err := int32Of("cpus", sample.State.CPUs)
	if err != nil {
		return nil, err
	}
	memAvailable, err := int64Of("mem available", sample.State.MemAvailable)
	if err != nil {
		return nil, err
	}
	memTotal, err := int64Of("mem total", sample.State.MemTotal)
	if err != nil {
		return nil, err
	}
	gateMemory, err := int64Of("gate slice memory", sample.State.GateSliceMemory)
	if err != nil {
		return nil, err
	}
	return &v1.HostSample{
		Sample:               sample.State.Sample,
		Host:                 sample.Host,
		SampledAt:            unixSeconds(sample.At),
		Read:                 sample.Read,
		Unread:               sample.Unread,
		UnreadSince:          unixSeconds(sample.UnreadSince),
		PressureSomeAvg10:    sample.State.PressureSomeAvg10,
		MemAvailableBytes:    memAvailable,
		MemTotalBytes:        memTotal,
		Cpus:                 cpus,
		GateSliceCpuPercent:  sample.GateSliceCPUPercent,
		GateSliceMemoryBytes: gateMemory,
	}, nil
}

// poolStatusOf returns the status of a pool in use: its host, its cap, its members in declared order, and its waiters.
func poolStatusOf(pool grants.PoolStatus) (*v1.PoolStatus, error) {
	capacity, err := int32Of("cap", pool.Cap)
	if err != nil {
		return nil, err
	}
	ps := &v1.PoolStatus{Name: pool.Name, Host: pool.Host, Cap: capacity}
	for _, member := range pool.Members {
		ms, memberErr := memberStatusOf(member)
		if memberErr != nil {
			return nil, memberErr
		}
		ps.Members = append(ps.Members, ms)
	}
	for _, waiter := range pool.Waiters {
		w, waiterErr := waiterOf(waiter)
		if waiterErr != nil {
			return nil, waiterErr
		}
		ps.Waiters = append(ps.Waiters, w)
	}
	return ps, nil
}

// memberStatusOf returns a member of a pool in use, with its holder when a grant holds it.
func memberStatusOf(member grants.MemberStatus) (*v1.PoolMemberStatus, error) {
	ms := &v1.PoolMemberStatus{
		Name:      member.Name,
		State:     member.State.String(),
		HeldSince: unixSeconds(member.HeldSince),
	}
	if member.Holder == nil {
		return ms, nil
	}
	holder, err := holderOf(member.Holder)
	if err != nil {
		return nil, err
	}
	ms.Holder = holder
	return ms, nil
}

// holderOf returns the grant that holds a member.
func holderOf(holder *grants.Holder) (*v1.PoolHolder, error) {
	clientPID, err := int32Of("client pid", holder.ClientPID)
	if err != nil {
		return nil, err
	}
	return &v1.PoolHolder{
		GrantId:   holder.GrantID,
		Project:   holder.Project,
		ClientPid: clientPID,
		Command:   holder.Command,
		Since:     unixSeconds(holder.Since),
		Stopping:  holder.Stopping,
	}, nil
}

// waiterOf returns a request waiting for a pool, with why it waits and what it is expected to cost.
func waiterOf(waiter grants.WaiterStatus) (*v1.PoolWaiter, error) {
	position, err := int32Of("queue position", waiter.Position)
	if err != nil {
		return nil, err
	}
	count, err := int32Of("count", waiter.Count)
	if err != nil {
		return nil, err
	}
	return &v1.PoolWaiter{
		Position:          position,
		Project:           waiter.Project,
		Command:           waiter.Command,
		Count:             count,
		Since:             unixSeconds(waiter.Since),
		Reason:            string(waiter.Reason),
		ExpectedPeakBytes: waiter.Expected.PeakBytes,
		ExpectedCpuUsec:   waiter.Expected.CPUUsec,
		ExpectedMeasured:  waiter.Expected.Measured,
	}, nil
}

// int32Of returns value as an int32. It fails with field named when value is outside the range of int32.
func int32Of(field string, value int) (int32, error) {
	if value < math.MinInt32 || value > math.MaxInt32 {
		return 0, fmt.Errorf("%s %d is outside the range of int32", field, value)
	}
	return int32(value), nil
}

// int64Of returns value as an int64. It fails with field named when value is above the range of int64.
func int64Of(field string, value uint64) (int64, error) {
	if value > math.MaxInt64 {
		return 0, fmt.Errorf("%s %d is above the range of int64", field, value)
	}
	return int64(value), nil
}

// unixSeconds returns t as unix seconds, or 0 when t is the zero time.
func unixSeconds(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// poolError returns the Connect error that carries err, a broker error, to the client.
func poolError(err error) error {
	code := connect.CodeInternal
	switch {
	case errors.Is(err, grants.ErrRefused):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, grants.ErrBadNeed), errors.Is(err, grants.ErrBadMember), errors.Is(err, grants.ErrBadHost):
		code = connect.CodeInvalidArgument
	case errors.Is(err, grants.ErrNoGrant), errors.Is(err, grants.ErrNotHeld):
		code = connect.CodeNotFound
	case errors.Is(err, grants.ErrClosed):
		code = connect.CodeUnavailable
	}
	return errors.Join(connect.NewError(code, err))
}
