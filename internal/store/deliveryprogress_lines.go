package store

import (
	"fmt"
	"strings"
	"time"
)

// The elapsed time includes waits, starting at Change creation.
func (p *DeliveryProgress) header() string {
	header := p.Change + " " + p.Phase
	if !p.Created.IsZero() && !p.At.Before(p.Created) {
		header += " elapsed " + p.At.Sub(p.Created).Truncate(time.Second).String()
	}
	if p.Contract != "" {
		header += fmt.Sprintf(" | plan_get agreement %s v%d Plan %d (last membership)", p.Contract, p.Version, p.Plan)
	}
	if p.Paused {
		header += " paused"
	}
	if p.Parked {
		header += " parked"
	}
	if p.StandingWait != nil {
		header += fmt.Sprintf(" wait #%d", p.StandingWait.Seq)
	}
	if p.Questions > 0 {
		header += fmt.Sprintf(" open questions=%d", p.Questions)
	}
	return header
}

// Lines summarizes progress for the Planner and Director. Only the display
// is shortened, never the returned counts or the stored graph.
func (p *DeliveryProgress) Lines() []string {
	lines := []string{p.header(), fmt.Sprintf("%d model step starts%s", p.Starts, progressCounts(p.ByRole))}
	if len(p.WaitingFor) > 0 {
		lines = append(lines, "Changes we are waiting for: "+progressChanges(p.WaitingFor))
	}
	if len(p.Blocking) > 0 {
		lines = append(lines, "Changes waiting on this Change: "+progressChanges(p.Blocking))
	}
	if d := p.Previous; d != nil {
		line := fmt.Sprintf("Since turn %d (%s): %d starts, %d integrated, %d tasks with new green receipts",
			d.Turn, p.At.Sub(d.At).Truncate(time.Second), d.Starts, d.Integrated, d.Captures+d.Judged)
		if d.SameSecond != 0 {
			line += fmt.Sprintf(" (+%d starts in decision second, order unknown)", d.SameSecond)
		}
		lines = append(lines, line)
	}
	if len(p.Tasks) > 0 {
		line := "Tasks" + progressCounts(p.Tasks) + " | integrated " + progressIDs(p.Integrated) +
			" | retained revisions " + progressIDs(p.Retained)
		if len(p.Unconfirmed) > 0 {
			line += " | failed batch, reachability unknown " + progressIDs(p.Unconfirmed)
		}
		lines = append(lines, line)
		if p.Tasks[taskDone] > 0 {
			lines = append(lines, "Done tasks with green receipts: exit 0 "+progressIDs(p.Captures)+
				", judged pass "+progressIDs(p.Judged))
		}
	}
	if len(p.Waits) > 0 {
		lines = append(lines, progressWaits(p.Waits))
	}
	return lines
}

func progressWaits(holds []ProgressWait) string {
	var waits strings.Builder
	for i, w := range holds {
		line := w.line()
		if waits.Len()+len(line) > progressWaitBytes {
			fmt.Fprintf(&waits, " … +%d more, change_get tasks", len(holds)-i)
			break
		}
		if i > 0 {
			waits.WriteString(" / ")
		}
		waits.WriteString(line)
	}
	return "Task holds: " + waits.String()
}

func (w *ProgressWait) line() string {
	line := fmt.Sprintf("T%d", w.Task)
	if len(w.DependsOn) > 0 {
		line += " depends_on " + progressIDs(w.DependsOn)
	}
	if len(w.AfterTasks) > 0 {
		line += " after_tasks " + progressIDs(w.AfterTasks)
	}
	if len(w.Unknown) > 0 {
		line += " check reachability " + progressIDs(w.Unknown)
	}
	if w.Held != "" {
		line += " " + w.Held
	}
	if w.Question > 0 {
		line += fmt.Sprintf(" Q%d", w.Question)
	}
	return line
}

func progressCounts[N int | int64](counts map[string]N) string {
	var text strings.Builder
	for _, key := range sortedKeys(counts) {
		name := key
		if name == "" {
			name = "(unrecorded)"
		}
		fmt.Fprintf(&text, " %s=%d", name, counts[key])
	}
	return text.String()
}

func progressIDs(ids []int64) string {
	if len(ids) == 0 {
		return "0"
	}
	var text strings.Builder
	for i, id := range ids {
		if i == progressExamples {
			fmt.Fprintf(&text, " … +%d (change_get tasks)", len(ids)-i)
			break
		}
		if i > 0 {
			text.WriteByte(',')
		}
		fmt.Fprintf(&text, "T%d", id)
	}
	return text.String()
}

// progressExamples limits repeated ids in the prompt, independent of scheduling.
const progressExamples = 8

// progressWaitBytes keeps dense graphs out of the prompt.
const progressWaitBytes = 384

func progressChanges(ids []string) string {
	if len(ids) <= progressExamples {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s … +%d (plan_get)", strings.Join(ids[:progressExamples], ", "), len(ids)-progressExamples)
}
