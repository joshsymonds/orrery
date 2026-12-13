package accountroute

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/ledger"
)

// failoverClaims returns the usage limit claims a subscription account is limited on, in the order a tie between their
// resets goes by: among the claims that limit an account at once, the one with the latest reset is the one it is limited
// on, and a tie goes to the claim listed first.
func failoverClaims() []string {
	return []string{"5h", "7d", "7d_oi"}
}

// statusRejected is the status of a reading whose claim is limited.
const statusRejected = "rejected"

// failoverPrefix starts the reason a request that failed over records.
const failoverPrefix = "failover "

// untilSeparator separates the claim from the reset in the reason a request that failed over records.
const untilSeparator = " until "

// Account is what failover knows of one stored account: whether it is a subscription account, and the group it is in,
// which is empty for an account in none.
type Account struct {
	Subscription bool
	Group        string
}

// Limit is the claim that limits an account now, and that claim's reset in unix seconds.
type Limit struct {
	Claim string
	Until int64
}

// Failover is the subscription account a limited account's requests go on, with the claim that limits the limited
// account and that claim's reset in unix seconds.
type Failover struct {
	Account string
	Claim   string
	Until   int64
}

// currentWindow distinguishes actionable readings from retained history. An unknown reset cannot establish a window.
func currentWindow(reading ledger.Reading, now int64) bool {
	return !reading.Dropped && reading.Status != "withdrawn" && reading.Reset != nil && *reading.Reset > now
}

// hasHeadroom requires evidence in the window itself. A measured zero counts, but a reset on its own does not.
func hasHeadroom(reading ledger.Reading, now int64) bool {
	return currentWindow(reading, now) && reading.Status != statusRejected &&
		(reading.Utilization != nil || reading.Status == "allowed" || reading.Status == "allowed_warning")
}

// Limited returns the rejected current claim with the latest reset, or false if none limits account at now.
func Limited(readings []ledger.Reading, account string, now int64) (Limit, bool) {
	var limit Limit
	found := false
	for _, claim := range failoverClaims() {
		reading, ok := readingOf(readings, account, claim)
		if !ok || reading.Status != statusRejected || !currentWindow(reading, now) {
			continue
		}
		if !found || *reading.Reset > limit.Until {
			limit = Limit{Claim: claim, Until: *reading.Reset}
			found = true
		}
	}

	return limit, found
}

// Choose returns the failover of the limited account from at now: the eligible account with the most headroom on the
// claim that limits from. Headroom on a claim is one minus the utilization of its latest reading, and an account with no
// reading of the claim, or a current allowance without utilization, has full headroom. Equal headroom goes to the account
// with the lower id. It reports false when from is not limited now, or when no account is eligible.
func Choose(accounts map[string]Account, readings []ledger.Reading, from string, now int64) (Failover, bool) {
	limit, limited := Limited(readings, from, now)
	if !limited {
		return Failover{}, false
	}

	var best string
	var bestHeadroom float64
	found := false
	for _, candidate := range slices.Sorted(maps.Keys(accounts)) {
		headroom, eligible := candidateHeadroom(accounts, readings, from, candidate, limit.Claim, now)
		if !eligible {
			continue
		}
		if !found || headroom > bestHeadroom {
			best, bestHeadroom, found = candidate, headroom, true
		}
	}
	if !found {
		return Failover{}, false
	}

	return Failover{Account: best, Claim: limit.Claim, Until: limit.Until}, true
}

// Eligible reports whether candidate may take the requests of from at now. It may when from is a subscription account
// in a group, candidate is another subscription account in that same group, and candidate is not limited on any claim.
// If from is limited, any reading of that claim on candidate must also show usable headroom.
func Eligible(accounts map[string]Account, readings []ledger.Reading, from, candidate string, now int64) bool {
	limit, _ := Limited(readings, from, now)
	_, eligible := candidateHeadroom(accounts, readings, from, candidate, limit.Claim, now)

	return eligible
}

// candidateHeadroom judges held and new targets alike. Only automatic failover gives an absent row full headroom.
func candidateHeadroom(
	accounts map[string]Account, readings []ledger.Reading, from, candidate, claim string, now int64,
) (float64, bool) {
	source, ok := accounts[from]
	if !ok || !source.Subscription || source.Group == "" || candidate == from {
		return 0, false
	}
	target, ok := accounts[candidate]
	if !ok || !target.Subscription || target.Group != source.Group {
		return 0, false
	}
	if _, limited := Limited(readings, candidate, now); limited {
		return 0, false
	}
	reading, present := readingOf(readings, candidate, claim)
	if !present {
		return 1, true
	}
	if !hasHeadroom(reading, now) {
		return 0, false
	}
	if reading.Utilization == nil {
		return 1, true
	}

	return 1 - *reading.Utilization, true
}

// FailoverReason is the reason a request that failed over records: failover <claim> until <reset>, where the reset is in
// unix seconds.
func FailoverReason(claim string, until int64) string {
	return failoverPrefix + claim + untilSeparator + strconv.FormatInt(until, 10)
}

// ParseFailoverReason reads a reason FailoverReason wrote, and returns its claim and reset. It reports false for any
// other reason, and for one whose reset is not a whole number of seconds.
func ParseFailoverReason(reason string) (string, int64, bool) {
	rest, found := strings.CutPrefix(reason, failoverPrefix)
	if !found {
		return "", 0, false
	}
	claim, after, found := strings.Cut(rest, untilSeparator)
	if !found || claim == "" {
		return "", 0, false
	}
	until, err := strconv.ParseInt(after, 10, 64)
	if err != nil {
		return "", 0, false
	}

	return claim, until, true
}

// readingOf returns the reading of claim that account holds, and whether it holds one.
func readingOf(readings []ledger.Reading, account, claim string) (ledger.Reading, bool) {
	for _, reading := range readings {
		if reading.Account == account && reading.Claim == claim {
			return reading, true
		}
	}

	return ledger.Reading{}, false
}
