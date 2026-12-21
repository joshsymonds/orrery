package enginehost

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/redact"
)

// ErrFleetUnknownChoice reports a fleet warden return whose choice is none of the five the warden may make.
// ErrFleetUnknownClass reports a launch of a class the board does not list as launched. ErrFleetUnknownInstance reports
// a retire of a machine the board does not list as an instance of a launched class. ErrFleetEmptyReason reports a return
// with no reason, and ErrFleetNextLook one whose next look is not above zero. ErrFleetEmptyCause reports a tell or a
// report that names no cause, and ErrFleetEmptyTell one with no words.
var (
	ErrFleetUnknownChoice   = errors.New("unknown fleet choice")
	ErrFleetUnknownClass    = errors.New("unknown fleet class")
	ErrFleetUnknownInstance = errors.New("unknown fleet instance")
	ErrFleetEmptyReason     = errors.New("empty fleet reason")
	ErrFleetNextLook        = errors.New("fleet next look not above zero")
	ErrFleetEmptyCause      = errors.New("empty fleet cause")
	ErrFleetEmptyTell       = errors.New("empty fleet tell")
)

// FleetWardenPromptInput is what FleetWardenPrompt writes a fleet warden step's prompt from. Board is the fleet as the
// step reads it, Wake is the wake that started the step, and Last is the outcome of the warden's previous step, zero
// when it has none. Told is the notice of the warden that stands with the owner, when Standing says one does. Reports
// is the faults the warden reported that the failure ledger still holds, under Home, the repository the warden's
// steps run in, and Name is the warden's name, which those faults are kept under.
type FleetWardenPromptInput struct {
	Members     []grants.MemberOffer
	memberRows  string
	memberTotal int
	memberOther int
	memberLoads map[string]int
	Preview     *JudgePreview `json:"preview,omitempty"`
	Board       grants.FleetBoard
	Wake        grants.FleetWake
	Last        FleetOutcome
	Told        WardenTold
	Standing    bool
	Home        string
	Name        string
	Reports     WardenReports
}

// FleetOutcome is what the fleet warden's last step returned, and what the engine made of it. Refused is why the engine
// refused the choice, and it is empty when the engine carried the choice out. Note is what the engine adds of a choice
// it carried out: whether a tell alerted the owner, whether a report was recorded, and whether a cleared notice stood.
type FleetOutcome struct {
	Return  FleetWardenReturn
	Refused string
	Note    string
}

// fleetRole opens a fleet warden prompt.
const fleetRole = `You are the fleet warden. The fleet is the machines heavy work runs on. A launched class is a group of
machines the engine launches and retires, up to the class's most at once. A heard host is a machine that is already
there and that no class launches. This step judges capacity. Work placement is a separate decision. Judge the fleet below by what work waits for and what runs on it. You are
read-only: you change nothing except through the choice you return, and the engine carries it out. Each wake is a new
step with no memory of earlier ones, so judge from this prompt and its read-only tools. Use machine_now by machine, command_metrics by grant,
failure_list and failure_get by item. On a guidance wake, tell once what your choices cannot carry out.
`

// fleetChoices closes a fleet warden prompt: the choices a step may make and what the engine does with each.
const fleetChoices = `
Return one choice as JSON, for example {"status":"done","choice":"wait","reason":"the queue is moving","nextLook":300}.
Omit unused fields. Return status "done", choice, its arguments, reason (why you decided as you did), and nextLook
(a positive integer number of seconds to wait before the fleet is looked at again). Any
choice but tell may carry cleared, true when what your standing notice says no longer holds: the engine then alerts the
owner once that it cleared, with your reason and this board.

- launch: class, a launched class named above. The engine launches one machine of that class. The engine refuses a launch
  when the class already has its most machines up or launching, and tells you so in the next prompt.
- retire: instance, a machine of a launched class named above. The engine retires that machine.
- wait: change nothing; look again after nextLook seconds.
- tell: cause and tell, one notice for the owner, for what is the owner's call. The engine sends the owner the words and
  this board under the cause, and alerts the owner only when the cause is not the standing notice's.
- report: cause and tell, a fault of the engine. The engine records the words and this board in the failure ledger under
  the cause, and tells the owner nothing.
`

