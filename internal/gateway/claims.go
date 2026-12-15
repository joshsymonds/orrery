package gateway

import (
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/ledger"
)

// limitHeaderPrefix starts every header an Anthropic response uses to report a subscription credential's rate-limit
// state. The rest of the name is a claim name followed by one of that claim's fields, so
// anthropic-ratelimit-unified-7d-utilization is the seven-day claim's utilization.
const limitHeaderPrefix = "anthropic-ratelimit-unified-"

// The claim fields a header can name.
const (
	limitFieldUtilization = "utilization"
	limitFieldReset       = "reset"
	limitFieldStatus      = "status"
)

// UnifiedClaims reads Anthropic and Codex subscription claims, one per name in sorted order. Repeated, unreadable
// and top-level fields are omitted. receivedAt is the Unix second the headers arrived, for relative resets.
func UnifiedClaims(header http.Header, receivedAt int64) []ledger.Claim {
	claims := make(map[string]ledger.Claim)
	for name, values := range header {
		suffix, isLimit := strings.CutPrefix(strings.ToLower(name), limitHeaderPrefix)
		if !isLimit || len(values) != 1 {
			continue
		}

		claimName, field, found := cutLastDash(suffix)
		if !found || claimName == "" {
			continue
		}

		claim := claims[claimName]
		claim.Name = claimName
		if setClaimField(&claim, field, values[0]) {
			claims[claimName] = claim
		}
	}

	for _, window := range []string{"primary", "secondary"} {
		claim := codexClaim(header, window, receivedAt)
		if claim.Utilization != nil || claim.Reset != nil {
			claims[claim.Name] = claim
		}
	}

	names := slices.Sorted(maps.Keys(claims))
	result := make([]ledger.Claim, 0, len(names))
	for _, name := range names {
		result = append(result, claims[name])
	}

	return result
}

// observedClaims makes the implicit Anthropic provider of legacy unified fields explicit at
// the recorder boundary. Only codexClaim sets a slot during parsing: a unified header with
// a Codex-looking name is not evidence from the translator.
func observedClaims(header http.Header, receivedAt int64) []ledger.Claim {
	claims := UnifiedClaims(header, receivedAt)
	for i := range claims {
		if claims[i].Provider == "" {
			claims[i].Provider = ledger.ProviderClaude
			claims[i].Slot = claims[i].Name
		}
	}
	return claims
}

// codexClaim keeps the upstream slot and its actual duration. The primary window can itself be weekly. Neither a
// missing duration nor account-wide signals such as limit-reached say anything about a particular window's status.
func codexClaim(header http.Header, window string, receivedAt int64) ledger.Claim {
	field := func(name string) string {
		values := header.Values("X-Codex-" + window + "-" + name)
		if len(values) != 1 {
			return ""
		}
		return values[0]
	}

	claim := ledger.Claim{Name: "codex-" + window, Provider: ledger.ProviderCodex, Slot: window}
	if minutes, err := strconv.ParseInt(field("Window-Minutes"), 10, 64); err == nil && minutes > 0 {
		claim.Name += "-" + strconv.FormatInt(minutes, 10) + "m"
		const secondsPerMinute = 60
		if minutes <= math.MaxInt64/secondsPerMinute {
			claim.DurationSeconds = new(minutes * secondsPerMinute)
		}
	}
	if used, err := strconv.ParseFloat(field("Used-Percent"), 64); err == nil && used >= 0 && used <= 100 {
		claim.Utilization = new(used / 100)
	}
	if !setClaimField(&claim, limitFieldReset, field("Reset-At")) && receivedAt > 0 {
		after, err := strconv.ParseInt(field("Reset-After-Seconds"), 10, 64)
		if err == nil && after >= 0 && after <= math.MaxInt64-receivedAt {
			claim.Reset = new(receivedAt + after)
		}
	}
	return claim
}

// cutLastDash splits a header suffix at its last dash: the claim name before it and the field after it.
func cutLastDash(suffix string) (string, string, bool) {
	separator := strings.LastIndexByte(suffix, '-')
	if separator < 0 {
		return "", "", false
	}

	return suffix[:separator], suffix[separator+1:], true
}

// setClaimField records one header value in the claim it belongs to. It reports false, and leaves the claim as it was,
// for a field that is not one a claim has or a value that field cannot read.
func setClaimField(claim *ledger.Claim, field, value string) bool {
	switch field {
	case limitFieldUtilization:
		utilization, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(utilization) || math.IsInf(utilization, 0) || utilization < 0 {
			return false
		}

		claim.Utilization = &utilization
	case limitFieldReset:
		reset, err := strconv.ParseInt(value, 10, 64)
		if err != nil || reset <= 0 {
			return false
		}

		claim.Reset = &reset
	case limitFieldStatus:
		claim.Status = value
	default:
		return false
	}

	return true
}
