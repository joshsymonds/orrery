package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Owner (2026-12-11): every launch is checked before it happens, and the
// planner chooses among the approved offerings. This supplier only reads. It
// quotes the one offering the caller names, and only when that offering is in
// the independently approved selection. It never launches, retires or buys.

// errOfferingRefused wraps every refusal of a spot offering quote. Each refusal
// names its reason, so a reviewer can see which check stopped it.
var errOfferingRefused = errors.New("spot offering quote refused")

// SpotOffering is the one exact offering a launch would use.
type SpotOffering struct {
	InstanceType, Region, Zone string
}

// SpotQuote is a read-only spot market quote for one authorized offering taken
// while the class is vacant, before any instance exists. HourlyUSD is the spot
// market's hourly rate. It is not billing: actual cost is a separate observation.
// Provenance and Seal name the approved selection the quote was taken against,
// so the later occurrence and generation binding can check them.
type SpotQuote struct {
	Class      string
	Offering   SpotOffering
	HourlyUSD  float64
	PriceAt    time.Time
	Freshness  fleet.Freshness
	Provenance DeploymentProvenance
	Seal       string
	Evidence   *fv.FleetEvidence
}

// spotOfferingReply is the restricted output of quoteOffering. The script
// reduces AWS output to these fields and nothing else.
type spotOfferingReply struct {
	Class        string   `json:"Class"`
	InstanceType string   `json:"InstanceType"`
	Region       string   `json:"Region"`
	Zone         string   `json:"Zone"`
	Offerings    int      `json:"Offerings"`
	PriceAt      string   `json:"PriceAt"`
	Prices       []string `json:"Prices"`
}

// quoteOffering reads whether the exact instance type is offered in the zone,
// and the Linux/UNIX spot price at the latest market timestamp for that zone.
// Arguments are class, instance type, region and zone, and are passed as argv.
const quoteOffering = spotPrelude + `class=$1 type=$2 region=$3 zone=$4
offered=$(aws ec2 describe-instance-type-offerings --region "$region" --location-type availability-zone --filters "Name=instance-type,Values=$type" --output json)
history=$(aws ec2 describe-spot-price-history --region "$region" --instance-types "$type" --availability-zone "$zone" --product-descriptions Linux/UNIX --output json)
jq -ce --arg c "$class" --arg t "$type" --arg r "$region" --arg z "$zone" --argjson offered "$offered" --argjson history "$history" -n '
 ([$offered.InstanceTypeOfferings[]? | select(.InstanceType==$t and .Location==$z)] | length) as $offers
 | [$history.SpotPriceHistory[]? | select(.InstanceType==$t and .AvailabilityZone==$z and .ProductDescription=="Linux/UNIX")] as $rows
 | ([$rows[].Timestamp] | max) as $at
 | {Class:$c, InstanceType:$t, Region:$r, Zone:$z, Offerings:$offers, PriceAt:($at // ""), Prices:([$rows[] | select(.Timestamp==$at) | .SpotPrice] | unique)}
'
`

func refuse(reason string) error {
	return fmt.Errorf("%w: %s", errOfferingRefused, reason)
}

// permittedOffering reports whether the named offering is inside the approved
// placement. A selection that lists regions or zones restricts each to those.
func permittedOffering(sel ExerciseSelection, want SpotOffering) bool {
	p := sel.Placement
	return want.InstanceType != "" && want.Region != "" && want.Zone != "" &&
		slices.Contains(p.InstanceTypes, want.InstanceType) &&
		(len(p.Regions) == 0 || slices.Contains(p.Regions, want.Region)) &&
		(len(p.Zones) == 0 || slices.Contains(p.Zones, want.Zone))
}

// Quote reads the exact authorized offering and its spot price through the
// launcher's existing read boundary. It refuses unless the class is vacant, the
// monthly budget has room, the offering is confirmed in the zone, and the price
// is a single positive finite value. Every read shares one freshness window.
func (a spotAuthority) Quote(ctx context.Context, sel *ExerciseSelection, want SpotOffering) (SpotQuote, error) {
	var none SpotQuote
	if err := checkExerciseSelection(sel); err != nil {
		return none, err
	}
	if !enginehost.OperationLauncher(a.Class) || a.MaxAge <= 0 || a.budget <= 0 {
		return none, refuse("launcher class, freshness window or budget not configured")
	}
	if !permittedOffering(*sel, want) {
		return none, refuse("offering not in the approved selection")
	}
	sample, fresh, err := a.sample(ctx)
	if err != nil {
		return none, fmt.Errorf("%w: occupancy read failed: %w", errOfferingRefused, err)
	}
	for _, box := range sample.Boxes {
		if box.State != phaseTerminated {
			return none, refuse("class is occupied; a quote is taken only before an instance exists")
		}
	}
	limit, limitErr := strconv.ParseFloat(sample.Limit, 64)
	spent, spentErr := strconv.ParseFloat(sample.Spent, 64)
	if limitErr != nil || spentErr != nil || limit != a.budget || !(spent >= 0) || math.IsInf(spent, 0) ||
		!(limit-spent > 0) {
		return none, refuse("monthly budget does not match the class or has no remaining balance")
	}
	data, err := a.Host.Command(ctx, hostexec.CommandCall{Argv: quoteArgv(a.Class.Name, want)})
	if err != nil {
		return none, fmt.Errorf("%w: offering read failed: %w", errOfferingRefused, err)
	}
	if !a.Now().Before(fresh.ValidUntil) {
		return none, refuse("offering read is stale")
	}
	var reply spotOfferingReply
	if json.Unmarshal(data, &reply) != nil {
		return none, refuse("offering reply malformed")
	}
	if reply.Class != a.Class.Name {
		return none, refuse("offering reply names another class")
	}
	if reply.Region != want.Region || reply.Zone != want.Zone {
		return none, refuse("offering reply names another zone")
	}
	if reply.InstanceType != want.InstanceType {
		return none, refuse("offering reply names another instance type")
	}
	switch reply.Offerings {
	case 0:
		return none, refuse("offering unavailable in zone")
	case 1:
	default:
		return none, refuse("offering ambiguous in zone")
	}
	switch len(reply.Prices) {
	case 0:
		return none, refuse("no spot price for offering")
	case 1:
	default:
		return none, refuse("ambiguous spot price at latest timestamp")
	}
	price, parseErr := strconv.ParseFloat(reply.Prices[0], 64)
	if parseErr != nil || !(price > 0) || math.IsInf(price, 0) {
		return none, refuse("invalid spot price")
	}
	if price > sel.Limits.MaxHourlyUSD {
		return none, refuse("spot price above the approved hourly limit")
	}
	priceAt, timeErr := time.Parse(time.RFC3339Nano, reply.PriceAt)
	if timeErr != nil {
		return none, refuse("spot price timestamp missing or invalid")
	}
	return SpotQuote{
		Class:      a.Class.Name,
		Offering:   want,
		HourlyUSD:  price,
		PriceAt:    priceAt,
		Freshness:  fresh,
		Provenance: sel.Provenance,
		Seal:       sel.seal,
		Evidence:   providerEvidence("spot-quote/"+want.Region+"/"+want.Zone+"/"+want.InstanceType, reply),
	}, nil
}

func quoteArgv(class string, want SpotOffering) []string {
	return []string{"bash", "-c", quoteOffering, "spot-quote", class, want.InstanceType, want.Region, want.Zone}
}