// fleetWardenSchema is the JSON schema a fleet warden's return follows: one of its five choices, the argument of that
// choice, a reason, a nextLook above zero, and whether its standing notice cleared.
const fleetWardenSchema = fleetSchemaHead + `["launch","retire","wait","tell","report"],` +
	`"description":"the choice the engine carries out"},` +
	`"class":{"type":"string","description":"for launch: the launched class to launch one machine of"},` +
	`"instance":{"type":"string","description":"for retire: the machine of a launched class to retire"},` + fleetSchemaTail

const fleetSchemaHead = `{"type":"object","additionalProperties":false,` +
	`"required":["status","choice","reason","nextLook"],` +
	`"properties":{"status":{"type":"string","enum":["done"]},` +
	`"choice":{"type":"string","enum":`

const fleetSchemaTail = `"cause":{"type":"string","description":"for tell and report: a short name for what it is about, ` +
	`kept the same for as long as it is about the same thing"},` +
	`"tell":{"type":"string",` +
	`"description":"for tell: the notice for the owner; for report: the fault, for the failure ledger"},` +
	`"cleared":{"type":"boolean",` +
	`"description":"true when what your standing notice told the owner no longer holds; not with tell"},` +
	`"reason":{"type":"string","description":"why you decided as you did"},` +
	`"nextLook":{"type":"integer",` +
	`"description":"after how many seconds the fleet is looked at again, above zero"}}}`

// FleetWardenSchema returns the JSON schema a fleet warden's return follows, which is FleetWardenReturn.
func FleetWardenSchema() string {
	return fleetWardenSchema
}

// FleetWardenPrompt returns the prompt of one fleet warden step, written from in. It holds the warden's role, who hears
// what (wardenOwnerRole), the fleet's board, why the step woke, what the previous step returned and what the engine
// made of it, the notice of the warden that stands with the owner, the faults it reported that the failure ledger
// still holds, and the choices. It holds no earlier step's memory: a step judges from the board and those alone.
func FleetWardenPrompt(in FleetWardenPromptInput) string {
	var out strings.Builder
	out.WriteString(fleetRole)
	out.WriteString(wardenOwnerRole)
	out.WriteString(estimateAdvice)
	out.WriteString(judgeDirection)
	out.WriteString(JudgeView(in.Preview))
	out.WriteString(fleetBoardText(in.Board))
	out.WriteString(JudgeText(fleetWakeText(in.Wake), judgeWakeBytes))
	out.WriteString(JudgeText(fleetLastText(in.Board, in.Last), judgeWakeBytes))
	out.WriteString(JudgeText(wardenToldText(in.Told, in.Standing, fleetBoardHead), judgeStandingBytes))
	out.WriteString(JudgeText(wardenReportsText(in.Home, in.Name, in.Reports), judgeStandingBytes))
	return JudgeText(out.String(), judgeBodyBytes-len(fleetChoices)) + fleetChoices
}

const capacityRole = `You are the fleet warden, read-only except through this ruling.
Weigh “Your owner's priorities” first. Protect useful work and owner responsiveness; pack eligible work and
retire surplus within existing authority. Judge recovery yourself. Link trouble or exit 75 isn't confirmed loss.
Never replay an uncertain effect. Pending, ambiguous, draining and replacing all count against the same spot
limit. Price isn't permission; budget, denial and safety shutdown stand. Choose when to check again even on
uncertainty. This ruling changes capacity, never grants work or transfers leases.
`

func (s *capacityStep) prompt(in FleetWardenPromptInput) string {
	var out strings.Builder
	out.WriteString(capacityRole)
	out.WriteString(estimateAdvice)
	out.WriteString(judgeDirection)
	out.WriteString(JudgeView(in.Preview))
	if slices.Contains(s.choices, FleetTell) {
		out.WriteString(wardenOwnerRole)
	}
	out.WriteString(capacityDemand(in.Board))
	// Legacy wake details can include the launcher's raw last lines.
	in.Wake.Why = ""
	out.WriteString(fleetWakeText(in.Wake))
	if last := in.Last; last.Return.Choice != "" {
		fmt.Fprintf(&out, "Previous choice %s: %s. %s\n", last.Return.Choice, last.Return.Reason, last.Note)
		if last.Refused != "" {
			fmt.Fprintf(&out, "Refusal or uncertainty: %s\n", last.Refused)
		}
	}
	out.WriteString(s.facts)
	out.WriteString(wardenToldText(in.Told, in.Standing, fleetBoardHead))
	out.WriteString(wardenReportsText(in.Home, in.Name, in.Reports))
	out.WriteString(`
Return JSON: status "done", one choice below for this slot and generation, reason and nextLook (positive
integer seconds). Omit unused fields. Use cleared:true only to clear a standing notice, never with tell.
`)
	for _, choice := range s.choices {
		switch choice {
		case FleetTell:
			out.WriteString("- tell: cause and tell (owner notice); capacity unchanged.\n")
		case FleetReport:
			out.WriteString("- report: cause and tell (fault for the failure ledger); capacity unchanged.\n")
		default:
			fmt.Fprintf(&out, "- %s: %s.\n", choice, capacityMeaning(fleet.CapacityAction(choice)))
		}
	}
	return redact.Text(out.String())
}

