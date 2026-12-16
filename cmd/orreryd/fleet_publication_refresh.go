package main

import (
	"context"

	"github.com/joshsymonds/orrery/internal/hosts"
)

// progressivePeers probes every target concurrently, as discoverPeers does, and
// publishes as the answers arrive. After each answer it calls publish with the
// answers received so far, in target order, so a verified peer is published
// while another is still silent. complete is true only for the call that holds
// every target's answer.
//
// publish runs on this goroutine only, so publications never overlap. Each one
// carries every earlier answer, so a stale result never replaces a newer one.
// An answer that arrives after ctx ends is dropped, and nothing is published
// once ctx has ended. It returns every answer in target order, and ctx's error
// when the pass was cancelled. A failed publish stops further publications, and
// its error is returned once the probes have finished.
func progressivePeers(
	ctx context.Context,
	targets []hosts.Host,
	probe func(context.Context, hosts.Host) peerDiscovery,
	publish func(answers []peerDiscovery, complete bool) error,
) ([]peerDiscovery, error) {
	if len(targets) == 0 {
		return nil, publish(nil, true)
	}
	answers := make([]peerDiscovery, len(targets))
	answered := make([]bool, len(targets))
	count := 0
	var publishErr error
	for answer := range discoverPeers(ctx, targets, probe) {
		if ctx.Err() != nil || publishErr != nil {
			continue
		}
		answers[answer.index] = answer
		answered[answer.index] = true
		count++
		var round []peerDiscovery
		for i := range answers {
			if answered[i] {
				round = append(round, answers[i])
			}
		}
		publishErr = publish(round, count == len(targets))
	}
	if err := ctx.Err(); err != nil {
		return answers, err
	}
	return answers, publishErr
}
