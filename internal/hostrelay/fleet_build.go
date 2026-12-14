package hostrelay

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/node"
)

type buildKey string

func (r *Relay) builds(name string) chan *fixedStream {
	value, _ := r.fixed.LoadOrStore(buildKey(name), make(chan *fixedStream))
	return value.(chan *fixedStream)
}

// BuildClient consumes one reverse exchange from the configured worker.
// The socket remains under the existing owner registration's lifetime.
func (r *Relay) BuildClient(pin FixedPeer, release fleetinstall.RuntimeReader) fleetinstall.BuildClient {
	pin = pin.snapshot()
	return fleetinstall.BuildClient{Builder: pin.Binding, Runtime: release, Open: func(ctx context.Context) (fleettransport.EvidenceStream, error) {
		if !pin.valid(ctx) {
			return nil, errFixed
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for builder: %w", ctx.Err())
		case stream := <-r.builds(pin.Binding.Worker.Name):
			stop := context.AfterFunc(ctx, stream.abort)
			stream.onStop(func() { stop() })
			return stream, nil
		}
	}}
}

// ServeBuild opens only outbound, purpose-authenticated exchanges. A new
// connection waits for a new command and never resubmits an old command.
func ServeBuild(ctx context.Context, cfg ForwardConfig, who node.WhoIs, pin FixedPeer, service fleetinstall.BuildInstallation) error {
	if who == nil || cfg.Secret == "" || !pin.valid(ctx) {
		return errFixed
	}
	open := pin.snapshot().opener(cfg, who)
	for ctx.Err() == nil {
		stream, err := open(ctx, "?build")
		if err != nil {
			return err
		}
		if err = service.Serve(stream.context(), stream); err != nil {
			stream.abort()
			return fmt.Errorf("serve fixed build: %w", err)
		}
		<-stream.done
	}
	return nil
}
