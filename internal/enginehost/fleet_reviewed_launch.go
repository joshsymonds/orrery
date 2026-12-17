package enginehost

import (
	"context"
	"slices"
	"strconv"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// reviewedLaunchMatches reports whether launch is exactly expected, the trusted envelope of a reviewed proof. Nothing is read from
// launch to decide what the wrapper is: the envelope is derived by the trusted check, so an inserted executable, environment word,
// shell token or argv word differs from it. An empty envelope matches nothing.
func reviewedLaunchMatches(launch, expected []string) bool {
	return len(expected) > 0 && slices.Equal(launch, expected)
}

// reviewedCaptureLaunched reports whether the launch a capture ran under is the launch its invocation approves. A wrapped reviewed
// proof launches exactly the envelope its trusted check derived, and its bare argv is never its launch. Every other capture
// launches exactly its argv.
func reviewedCaptureLaunched(inv FleetInvocation) bool {
	if inv.proofWrapped {
		return reviewedLaunchMatches(inv.Launch, inv.proofLaunch)
	}
	return slices.Equal(inv.Launch, inv.Argv)
}

// reviewedMetadataVerified reports whether a reserved proof may be verified at publication without a concrete envelope. Only the
// producer sets proofMetadata, and only for a reservation before placement, when no exchange directory exists. Such an occurrence
// names its stable recipe and approved argv and carries no envelope, so publication verifies its metadata and never launches it.
// An actual capture never has this flag, so it still requires the exact envelope.
func reviewedMetadataVerified(inv FleetInvocation) bool {
	return inv.proofMetadata && inv.proofWrapped && inv.proofRecipe != "" && len(inv.proofLaunch) == 0 &&
		slices.Equal(inv.Launch, inv.Argv)
}

// reviewedRecipeLaunch is the stable identity of the recipe a reviewed proof is approved under: the pinned base, the reviewed
// environment read at that base, and the approved argv. Each list is length-prefixed, so no word can move between them. The
// identity names no exchange directory. A check creates that directory only at placement, so the identity is one value before
// placement, after it and on reattach. The concrete envelope, which includes the directory, is compared exactly at capture.
func reviewedRecipeLaunch(base string, env, argv []string) string {
	parts := make([]string, 0, 4+len(env)+len(argv))
	parts = append(parts, "recipe", base, strconv.Itoa(len(env)))
	parts = append(parts, env...)
	parts = append(parts, strconv.Itoa(len(argv)))
	parts = append(parts, argv...)
	return signalIdentity(parts...)
}

// recipeLaunch is the stable recipe identity of this exchange: its pinned base, the reviewed environment read at that base, and
// the approved argv. It reads only the pinned base, so the producer derives it before any placement and the check derives the same
// value at placement and on reattach.
func (exchange *projectExchange) recipeLaunch(ctx context.Context, host hostexec.Host) (string, error) {
	env, err := exchange.reviewedCommandEnv(ctx, host)
	if err != nil {
		return "", err
	}
	return reviewedRecipeLaunch(exchange.req.Pin.Base, env, exchange.req.Manifest.GetArgv()), nil
}

// reviewedLaunchIdentity is the launch identity the candidate observes of an occurrence. A wrapped reviewed proof is identified by
// the stable recipe its trusted check derived, and a wrapped check with no recipe is refused. Every other occurrence is identified
// by the launch it runs, which is its argv.
func reviewedLaunchIdentity(inv FleetInvocation) (string, error) {
	if inv.proofWrapped {
		if inv.proofRecipe == "" {
			return "", ErrReviewedAuthority
		}
		return inv.proofRecipe, nil
	}
	return bareLaunchIdentity(inv.Launch), nil
}

// bareLaunchIdentity is the launch identity of a capture that runs its argv exactly. A selector whose launch is this value is bare,
// so only its stored row can rebuild it; any other launch identity is a wrapped recipe the producer must reopen.
func bareLaunchIdentity(argv []string) string {
	return signalIdentity(append([]string{"launch"}, argv...)...)
}
