package delivery

import "context"

// readings keeps what one request read of the queue and of the Designs of a
// repository, so that every part of its answer comes from the same records.
type readings struct {
	lanes   map[string]laneReading
	designs map[string][]*state
}

type laneReading struct {
	lane   *lane
	policy *shippingPolicy
	err    error
}

type readingsKey struct{}

// readOnce lets one inspection read the queue and the Designs once, however
// many gates it asks. Whatever writes reads for itself.
func readOnce(ctx context.Context) context.Context {
	return context.WithValue(ctx, readingsKey{}, &readings{
		lanes: map[string]laneReading{}, designs: map[string][]*state{},
	})
}

func readingsOf(ctx context.Context) *readings {
	if held, ok := ctx.Value(readingsKey{}).(*readings); ok {
		return held
	}
	return nil
}

// laneOf returns the lane and the policy that govern a record.
func (c *Controller) laneOf(ctx context.Context, s *state) (*lane, *shippingPolicy, error) {
	held, key := readingsOf(ctx), s.agreement().Repository+"\x00"+s.agreement().Base
	if held == nil {
		return c.readLane(ctx, s)
	}
	one, found := held.lanes[key]
	if !found {
		one.lane, one.policy, one.err = c.readLane(ctx, s)
		held.lanes[key] = one
	}
	return one.lane, one.policy, one.err
}

// designs returns the Designs that can ship with a lane's work.
func (c *Controller) designs(ctx context.Context, l *lane) ([]*state, error) {
	held := readingsOf(ctx)
	if held == nil {
		return c.readDesigns(ctx, l)
	}
	if all, found := held.designs[l.Repository]; found {
		return all, c.readRepositoryTiming(ctx, l, all)
	}
	all, err := c.readDesigns(ctx, l)
	if err == nil {
		held.designs[l.Repository] = all
	}
	return all, err
}
