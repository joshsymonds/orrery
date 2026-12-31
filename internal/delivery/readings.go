package delivery

import (
	"context"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// readings keeps what one request read of the queue and of the Designs of a
// repository, so that every part of its answer comes from the same records.
type readings struct {
	lanes    map[string]laneReading
	designs  map[string][]*state
	defaults map[defaultsKey]defaultsReading
}

type defaultsKey struct {
	repository, host, checkout, origin, directory string
}

type defaultsReading struct {
	policy repositoryPolicy
	err    error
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
		lanes:    map[string]laneReading{},
		designs:  map[string][]*state{},
		defaults: map[defaultsKey]defaultsReading{},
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

// Only assurance installs readOnce. Reuse the identity lookup and its policy
// across gates there, while each publication check reads the current terms.
func (c *Controller) submissionDefaults(
	ctx context.Context, repository string, checkout *v1.ProjectCheckout,
) (repositoryPolicy, error) {
	held := readingsOf(ctx)
	if held == nil {
		return c.readDefaults(ctx, repository, checkout)
	}
	key := defaultsKey{repository: repository}
	if checkout != nil && checkout.Repository == repository {
		key.host, key.checkout = checkout.Host, checkout.CheckoutId
		key.origin, key.directory = checkout.OriginVersion, checkout.Directory
	}
	one, found := held.defaults[key]
	if !found {
		one.policy, one.err = c.readDefaults(ctx, repository, checkout)
		held.defaults[key] = one
	}
	return one.policy, one.err
}
