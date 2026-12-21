package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/redact"
	"github.com/joshsymonds/orrery/internal/store"
)

// Presentation budgets only. Return checks, dispatch and wake matching always use the full board.
const (
	judgeUnknown          = "unknown"
	judgeActiveRows       = 2
	judgeIndexRows        = judgeRows + judgeActiveRows
	judgeFacts            = 16
	judgeNameBytes        = 64
	judgeIDBytes          = 80
	judgeLabelBytes       = 128
	judgeLineBytes        = 256
	judgeNoteBytes        = 512
	judgeWakeBytes        = 768
	judgeStandingBytes    = 1024
	judgeExceptionalBytes = 5600
	judgeFactBytes        = 360

	judgeRows          = 5
	judgePreviewBytes  = 4096
	judgeBodyBytes     = protocol.WardenPromptBytes
	judgeGuidanceBytes = 6 << 10
	judgeBoardBytes    = 5 << 10
	judgeFieldBytes    = 160
)

const judgeDirection = `
Owner (2026-12-12): “The work should always go to warden: warden should rule whether something is in or out.”
Owner (2026-12-11): “Keeping prompts and context sizes small, with querying tools if the model wants to dig in further.”
Weigh comparable measured runs, estimate errors (actual minus submitted), contention and uncertainty, not a fixed run maximum or threshold. Missing is unknown, not zero. Check active handoffs before acting.
Count live waiting and running rows for demand. A journal row has no matching live waiter or grant. Check it for recovery before relying on it. Compare counts only within the same snapshot and scope.
Read warden_board part=argv with request or grant directly. For rows and guidance, dump or ruling keys use warden_board {}. Keep filters and pass page.snapshot and page.cursor from snapshot and nextCursor. Read run_estimates by request or grant; machine_history accepts signals and fromMs/toMs.
`

// Protect flag/value pairs as well as tokens embedded in shell scripts. Do this before quoting or taking a prefix.
var judgeSecret = regexp.MustCompile(
	`(?i)(\b(?:[\w-]*(?:password|passwd|secret|token|api[_-]?key)|bearer|authorization)["']?[ \t]*[:= \t][ \t]*)(?:bearer[ \t]+)?(?:"[^"\n]*"|'[^'\n]*'|[^\s,;]+)`,
)

func judgeSafe(s string) string {
	return judgeSecret.ReplaceAllString(redact.Text(s), "${1}[redacted]")
}

// JudgeText bounds a complete dynamic field, never splitting a UTF-8 character.
func JudgeText(text string, budget int) string {
	if budget < len("…") {
		return ""
	}
	text = judgeSafe(text)
	if len(text) <= budget {
		return text
	}
	const cut = "…"
	n := budget - len(cut)
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n] + cut
}

// JudgeCommand masks separate flag values before joining argv, including values containing spaces.
func JudgeCommand(args []string, quoted bool) string {
	safe := maskedCommand(args)
	if quoted {
		return JudgeText(argvText(safe), judgeFieldBytes)
	}
	return JudgeText(strings.Join(safe, " "), judgeFieldBytes)
}

func maskedCommand(args []string) []string {
	safe := make([]string, 0, len(args))
	hide := false
	for _, arg := range args {
		if hide {
			safe = append(safe, "[redacted]")
			hide = false
			continue
		}
		safe = append(safe, judgeSafe(arg))
		hide = judgeSecret.MatchString(arg+" value") && !judgeSecret.MatchString(arg)
	}
	return safe
}

func firstRows[T any](rows []T) []T { return rows[:min(len(rows), judgeRows)] }

func scriptCall(row *v1.WardenEntry) string {
	if row.Request == "" && row.Grant == "" {
		return judgeCall(nil)
	}
	return judgeCall(&v1.WardenBoardRequest{Request: row.Request, Grant: row.Grant, Part: argvPart})
}

func boardCall(request, grant, part string) string {
	if request != "" {
		grant = ""
	}
	call := judgeCall(&v1.WardenBoardRequest{Request: request, Grant: grant})
	if part != "" {
		call += " then part=" + part + " with returned key"
	}
	return call
}

