package delivery

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
)

const (
	enrollMachine    = "enroll"
	enrollType       = "enrollType"
	removeMachine    = "remove"
	removeType       = "removeType"
	interruptMachine = "interrupt"
	resumeMachine    = "resume"
	drainMachine     = "drain"
	enableReuse      = "enableReuse"
	disableReuse     = "disableReuse"
)

// Pin membership and boot before saving the decision. Neither can be
// supplied by the model. Receipt replay never resolves a name again.
type machineEdit struct {
	Action   string       `json:"action"`
	Member   string       `json:"member,omitempty"`
	Host     string       `json:"host"`
	Revision int64        `json:"revision"`
	Boot     string       `json:"boot,omitempty"`
	Rule     *machineRule `json:"rule,omitempty"`
	Forget   []string     `json:"forget,omitempty"`
}

func literalName(words, name string) bool {
	if name == "" {
		return false
	}
	re, err := regexp.Compile(`(?i)(^|[^\pL\pN_.@-])` + regexp.QuoteMeta(name) + `($|[^\pL\pN_.@-]|\.(\s|$))`)
	return err == nil && re.MatchString(words)
}

// Amounts are verbatim dollars, never model-converted floats. In
// particular, "$1" is not evidence for "$10" or vice versa.
func ownerMicros(words, amount string) (int64, bool) {
	if amount == "" {
		return 0, true
	}
	if !strings.HasPrefix(amount, "$") || !literalName(words, amount) {
		return 0, false
	}
	whole, part, _ := strings.Cut(amount[1:], ".")
	const digits = 6
	if whole == "" || len(part) > digits || strings.Trim(whole+part, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseInt(whole+part+strings.Repeat("0", digits-len(part)), 10, 64)
	return n, err == nil
}

func (i schedulerIntent) machineAction() bool {
	switch i.Action {
	case enrollMachine,
		enrollType,
		removeMachine,
		removeType,
		interruptMachine,
		resumeMachine,
		drainMachine,
		enableReuse,
		disableReuse:
		return true
	}
	return false
}

func (i schedulerIntent) machineDecision(
	ctx context.Context,
	c *Controller,
	words string,
	r roster,
	s fleet.Snapshot,
	p schedulerProjects,
	catalog machineCatalog,
) (*machineEdit, string) {
	const unsafe = "No change. State the operation and target directly in this message."
	if !i.direct(words) || !i.validMachineFields() {
		return nil, unsafe
	}
	edit := &machineEdit{Action: i.Action, Host: i.Host, Revision: r.FleetRevision}
	if i.Action == enableReuse || i.Action == disableReuse {
		if i.Host != "" {
			return nil, unsafe
		}
		return edit, ""
	}
	if !validID(i.Host) || !literalName(i.Intent, i.Host) {
		return nil, unsafe
	}
	return i.resolveMachine(ctx, c, r, s, p, edit, catalog)
}

func (i schedulerIntent) resolveMachine(
	ctx context.Context,
	c *Controller,
	r roster,
	s fleet.Snapshot,
	p schedulerProjects,
	edit *machineEdit,
	catalog machineCatalog,
) (*machineEdit, string) {
	switch i.Action {
	case enrollMachine, enrollType:
		if _, ok := r.Machines[i.Host]; ok {
			return nil, "Already enrolled. Remove that membership before replacing its terms."
		}
		if _, ok := r.Hosts[i.Host]; ok {
			return nil, "That machine already has a membership. Its existing bounds still apply."
		}
		rule, reply := i.enrollment(ctx, c, p, catalog)
		if rule == nil {
			return nil, reply
		}
		edit.Rule = rule
	case removeType:
		if !r.Machines[i.Host].Type {
			return nil, "Which enrolled type should I remove?"
		}
		for _, name := range slices.Sorted(maps.Keys(r.Hosts)) {
			if r.Hosts[name].Rule == i.Host {
				edit.Forget = append(edit.Forget, name)
			}
		}
	default:
		return edit.onMember(r, s)
	}
	return edit, ""
}

func (i schedulerIntent) validMachineFields() bool {
	if i.Seconds != 0 || i.Question != "" {
		return false
	}
	return i.Action == enrollMachine || i.Action == enrollType ||
		(i.Project == "" && i.Total == "" && i.Hourly == "" && !i.Bindings && i.CPUs == 0 && i.MemoryMiB == 0)
}

func (edit *machineEdit) onMember(r roster, s fleet.Snapshot) (*machineEdit, string) {
	m, ok := r.Hosts[edit.Host]
	if !ok && edit.Action == removeMachine {
		if rule, found := r.Machines[edit.Host]; found && !rule.Type {
			return edit, ""
		}
	}
	if !ok {
		return nil, "Which enrolled machine should I change?"
	}
	if edit.Action == drainMachine {
		edit.Member = digestOf(m)
	}
	if edit.Action == removeMachine {
		edit.Forget = []string{edit.Host}
		if rule := r.Machines[m.Rule]; rule.Type {
			rule.Excluded = append(rule.Excluded, m.Instance)
			edit.Rule = &rule
		}
	}
	if edit.Action == interruptMachine {
		for _, h := range s.Hosts {
			if h.Host.ID == edit.Host {
				edit.Boot = h.Boot
			}
		}
		if edit.Boot == "" {
			return nil, "No current boot to interrupt. Drain stops new work."
		}
	}
	return edit, ""
}

func (i schedulerIntent) enrollment(
	ctx context.Context,
	c *Controller,
	p schedulerProjects,
	catalog machineCatalog,
) (*machineRule, string) {
	project, reply := p.resolve(i.Project)
	if reply != "" {
		return nil, reply
	}
	hourly, hOK := ownerMicros(i.Intent, i.Hourly)
	budget, bOK := ownerMicros(i.Intent, i.Total)
	const price = "No change. For priced capacity give a maximum hourly rate and a total budget in dollars."
	if !hOK || !bOK || hourly > 0 && (budget == 0 || !i.priceEvidence()) {
		return nil, price
	}
	if i.Bindings && !i.bindingEvidence() {
		return nil, "No change. Say whether private bindings are allowed. The project must also allow them."
	}
	rule := &machineRule{
		Name:     i.Host,
		Type:     i.Action == enrollType,
		Project:  project,
		Bindings: i.Bindings,
		Hourly:   hourly,
		Budget:   budget,
	}
	offers := catalog.offers
	if !rule.bindProvider(offers) {
		return nil, "No change. That type has multiple providers. Use a unique inventory type."
	}
	if rule.Provider == "" {
		if !rule.Type && !catalog.configured(i.Host) {
			return nil, "No change. I need current verified inventory for that machine."
		}
		return i.configuredMachine(ctx, c, rule)
	}

	if i.hasCapacity() {
		return nil, "No change. Use the verified inventory ceilings or adjust them in the inventory."
	}
	if !slices.ContainsFunc(slices.Collect(maps.Values(offers)), rule.permits) {
		return nil, price
	}
	return rule, ""
}

func (rule *machineRule) bindProvider(offers map[string]machineOffer) bool {
	for _, o := range offers {
		if rule.Type && o.Type != rule.Name || !rule.Type && o.Name != rule.Name {
			continue
		}
		if rule.Provider != "" && rule.Provider != o.Provider {
			return false
		}
		rule.Provider = o.Provider
		if !rule.Type {
			rule.Instance = o.Instance
		}
	}
	return true
}

func (i schedulerIntent) configuredMachine(
	ctx context.Context,
	c *Controller,
	rule *machineRule,
) (*machineRule, string) {
	if rule.Type {
		return nil, "No change. I need a verified provider inventory for this machine type."
	}
	if i.Host == c.host && !i.hasCapacity() {
		i.CPUs, i.MemoryMiB = localCapacity()
	} else if !i.capacityEvidence() {
		return nil, "No change. Please include the CPU and memory limits in MiB."
	}
	if rule.Hourly != 0 || rule.Budget != 0 || i.CPUs < 1 || i.MemoryMiB < 1 {
		return nil, "No change. For a configured free node give its CPU and memory ceilings in MiB, or use verified inventory."
	}
	sample, err := c.sample(ctx, i.Host, identityOnly)
	if err != nil {
		return nil, "No change. I couldn’t verify that configured command node."
	}
	rule.Provider, rule.Instance = "configured", sample.Root
	rule.Direct = &machineOffer{
		Name:      i.Host,
		Provider:  rule.Provider,
		Instance:  rule.Instance,
		Root:      sample.Root,
		Boot:      sample.Boot,
		Platform:  sample.Platform,
		CPUs:      i.CPUs,
		MemoryMiB: i.MemoryMiB,
	}
	if c.checkHost(rule.Direct.spec(0)) != nil {
		return nil, "No change. Check CPU and memory ceilings."
	}
	return rule, ""
}

func (c *Controller) applyMachineLedger(ctx context.Context, e *machineEdit) error {
	var err error
	switch e.Action {
	case removeMachine, removeType:
		c.placing.hosts.Lock()
		defer c.placing.hosts.Unlock()
		err = c.ledger.RemoveHosts(ctx, e.Forget)
	case interruptMachine:
		_, err = c.ledger.Interrupt(ctx, e.Host, e.Boot)
	}
	if err != nil {
		return fmt.Errorf("apply machine operation: %w", err)
	}
	return nil
}

func (r *roster) commitMachine(e *machineEdit) {
	if e.Action == removeMachine && e.Rule == nil {
		// A withdrawal applies to this provider instance under every
		// existing type, even if its individual membership was absent.
		if prior, ok := r.Machines[e.Host]; ok && !prior.Type {
			for id, rule := range r.Machines {
				if rule.Type && rule.Provider == prior.Provider && !slices.Contains(rule.Excluded, prior.Instance) {
					rule.Excluded = append(rule.Excluded, prior.Instance)
					r.Machines[id] = rule
				}
			}
		}
	}
	for _, host := range e.Forget {
		delete(r.Hosts, host)
		delete(r.Realized, host)
	}
	if e.Action == removeType || e.Action == removeMachine && e.Rule == nil {
		delete(r.Machines, e.Host)
	}
	if e.Rule != nil {
		if r.Machines == nil {
			r.Machines = map[string]machineRule{}
		}
		r.Machines[e.Rule.Name] = *e.Rule
	}
}

// A type may have gained another member while the Scheduler was
// interpreting a drain. Only cross automatic changes when the same
// target is still enrolled and no later owner operation intervened.
func (edit *machineEdit) current(r roster) bool {
	return r.FleetRevision == edit.Revision || edit.Action == drainMachine && edit.Revision >= r.LastOwnerRevision &&
		edit.Member != "" && digestOf(r.Hosts[edit.Host]) == edit.Member
}

func (c *Controller) applyMachine(ctx context.Context, key string, e *machineEdit) (string, error) {
	c.owning.Lock()
	defer c.owning.Unlock()
	r, _, err := c.recoverRoster(ctx)
	if err != nil {
		return "", err
	}
	if _, done := r.Operations[key]; done {
		return "This owner instruction was already recorded. Current fleet policy follows.", nil
	}
	const stale = "No change. The fleet changed while I was checking. Please review the current membership."
	if !e.current(r) {
		return stale, nil
	}
	pending := &fleetChange{ID: key, Edit: e}
	switch e.Action {
	case resumeMachine:
		if c.checkDrain(ctx, r, e.Host, false) != nil || !r.verified(r.Hosts[e.Host], c.inventory()) {
			return "No change. Reconnect the verified machine before resuming.", nil
		}
		pending.Resume = e.Host
	case drainMachine:
		pending.Drain = e.Host
	case enableReuse, disableReuse:
		pending.Reuse = new(e.Action == enableReuse)
	}
	if failure := c.writeOwner(ctx, func(current *roster) error {
		if current.Pending != nil || current.FleetRevision != r.FleetRevision {
			return fleet.ErrStale
		}
		current.Operations[key] = []byte(digestOf(e))
		current.Pending = pending
		return nil
	}); failure != nil {
		return "", failure
	}
	if failure := c.finishFleet(ctx, pending); failure != nil {
		return "", failure
	}
	c.wakeFleet()
	c.wakeDesign("")
	c.notifyScheduler()
	return e.result(), nil
}

func (edit *machineEdit) result() string {
	switch edit.Action {
	case interruptMachine:
		return "Recorded the confirmed loss of the observed boot on " + edit.Host + ". Unanswered starts keep their cost holds."
	case removeMachine:
		return "Removed " + edit.Host + " from scheduled work."
	case removeType:
		return "Removed type " + edit.Host + " and its scheduled members."
	case drainMachine:
		return "Draining " + edit.Host + ". No new reservations will start there."
	case resumeMachine:
		return "Ended the drain on " + edit.Host + ". Other restrictions still apply."
	case enableReuse:
		return "Fleet sharing is on for new opted-in requests."
	case disableReuse:
		return "Fleet sharing is off for new requests."
	}
	return "Recorded the owner’s enrollment for " + edit.Host + "."
}

func (r *roster) machineFacts(p schedulerProjects) string {
	var out strings.Builder
	if r.Reuse {
		out.WriteString("\nFleet sharing enabled for opted-in results")
	} else {
		out.WriteString("\nFleet sharing disabled")
	}
	for _, id := range slices.Sorted(maps.Keys(r.Machines)) {
		rule := r.Machines[id]
		kind := "machine"
		if rule.Type {
			kind = "machine type"
		}
		access := "source only"
		if rule.Bindings {
			access = "source and separately approved private bindings"
		}
		fmt.Fprintf(&out, "\nOwner enrolled %s %s (%s) for %s, %s, maximum %d micros/hour and %d micros total",
			kind, id, rule.Provider, p.label(rule.Project), access, rule.Hourly, rule.Budget)
		if len(rule.Excluded) > 0 {
			fmt.Fprintf(&out, ", %d excluded instances", len(rule.Excluded))
		}
	}
	return out.String()
}

var (
	cpuLimit    = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_.@-])(\d+)\s*(?:v?cpus?|cores?)\b`)
	memoryLimit = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_.@-])(\d+)\s*MiB\b`)
)