func capacityMeaning(action fleet.CapacityAction) string {
	switch action {
	case fleet.CapacityLaunch:
		return "reserve and launch one spot generation"
	case fleet.CapacityReuse:
		return "open verified placement eligibility for fresh work rulings"
	case fleet.CapacityDrain:
		return "close placement; leave existing work running"
	case fleet.CapacityReconcile:
		return "investigate existing effects and return interrupted work for a fresh ruling, not a replay"
	case fleet.CapacityReplace:
		return "reserve a new generation after fencing and proven vacancy"
	case fleet.CapacityRetire:
		return "retire this owned idle generation only after work and collection finish"
	case fleet.CapacityWait:
		return "leave capacity unchanged"
	default:
		return ""
	}
}

// capacityDemand projects pressure and queue order, not commands or list errors.
func capacityDemand(board grants.FleetBoard) string {
	var out strings.Builder
	fmt.Fprintf(&out, "\n"+fleetBoardHead+"%s. Waiting by purpose: %v (priority order below).\n",
		board.At.UTC().Format(time.RFC3339), board.Waiting)
	for _, wait := range board.First {
		fmt.Fprintf(&out, "- request %s project %s epic %s %s %s; %s; waited %s; pending: %s",
			wait.Request, wait.Project, wait.Epic, wait.Kind, wait.Ref, fleetExpectedText(wait.Expected),
			wardenAgeText(board.At, wait.Since), wardenReasonText("", wait))
		if wait.Admit.Maker != "" {
			fmt.Fprintf(&out, "; admit by %s: %s", wait.Admit.Maker, wait.Admit.Reason)
		}
		out.WriteByte('\n')
	}
	for _, machine := range board.Machines {
		out.WriteString(fleetMachineText(machine))
	}
	return redact.Text(out.String())
}

func capacityFacts(view CapacityView, fault string) string {
	var out strings.Builder
	snapshot, board := view.Snapshot, view.Board
	target := snapshot.Target
	fmt.Fprintf(&out, "Slot %s class %s via %s; board %s generation %d revision %d.\n",
		board.Slot, snapshot.Class, snapshot.Launcher, board.BoardID, board.Generation, board.Revision)
	fmt.Fprintf(&out, "Target %q generation %d launch %q provider %q machine %q incarnation %q.\n",
		target.Name, target.Generation, target.LaunchID, target.ProviderID,
		target.Machine.GetMachineId(), target.Machine.GetIncarnation())
	fmt.Fprintf(
		&out,
		"Placement open=%t draining=%t effect uncertain=%t; last %s %s. Receipts: %v.\n",
		snapshot.PlacementOpen,
		snapshot.Draining,
		snapshot.EffectUncertain,
		snapshot.Action,
		snapshot.Reason,
		view.Receipts,
	)
	if op := snapshot.Pending; op != nil {
		fmt.Fprintf(&out, "Pending %s operation %s revision %d.\n", op.Action, op.OperationID, op.Revision)
	}
	for _, old := range snapshot.Fenced {
		fmt.Fprintf(&out, "Fenced generation %d provider %s incarnation %s.\n",
			old.Generation, old.ProviderID, old.Machine.GetIncarnation())
	}
	out.WriteString(capacityObservationText(snapshot.Observation))
	owners := view.Owners.Occupancy
	fmt.Fprintf(&out, "Progress: placement barrier closed=%t owners complete=%t unresolved reservations=%d.\n",
		view.Owners.Closed, owners.Complete, len(owners.Unresolved))
	for _, use := range snapshot.Uses {
		capacityProgress(&out, use)
	}
	for _, use := range owners.Uses {
		if !slices.Contains(snapshot.Uses, use) {
			capacityProgress(&out, use)
		}
	}
	for _, wake := range snapshot.Wakes {
		fmt.Fprintf(
			&out,
			"Pending wake %s operation %q look %q: %s\n",
			wake.WakeID,
			wake.OperationID,
			wake.LookID,
			wake.Reason,
		)
	}
	if look := snapshot.NextLook; look != nil {
		fmt.Fprintf(&out, "Next look %s due %s: %s\n", look.LookID, look.Due.Format(time.RFC3339Nano), look.Reason)
	} else {
		out.WriteString("No outstanding look.\n")
	}
	for _, issue := range []string{fault, view.Fault} {
		if issue != "" {
			fmt.Fprintf(&out, "Pending fault: %s\n", issue)
		}
	}
	return out.String()
}