func judgeCall(req *v1.WardenBoardRequest) string {
	if req == nil {
		return "warden_board {}"
	}
	data, err := json.Marshal(req)
	if err != nil || len(data) > judgeNoteBytes || judgeSafe(string(data)) != string(data) {
		return "warden_board {}"
	}
	return "warden_board " + string(data)
}

// snapshotOf uses the daemon broker's SnapshotSource. Older brokers and unavailable observations retain the
// legacy board; they must never be confused with an observed empty queue.
func snapshotOf(ctx context.Context, broker any) *grants.SignalSnapshot {
	source, ok := broker.(grants.SnapshotSource)
	if !ok {
		return nil
	}
	cut, err := source.SignalSnapshot(ctx)
	if err != nil {
		return nil
	}
	return &cut
}

type rulingReader interface {
	RunRulings(context.Context, string) ([]store.RunRuling, error)
}

func measured[T any](v *T) string {
	if v == nil {
		return judgeUnknown
	}
	return fmt.Sprint(*v)
}

func dimensions(dims *fleetv1.FleetDimensions) string {
	if dims == nil {
		return judgeUnknown
	}
	return fmt.Sprintf(
		"cores=%s RAM=%s GPU=%s VRAM=%s",
		measured(dims.CpuCores),
		measured(dims.RamBytes),
		measured(dims.GpuCount),
		measured(dims.VramBytes),
	)
}

func pressure(s *fleetv1.FleetSample) string {
	if s == nil {
		return judgeUnknown
	}
	return fmt.Sprintf("cpu=%s memory=%s io=%s", psi(s.Cpu), psi(s.Memory), psi(s.Io))
}

func psi(p *fleetv1.FleetPressure) string {
	if p == nil {
		return judgeUnknown
	}
	return measured(p.SomeAvg10)
}

func sustainedPressure(p *fleetv1.FleetPressure) string {
	if p == nil {
		return judgeUnknown
	}
	return measured(p.SomeAvg60)
}

