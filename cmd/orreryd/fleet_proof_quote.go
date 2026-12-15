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
	Class        string   `json:"class"`
	InstanceType string   `json:"instanceType"`
	Region       string   `json:"region"`
	Zone         string   `json:"zone"`
	Offerings    int      `json:"offerings"`
	PriceAt      string   `json:"priceAt"`
	Prices       []string `json:"prices"`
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
 | {class:$c, instanceType:$t, region:$r, zone:$z, offerings:$offers, priceAt:($at // ""), prices:([$rows[] | select(.Timestamp==$at) | .SpotPrice] | unique)}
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

// checkVacantBudget refuses unless the class has no unterminated instance and
// the monthly budget matches the class and has a positive remaining balance.
func (a spotAuthority) checkVacantBudget(sample spotSample) error {
	for _, box := range sample.Boxes {
		if box.State != phaseTerminated {
			return refuse("class is occupied; a quote is taken only before an instance exists")
		}
	}
	limit, limitErr := strconv.ParseFloat(sample.Limit, 64)
	spent, spentErr := strconv.ParseFloat(sample.Spent, 64)
	if limitErr != nil || spentErr != nil || limit != a.budget || !(spent >= 0) || math.IsInf(spent, 0) ||
		!(limit-spent > 0) {
		return refuse("monthly budget does not match the class or has no remaining balance")
	}
	return nil
}

// checkOfferingReply refuses unless the reply names exactly the requested
// class, zone and instance type, with one offering and one price value.
func checkOfferingReply(reply spotOfferingReply, class string, want SpotOffering) error {
	if reply.Class != class {
		return refuse("offering reply names another class")
	}
	if reply.Region != want.Region || reply.Zone != want.Zone {
		return refuse("offering reply names another zone")
	}
	if reply.InstanceType != want.InstanceType {
		return refuse("offering reply names another instance type")
	}
	switch reply.Offerings {
	case 0:
		return refuse("offering unavailable in zone")
	case 1:
	default:
		return refuse("offering ambiguous in zone")
	}
	switch len(reply.Prices) {
	case 0:
		return refuse("no spot price for offering")
	case 1:
		return nil
	default:
		return refuse("ambiguous spot price at latest timestamp")
	}
}

// parseOfferingPrice returns the one quoted price and its market timestamp. The
// price must be positive, finite and within the approved hourly limit.
func parseOfferingPrice(reply spotOfferingReply, limit float64) (float64, time.Time, error) {
	price, parseErr := strconv.ParseFloat(reply.Prices[0], 64)
	if parseErr != nil || !(price > 0) || math.IsInf(price, 0) {
		return 0, time.Time{}, refuse("invalid spot price")
	}
	if price > limit {
		return 0, time.Time{}, refuse("spot price above the approved hourly limit")
	}
	priceAt, timeErr := time.Parse(time.RFC3339Nano, reply.PriceAt)
	if timeErr != nil {
		return 0, time.Time{}, refuse("spot price timestamp missing or invalid")
	}
	return price, priceAt, nil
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
	if err := a.checkVacantBudget(sample); err != nil {
		return none, err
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
	if err := checkOfferingReply(reply, a.Class.Name, want); err != nil {
		return none, err
	}
	price, priceAt, err := parseOfferingPrice(reply, sel.Limits.MaxHourlyUSD)
	if err != nil {
		return none, err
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