func capacityProgress(out *strings.Builder, use fleet.CapacityUse) {
	fmt.Fprintf(out, "- request %s grant %q lease %q generation %d attempt %q result %q wake %q; "+
		"released=%t holder resolved=%t collection=%q effect uncertain=%t.\n",
		use.RequestID, use.GrantID, use.LeaseID, use.Target.Generation, use.AttemptID, use.ResultID,
		use.WakeID, use.Released, use.HolderResolved, use.Collection, use.EffectUncertain)
}

const capacityUnknownCost = "unknown"

func capacityObservationText(obs *fleet.CapacityObservation) string {
	if obs == nil {
		return "Provider, permission, budget and costs unknown.\n"
	}
	var out strings.Builder
	provider := obs.Provider
	fresh := provider.Freshness
	fmt.Fprintf(&out, "Observed %s valid until %s authenticated=%t list failed=%t uncertain=%t presence=%q "+
		"owned=%t covers %q through revision %d.\n", fresh.ObservedAt.Format(time.RFC3339),
		fresh.ValidUntil.Format(time.RFC3339), fresh.Authenticated, provider.ListFailed, provider.Uncertain,
		obs.Presence, obs.OwnershipVerified, obs.CoveredOperation, obs.ThroughRevision)
	fmt.Fprintf(&out, "Guard %q shutdown=%t; budget remaining USD %s; occupants %d.\n",
		obs.Permission, obs.SafetyShutdown, capacityUSD(provider.BudgetRemaining), len(provider.Instances))
	for _, instance := range provider.Instances {
		billable := capacityUnknownCost
		if instance.Billable != nil {
			billable = instance.Billable.String()
		}
		fmt.Fprintf(&out, "- %s spot=%t pending=%t uncertain=%t hourly USD %s billable %s actual USD %s.\n",
			instance.ID, instance.Spot, instance.Pending, instance.Uncertain,
			capacityUSD(instance.HourlyUSD), billable, capacityUSD(instance.ActualUSD))
	}
	return out.String()
}

func capacityUSD(value *float64) string {
	if value == nil {
		return capacityUnknownCost
	}
	return fmt.Sprint(*value)
}

// fleetBoardText returns the fleet board: its classes, its machines and its waiting requests.
func fleetBoardText(board grants.FleetBoard) string {
	var out strings.Builder
	fmt.Fprintf(&out, "\n"+fleetBoardHead+"%s.\n", board.At.UTC().Format(time.RFC3339))
	if board.ClassesErr != "" {
		fmt.Fprintf(&out, "Classes not read: %s.\n", JudgeText(board.ClassesErr, judgeLabelBytes))
	}
	fmt.Fprintf(&out, "Launched classes (%d):\n", len(board.Classes))
	if len(board.Classes) == 0 {
		out.WriteString("- none\n")
	}
	for _, class := range firstRows(board.Classes) {
		fmt.Fprintf(&out, "- class %s: live %d, launching %d, most %d", class.Name, class.Live, class.Launching,
			class.Most)
		if class.ListErr != "" {
			fmt.Fprintf(&out, "; its last list failed: %s", JudgeText(class.ListErr, 100))
		}
		out.WriteString(".\n")
	}
	fmt.Fprintf(&out, "Machines (%d):\n", len(board.Machines))
	if len(board.Machines) == 0 {
		out.WriteString("- none\n")
	}
	for _, machine := range firstRows(board.Machines) {
		out.WriteString(JudgeText(fleetMachineText(machine), judgeLineBytes))
	}
	if n := len(board.Machines) - judgeRows; n > 0 {
		fmt.Fprintf(&out, "%d more machines; machine_now {\"machine\":%q}\n", n, board.Machines[judgeRows].Name)
	}
	if n := len(board.Classes) - judgeRows; n > 0 {
		fmt.Fprintf(&out, "%d more classes; warden_board {}\n", n)
	}
	out.WriteString(fleetWaitingText(board))
	return JudgeText(out.String(), judgeBoardBytes)
}