func sampleText(sample *fleetv1.FleetSample) string {
	if sample == nil {
		return "sample unknown"
	}
	observed := judgeUnknown
	if sample.Observed != nil {
		observed = sample.Observed.AsTime().UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf(
		"source=%s observed=%s total %s available RAM=%s busy cores=%s pressure some10 %s some60 cpu=%s memory=%s io=%s missing=%d",
		JudgeText(
			sample.Source,
			judgeNameBytes,
		),
		observed,
		dimensions(sample.Capacity),
		measured(sample.AvailableRamBytes),
		measured(sample.BusyCores),
		pressure(sample),
		sustainedPressure(sample.Cpu),
		sustainedPressure(sample.Memory),
		sustainedPressure(sample.Io),
		len(sample.Missing),
	)
}

func feedbackText(feedback *fleetv1.FleetFeedback) string {
	if feedback == nil {
		return "comparable peaks and error unknown"
	}
	if feedback.AttemptId == "" && feedback.Readings != nil {
		return fmt.Sprintf("Prior %s wall_us=%s cpu_us=%s actual %s signed error %s",
			feedback.Outcome, measured(feedback.Readings.WallUsec), measured(feedback.Readings.CpuUsec),
			dimensions(feedback.Actual), dimensions(feedback.SignedError))
	}
	return fmt.Sprintf(
		"attempt %s %s actual (average cores, peak memory) %s signed error %s destination peak PSI some avg10 %s",
		JudgeText(feedback.AttemptId, judgeIDBytes),
		feedback.Outcome,
		dimensions(feedback.Actual),
		dimensions(feedback.SignedError),
		pressure(feedback.GetReadings().GetDestinationMax()),
	)
}

// judgeCut projects only a small index. For a task ruling restrict named work to that grant and its request;
// fleet totals still describe contention, without exporting another project's command, output or guidance.
func judgeCut(
	ctx context.Context,
	cut *grants.SignalSnapshot,
	host, grant string,
	reader rulingReader,
	members ...grants.MemberOffer,
) *JudgePreview {
	if cut == nil {
		return nil
	}
	page := &v1.SignalPageResult{
		Snapshot: cut.ID,
		AsOfMs:   cut.At.UnixMilli(),
		Total:    uint64(len(cut.Waiting) + len(cut.Running)),
	}
	board := &v1.WardenBoardResponse{Page: page}
	add := func(kind, text string) {
		board.Details = append(board.Details, &v1.SignalDetail{Kind: kind, Text: text})
	}
	focus := cut.Attempts[grant].RequestID
	add(
		"Counts",
		fmt.Sprintf(
			"waiting=%d running=%d machines=%d settling=%d holds=%d pending=%d",
			len(cut.Waiting),
			len(cut.Running),
			len(cut.Machines),
			len(cut.Settling),
			len(cut.Status.Holds),
			len(cut.Pending),
		),
	)
	if grant == "" && len(cut.Waiting) > 0 {
		first := cut.Waiting[0]
		add("Queue head", fmt.Sprintf("%s for %s", first.Reason, judgeAge(cut.At, first.Since)))
	}
	machineFacts(cut, host, add, members)
	pendingFacts(cut, focus, grant, add)
	handoffFact(cut, host, grant, add)
	runningFacts(ctx, cut, host, grant, reader, board, add)
	next := &v1.WardenBoardRequest{Grant: grant}
	active := len(board.Entries)
	for _, wait := range cut.Waiting {
		if grant != "" && (focus == "" || wait.Request != focus) {
			continue
		}
		if len(board.Entries)-active >= judgeRows {
			next.Request = wait.Request
			break
		}
		entry := &v1.WardenEntry{
			Request: wait.Request,
			State:   "waiting",
			Reason:  wardenReasonText(host, wait),
			SinceMs: wait.Since.UnixMilli(),
		}
		if prior := cut.Requests[wait.Request].GetPrior(); len(prior) > 0 && len(board.Entries) == active {
			entry.Feedback = prior[0]
		}
		board.Entries = append(board.Entries, entry)
	}
	page.Omitted = page.Total - uint64(len(board.Entries))
	return &JudgePreview{Board: board, Next: next}
}

func judgeAge(at, since time.Time) string {
	if since.IsZero() || at.IsZero() || since.After(at) {
		return judgeUnknown
	}
	return wardenAgeText(at, since)
}

type addFact func(kind, text string)

func fullPSI(p *fleetv1.FleetPressure) string {
	if p == nil {
		return judgeUnknown
	}
	return measured(p.FullAvg10)
}

func showMachine(name string, cut *grants.SignalSnapshot, add addFact) {
	sample := cut.Samples[name]
	add("Machine", name+" "+sampleText(sample))
	if sample == nil {
		return
	}
	age := judgeUnknown
	if sample.Observed.IsValid() && !cut.At.IsZero() {
		age = cut.At.Sub(sample.Observed.AsTime()).Round(time.Second).String()
	}
	add(
		"Pressure",
		fmt.Sprintf(
			"%s age=%s interval_us=%s full10 memory=%s io=%s node cgroup IO some10=%s (not all jobs)",
			name,
			age,
			measured(sample.IntervalUsec),
			fullPSI(sample.Memory),
			fullPSI(sample.Io),
			psi(sample.NodeIo),
		),
	)
	for _, d := range sample.Disks {
		if d != nil {
			add(
				"Disk",
				fmt.Sprintf(
					"%s %s busy%%=%s B/s=%s meanRWms=%s inFlight=%d",
					name,
					JudgeText(d.Device, judgeNameBytes),
					measured(d.BusyPercent),
					measured(d.BytesPerSecond),
					measured(d.MeanMillis),
					d.InFlight,
				),
			)
		}
	}
	for _, d := range sample.Devices {
		if d != nil {
			add(
				"GPU",
				fmt.Sprintf(
					"%s %s utilization=%s VRAM=%s",
					name,
					JudgeText(d.DeviceId, judgeNameBytes),
					measured(d.Utilization),
					measured(d.VramBytes),
				),
			)
		}
	}
}
func pressureFacts(cut *grants.SignalSnapshot, host string, add addFact, members []grants.MemberOffer) {
	show := func(name string) { showMachine(name, cut, add) }
	switch {
	case host != "":
		show(host)
	case len(members) != 0:
		// Member decisions can place work only on the offered routes. An
		// unknown sample there matters more than spare capacity elsewhere.
		shown := map[string]bool{}
		for _, offer := range members {
			for _, place := range offer.Places {
				if !shown[place.Machine] {
					shown[place.Machine] = true
					show(place.Machine)
				}
			}
		}
	default:
		for _, m := range cut.Machines[:min(judgeActiveRows, len(cut.Machines))] {
			show(m.Name)
		}
	}
}

func machineFacts(cut *grants.SignalSnapshot, host string, add addFact, members []grants.MemberOffer) {
	pressureFacts(cut, host, add, members)
	cost := judgeUnknown
	for _, provider := range cut.Providers {
		for _, instance := range provider.Instances {
			if host == "" || instance.Machine.GetMachineId() == host {
				cost = fmt.Sprintf(
					"%s USD actual=%s hourly=%s uncertain=%t pending=%t",
					instance.ID,
					measured(instance.ActualUSD),
					measured(instance.HourlyUSD),
					provider.Uncertain || instance.Uncertain,
					instance.Pending,
				)
				break
			}
		}
		if cost != judgeUnknown {
			break
		}
	}
	add("Cost", cost)
	for _, h := range cut.Status.Holds {
		if host == "" || h.Host == host {
			add("Hold", fmt.Sprintf("%s/%s age %s", h.Host, h.Member, judgeAge(cut.At, h.Since)))
			break
		}
	}
}

func pendingFacts(cut *grants.SignalSnapshot, focus, grant string, add addFact) {
	seen := map[string]bool{}
	for _, record := range cut.Pending {
		if grant != "" && (focus == "" || record.RequestId != focus) {
			continue
		}
		kind, why := "pending outcome", record.GetResult().GetExplanation()
		switch {
		case record.GetLease() != nil:
			kind, why = "lease", fmt.Sprintf(
				"grant %s holder %s released=%t",
				record.GetLease().GrantId,
				record.GetLease().HolderId,
				record.GetLease().Released,
			)
		case record.GetAttempt() != nil:
			kind, why = "attempt", fmt.Sprintf(
				"grant %s holder %s",
				record.GetAttempt().GrantId,
				record.GetAttempt().HolderId,
			)
		case record.GetHold() != nil:
			kind, why = "pending hold", record.GetHold().Explanation+" next="+record.GetHold().NextLookId
		case record.GetWake() != nil:
			kind, why = "wake", record.GetWake().Explanation
		case record.GetRuling() != nil:
			kind, why = "ruling", record.GetRuling().Explanation
		case record.GetNextLook() != nil:
			kind, why = "next look", record.GetNextLook().Due.AsTime().String()+" "+record.GetNextLook().Explanation
		case record.GetFeedback() != nil:
			kind, why = "feedback", feedbackText(record.GetFeedback())
		}
		if !seen[kind] {
			seen[kind] = true
			add(
				kind,
				fmt.Sprintf("%s request %s: %s", record.RecordId, record.RequestId, JudgeText(why, judgeFieldBytes)),
			)
		}
	}
}

// handoffFact keeps task-owned exceptional work visible even when ordinary runs fill the preview.
func handoffFact(cut *grants.SignalSnapshot, host, grant string, add addFact) {
	var first string
	count := 0
	for _, run := range cut.Running {
		if grant != "" && run.Grant != grant || host != "" && run.Machine != "" && run.Machine != host {
			continue
		}
		if run.Task != "" && (run.Mark != "" || run.Stalled || grant != "") {
			if count == 0 {
				first = boardCall("", run.Grant, "")
			}
			count++
		}
	}
	if count > 0 {
		add("Active task handoffs", fmt.Sprintf("%d; %s", count, first))
	}
}

func runningFacts(
	ctx context.Context,
	cut *grants.SignalSnapshot,
	host, grant string,
	reader rulingReader,
	board *v1.WardenBoardResponse,
	add addFact,
) {
	for _, run := range cut.Running {
		if grant != "" && run.Grant != grant || grant == "" && host != "" && run.Machine != "" && run.Machine != host {
			continue
		}
		id := cut.Attempts[run.Grant].RequestID
		entry := &v1.WardenEntry{
			Grant:   run.Grant,
			Request: id,
			Machine: run.Machine,
			SinceMs: run.Since.UnixMilli(),
			State:   "active run",
			Reason:  JudgeText(cut.Requests[id].GetProvenance().GetWorkload(), judgeLabelBytes),
		}
		if run.Task != "" && (run.Mark != "" || run.Stalled || grant != "") {
			entry.State = "active task handoff " + run.Task
		}
		board.Entries = append(board.Entries, entry)
		rulingFact(ctx, reader, run.Grant, add)
		if prior := cut.Requests[id].GetPrior(); len(prior) > 0 {
			entry.Feedback = prior[0]
		}
		if len(board.Entries) == judgeActiveRows {
			break
		}
	}
}

func rulingFact(ctx context.Context, reader rulingReader, grant string, add addFact) {
	if reader != nil {
		history, err := reader.RunRulings(ctx, grant)
		if err != nil {
			add("rulings", judgeUnknown)
		} else if len(history) > 0 {
			add(
				"rulings",
				fmt.Sprintf(
					"grant %s latest %s (%d omitted); command_metrics {\"grant\":%q}",
					grant,
					rulingLine(history[0]),
					len(history)-1,
					grant,
				),
			)
		}
	}
}

// WatchdogPreview selects a single task grant from a complete broker cut.
func WatchdogPreview(ctx context.Context, cut *grants.SignalSnapshot, host, grant string) *JudgePreview {
	if grant == "" {
		return nil
	}
	return judgeCut(ctx, cut, host, grant, nil)
}

// JudgeView renders the shared typed preview for all three judges. Keep continuation calls outside the row budget.
func JudgeView(preview *JudgePreview) string {
	if preview == nil || preview.Board == nil {
		return "\nFleet signals unknown; read warden_board {}.\n"
	}
	board := preview.Board
	var out strings.Builder
	page := board.GetPage()
	fmt.Fprintf(
		&out,
		"\nSnapshot %s: %d rows, %d omitted. Next: %s\n",
		JudgeText(page.GetSnapshot(), judgeLabelBytes),
		page.GetTotal(),
		page.GetOmitted(),
		judgeCall(preview.Next),
	)
	if len(board.Entries) > 0 {
		row := board.Entries[0]
		fmt.Fprintf(
			&out,
			"Script: %s; guidance: %s\n",
			scriptCall(row),
			boardCall(row.Request, row.Grant, "guidance"),
		)
	}
	for _, d := range board.Details[:min(judgeFacts, len(board.Details))] {
		fmt.Fprintf(&out, "%s: %s\n", JudgeText(d.Kind, 32), JudgeText(d.Text, judgeFactBytes))
	}
	for _, row := range board.Entries[:min(len(board.Entries), judgeIndexRows)] {
		fmt.Fprintf(
			&out,
			"%s request=%s grant=%s machine=%s age=%s %s\n",
			JudgeText(row.State, judgeIDBytes),
			JudgeText(row.Request, judgeIDBytes),
			JudgeText(row.Grant, judgeIDBytes),
			JudgeText(row.Machine, judgeNameBytes),
			judgeAge(time.UnixMilli(page.GetAsOfMs()), time.UnixMilli(row.SinceMs)),
			JudgeText(row.Reason, 100),
		)
		if row.Sample != nil {
			out.WriteString(sampleText(row.Sample) + "\n")
		}
		if row.Feedback != nil {
			out.WriteString(feedbackText(row.Feedback) + "\n")
			if dumps := row.Feedback.GetReadings().GetDumps(); len(dumps) > 0 {
				fmt.Fprintf(
					&out,
					"%d dumps, first %s; %s\n",
					len(dumps),
					JudgeText(dumps[0].ArtifactId, judgeIDBytes),
					boardCall(dumpRequest(row), "", "dump"),
				)
			}
		}
	}
	return JudgeText(out.String(), judgePreviewBytes)
}

// A dump in comparable feedback belongs to the earlier request, not the current one.
func dumpRequest(row *v1.WardenEntry) string {
	if id := row.GetFeedback().GetRequestId(); id != "" {
		return id
	}
	return row.Request
}