func (i schedulerIntent) hasCapacity() bool {
	return i.CPUs != 0 || i.MemoryMiB != 0 || cpuLimit.MatchString(i.Intent) || memoryLimit.MatchString(i.Intent)
}

// Check units when two numbers could be interchanged by a malformed
// decision. Names, history and separate questions supply no amounts.
func (i schedulerIntent) capacityEvidence() bool {
	cpu := cpuLimit.FindStringSubmatch(i.Intent)
	mem := memoryLimit.FindStringSubmatch(i.Intent)
	return cpu != nil && mem != nil && cpu[1] == strconv.FormatInt(i.CPUs, 10) &&
		mem[1] == strconv.FormatInt(i.MemoryMiB, 10)
}

func (i schedulerIntent) priceEvidence() bool {
	if i.Hourly == i.Total && strings.Count(i.Intent, i.Total) < 2 {
		return false
	}
	amount := regexp.QuoteMeta(i.Hourly)
	hourly, err := regexp.Compile(`(?i)(?:` + amount + `\s*(?:(?:per|an|each)\s+|/\s*)h(?:r|our)?\b` +
		`|\bhourly(?:\s+(?:rate|limit|cap|maximum))?(?:\s+(?:of|is))?\s*[:=]?\s*` + amount + `(?:$|[^\d.]|\.(?:\s|$)))`)
	return err == nil && hourly.MatchString(i.Intent)
}

func (i schedulerIntent) bindingEvidence() bool {
	deny := regexp.MustCompile(`(?i)\b(?:no|without|exclude|never|not|don't)\b.*\bbindings\b|\bsource only\b`)
	return literalName(i.Intent, "bindings") && !deny.MatchString(i.Intent)
}