// fleetMachineText returns one machine of the board: whether it is a heard host or an instance of a class, its CPUs and
// busy CPUs, its cores granted, its memory, its GPUs and their busy count, its video memory and the part in use, and its
// runs. Readings the state did not give say so.
func fleetMachineText(machine grants.FleetBoardMachine) string {
	kind := "heard host"
	if machine.Class != "" {
		kind = "instance of class " + machine.Class
	}
	cpuBusy, gpuBusy, vramUsed := "busy not read", "busy not read", "used not read"
	if machine.BusyRead {
		cpuBusy = fmt.Sprintf("%.1f busy", machine.BusyCPUs)
		gpuBusy = fmt.Sprintf("%.1f busy", machine.GPUBusy)
		vramUsed = wardenBytesText(float64(machine.VRAMUsed)) + " used"
	}
	return fmt.Sprintf("- %s, %s: %d CPUs (%s), %.1f cores granted, memory %s, %d GPUs (%s), VRAM %s (%s), runs %d.\n",
		machine.Name, kind, machine.CPUs, cpuBusy, machine.Cores, wardenBytesText(float64(machine.MemBytes)),
		machine.GPUs, gpuBusy, wardenBytesText(float64(machine.VRAMBytes)), vramUsed, machine.Runs)
}

// fleetWaitingText returns the waiting requests of the board: how many wait by purpose, and the first of them in queue
// order, each with its expected cost, how long it has waited and why it waits.
func fleetWaitingText(board grants.FleetBoard) string {
	var out strings.Builder
	total := 0
	purposes := make([]string, 0, len(board.Waiting))
	for _, kind := range slices.Sorted(maps.Keys(board.Waiting)) {
		total += board.Waiting[kind]
		purposes = append(purposes, fmt.Sprintf("%s %d", fleetPurposeText(kind), board.Waiting[kind]))
	}
	fmt.Fprintf(&out, "Waiting (%d)", total)
	if total > 0 {
		fmt.Fprintf(&out, " by purpose: %s", strings.Join(purposes, ", "))
	}
	out.WriteString(".\n")
	for _, wait := range firstRows(board.First) {
		fmt.Fprintf(&out, "- request %s, ref %s, epic %s, purpose %s, argv %s. Expected %s; waited %s; reason %s.\n",
			wait.Request, wait.Ref, wait.Epic, fleetPurposeText(wait.Kind), JudgeCommand(wait.Command, true),
			fleetExpectedText(wait.Expected), wardenAgeText(board.At, wait.Since), wardenReasonText("", wait))
		out.WriteString(wait.Comparison)
	}
	if more := total - len(firstRows(board.First)); more > 0 {
		fmt.Fprintf(&out, "- and %d more waiting. Read warden_board {} and follow nextCursor.\n", more)
	}
	return out.String()
}

// fleetPurposeText returns what a request runs for, or that it runs for none the engine launched.
func fleetPurposeText(kind grants.Kind) string {
	if kind == "" {
		return "none the engine launched"
	}
	return string(kind)
}

// fleetExpectedText returns what a request is expected to cost: its peak memory and its cores when they were measured,
// the machine it is judged on, and unmeasured when they were not.
func fleetExpectedText(expected grants.Expectation) string {
	if !expected.Measured {
		return "unmeasured"
	}
	text := fmt.Sprintf("peak %s, %.1f cores", wardenBytesText(float64(expected.PeakBytes)), expected.Cores())
	if expected.Machine != "" {
		text += ", judged on machine " + expected.Machine
	}
	return text
}

// fleetWakeText returns why the step woke: the reasons that fired, and the fact that each named, with the lines of its
// output that continue on the next line.
func fleetWakeText(wake grants.FleetWake) string {
	reasons := make([]string, len(wake.Reasons))
	for i, reason := range wake.Reasons {
		reasons[i] = string(reason)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\nWoken at %s by %s.\n", wake.At.UTC().Format(time.RFC3339), strings.Join(reasons, ", "))
	if wake.Why != "" {
		fmt.Fprintf(&out, "- %s\n", strings.ReplaceAll(wake.Why, "\n", "\n  "))
	}
	return out.String()
}

// fleetLastText returns what the step's last return decided and what the engine made of it, with the engine's note of a
// choice it carried out. A refused launch names the class, its instances on the board and its most, so the next step
// sees why the engine would not launch. It returns "" when no step has returned yet.
func fleetLastText(board grants.FleetBoard, last FleetOutcome) string {
	ret := last.Return
	if ret.Choice == "" {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\nYour last step decided %s (reason: %s).\n", fleetChoiceText(ret), ret.Reason)
	if last.Refused == "" {
		out.WriteString("The engine carried it out.\n")
		if last.Note != "" {
			fmt.Fprintf(&out, "%s.\n", last.Note)
		}
		return out.String()
	}
	fmt.Fprintf(&out, "The engine refused it: %s.\n", last.Refused)
	if ret.Choice == FleetLaunch {
		out.WriteString(fleetRefusedLaunchText(board, ret.Class))
	}
	return out.String()
}

// fleetChoiceText returns the choice of a return with its argument: the class of a launch, the instance of a retire, the
// cause of a tell or a report.
func fleetChoiceText(ret FleetWardenReturn) string {
	switch ret.Choice {
	case FleetLaunch:
		return "launch of class " + ret.Class
	case FleetRetire:
		return "retire of instance " + ret.Instance
	case FleetTell, FleetReport:
		return string(ret.Choice) + " under cause " + ret.Cause
	default:
		return string(ret.Choice)
	}
}

// fleetRefusedLaunchText returns what the board says of the class a refused launch named: its instances, its live and
// launching counts and its most. A class the board does not list as launched is named as one.
func fleetRefusedLaunchText(board grants.FleetBoard, class string) string {
	i := slices.IndexFunc(board.Classes, func(c grants.FleetBoardClass) bool { return c.Name == class })
	if i < 0 {
		return fmt.Sprintf("Class %s is not a launched class on this board.\n", class)
	}
	launched := board.Classes[i]
	var instances []string
	for _, machine := range board.Machines {
		if machine.Class == class {
			instances = append(instances, machine.Name)
		}
	}
	names := "no instances"
	if len(instances) > 0 {
		names = fmt.Sprintf("%d instances (%s)", len(instances), strings.Join(instances, ", "))
	}
	return fmt.Sprintf("Class %s has %s: %d live, %d launching; its most is %d.\n",
		class, names, launched.Live, launched.Launching, launched.Most)
}

// CheckFleetWardenReturn returns why the return ret may not be carried out on board, and nil when it may. A launch names
// a launched class on the board, a retire names an instance of a launched class on it, a tell and a report each name a
// cause and give their words, and a choice that is none of the five is refused. Every choice needs a reason and a
// nextLook above zero. Whether the choice is wise is the warden's to judge, and the check judges no more than that.
func CheckFleetWardenReturn(board grants.FleetBoard, ret FleetWardenReturn) error {
	switch ret.Choice {
	case FleetLaunch:
		if !fleetHasClass(board, ret.Class) {
			return fmt.Errorf("launch of %q: %w", ret.Class, ErrFleetUnknownClass)
		}
	case FleetRetire:
		if !fleetHasInstance(board, ret.Instance) {
			return fmt.Errorf("retire of %q: %w", ret.Instance, ErrFleetUnknownInstance)
		}
	case FleetTell, FleetReport:
		if strings.TrimSpace(ret.Cause) == "" {
			return fmt.Errorf("%s names no cause: %w", ret.Choice, ErrFleetEmptyCause)
		}
		if strings.TrimSpace(ret.Tell) == "" {
			return fmt.Errorf("%s has no words: %w", ret.Choice, ErrFleetEmptyTell)
		}
	case FleetWait:
	default:
		return fmt.Errorf("choice %q: %w", ret.Choice, ErrFleetUnknownChoice)
	}
	if strings.TrimSpace(ret.Reason) == "" {
		return ErrFleetEmptyReason
	}
	if ret.NextLook <= 0 || int64(ret.NextLook) > wardenMaxCheckSeconds {
		return fmt.Errorf("next look %d: %w", ret.NextLook, ErrFleetNextLook)
	}
	return nil
}

// fleetHasClass reports whether board lists a launched class named name.
func fleetHasClass(board grants.FleetBoard, name string) bool {
	return slices.ContainsFunc(board.Classes, func(c grants.FleetBoardClass) bool { return c.Name == name })
}

// fleetHasInstance reports whether board lists a machine named name that is an instance of a launched class.
func fleetHasInstance(board grants.FleetBoard, name string) bool {
	return slices.ContainsFunc(board.Machines, func(m grants.FleetBoardMachine) bool {
		return m.Name == name && m.Class != "" && fleetHasClass(board, m.Class)
	})
}
