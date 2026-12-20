package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
)

type outcomeQuery struct {
	store, ledger, design, contract, change, task, requirement, profile string
}

func (q *outcomeQuery) flags(flags *flag.FlagSet) {
	flags.StringVar(&q.store, "store", "", "controller database file")
	flags.StringVar(&q.ledger, "ledger", "", "ledger database file")
	flags.StringVar(&q.design, "design", "", "design id")
	flags.StringVar(&q.contract, "contract", "", "contract id")
	flags.StringVar(&q.change, "change", "", "change id")
	flags.StringVar(&q.task, "task", "", "task label, e.g. T1")
	flags.StringVar(&q.requirement, "requirement", "", "requirement id claimed or contributed to")
	flags.StringVar(&q.profile, "profile", "", "implementer agent that worked on a task")
}

func (q *outcomeQuery) validate(flags *flag.FlagSet, local bool) error {
	var refused string
	flags.Visit(func(set *flag.Flag) {
		switch set.Name {
		case usageJSONFlag, usageLocalFlag:
		case usageDaysFlag, usageURLFlag:
			if local {
				refused = "--" + set.Name + " cannot be used with --local"
			}
		default:
			if !local {
				refused = "--" + set.Name + " requires --local"
			} else if set.Value.String() == "" {
				refused = "--" + set.Name + " cannot be empty"
			}
		}
	})
	if refused != "" {
		return usageError{msg: "orrery usage: " + refused}
	}
	if q.task != "" {
		seq, err := strconv.ParseInt(strings.TrimPrefix(q.task, "T"), 10, 64)
		if err != nil || seq <= 0 || q.task != fmt.Sprintf("T%d", seq) {
			return usageError{msg: "orrery usage: --task needs a task label such as T1", cause: err}
		}
	}
	return nil
}

type outcomeSpend struct {
	InputTokens           int64 `json:"inputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	CacheReadTokens       int64 `json:"cacheReadTokens"`
	CacheWriteTokens      int64 `json:"cacheWriteTokens"`
	RequestsWithoutTokens int64 `json:"requestsWithoutTokens"`
	Requests              int64 `json:"requests"`
	ListNano              int64 `json:"listNanoUsd"`
	BilledNano            int64 `json:"billedNanoUsd"`
	Unpriced              int64 `json:"unpriced"`
	Unbilled              int64 `json:"unbilled"`
}

func (s *outcomeSpend) add(other outcomeSpend) {
	s.InputTokens += other.InputTokens
	s.OutputTokens += other.OutputTokens
	s.CacheReadTokens += other.CacheReadTokens
	s.CacheWriteTokens += other.CacheWriteTokens
	s.RequestsWithoutTokens += other.RequestsWithoutTokens
	s.Requests += other.Requests
	s.ListNano += other.ListNano
	s.BilledNano += other.BilledNano
	s.Unpriced += other.Unpriced
	s.Unbilled += other.Unbilled
}

func (s *outcomeSpend) cells() string {
	return fmt.Sprintf("%d\t%s\t%s\t%d\t%d", s.Requests, usageDollars(s.ListNano), usageDollars(s.BilledNano),
		s.Unpriced, s.Unbilled)
}

type outcomeCost struct {
	Role   string `json:"role"`
	Agent  string `json:"agent"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
	outcomeSpend
}

// A writer selection belongs to the task specification. Routing can override
// that choice, so each step reports its own agent and observed models.
type writerSelection struct {
	Version int64  `json:"version"`
	Source  string `json:"source"`
	Step    string `json:"step"`
	Writer  string `json:"writer"`
	Reason  string `json:"reason"`
}

// A step can issue requests at different efforts, or have no attributable usage at all.
type outcomeStep struct {
	Revision           string        `json:"revision"`
	PromptBytes        int64         `json:"promptBytes"`
	ID                 string        `json:"id"`
	Role               string        `json:"role"`
	Agent              string        `json:"agent"`
	Started            int64         `json:"started"`
	Ended              int64         `json:"ended"`
	End                string        `json:"end"`
	UnfinishedRequests int64         `json:"unfinishedRequests"`
	Costs              []outcomeCost `json:"costs"`
}

// An empty task holds the change's own work. A row with several requirements or writers is a single
// shared cost, even when the query selected just one of them.
type outcomeRow struct {
	Design            string            `json:"design"`
	Contract          string            `json:"contract"`
	AuthorizedVersion int64             `json:"authorizedVersion"`
	AuthorizedPlan    int64             `json:"authorizedPlan"`
	Change            string            `json:"change"`
	Phase             string            `json:"phase"`
	ReleaseTag        string            `json:"releaseTag"`
	Task              string            `json:"task"`
	Status            string            `json:"status"`
	Profiles          []string          `json:"profiles"`
	WriterSelections  []writerSelection `json:"writerSelections"`
	Requirements      []string          `json:"requirements"`
	Attempts          int64             `json:"attempts"`
	Recoveries        int64             `json:"recoveries"`
	StepSpanSeconds   *int64            `json:"stepSpanSeconds"`
	Steps             []outcomeStep     `json:"steps"`
	GateRunUsec       int64             `json:"gateRunUsec"`
	Reviews           int64             `json:"reviews"`
	FailedReviews     int64             `json:"failedReviews"`
	Findings          int64             `json:"findings"`
	CorrectionRounds  int64             `json:"correctionRounds"`
	Gates             int64             `json:"gates"`
	GateRetries       int64             `json:"gateRetries"`
	GateCPUUsec       int64             `json:"gateCpuUsec"`
	UnmeasuredGates   int64             `json:"unmeasuredGates"`
	MissingUsageSteps int64             `json:"missingUsageSteps"`
	Total             outcomeSpend      `json:"total"`
	Costs             []outcomeCost     `json:"costs"`
}

type requirementOutcome struct {
	Change      string `json:"change"`
	Requirement string `json:"requirement"`
	State       string `json:"state"`
}

type spendByID map[string]outcomeSpend

func (groups spendByID) add(id string, cost outcomeSpend) {
	if id == "" {
		return
	}
	sum := groups[id]
	sum.add(cost)
	groups[id] = sum
}

func (groups spendByID) write(table *tabwriter.Writer, label string) {
	if len(groups) == 0 {
		return
	}
	fmt.Fprintln(table, "\n"+label+"\t"+outcomeColumns)
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		sum := groups[id]
		fmt.Fprintf(table, "%s\t%s\n", id, sum.cells())
	}
}

type outcomeReport struct {
	UnattributedSteps *int                 `json:"unattributedSteps,omitempty"`
	ByDesign          spendByID            `json:"byDesign"`
	ByContract        spendByID            `json:"byContract"`
	ByChange          spendByID            `json:"byChange"`
	Scope             string               `json:"scope"`
	Rows              []*outcomeRow        `json:"rows"`
	Requirements      []requirementOutcome `json:"requirements"`
	Total             outcomeSpend         `json:"total"`
}

func (q *outcomeQuery) unfiltered() bool {
	return q.design == "" && q.contract == "" && q.change == "" && q.task == "" && q.requirement == "" &&
		q.profile == ""
}

func (q *outcomeQuery) matchesParent(row *outcomeRow) bool {
	return (q.design == "" || row.Design == q.design) && (q.contract == "" || row.Contract == q.contract)
}

func (q *outcomeQuery) matches(row *outcomeRow) bool {
	return (q.task == "" || row.Task == q.task) &&
		(q.profile == "" || slices.Contains(row.Profiles, q.profile)) &&
		(q.requirement == "" || slices.Contains(row.Requirements, q.requirement))
}

func (q *outcomeQuery) write(ctx context.Context, out io.Writer, asJSON bool) error {
	report, err := q.read(ctx)
	if err != nil {
		return fmt.Errorf("orrery usage: read local outcomes: %w", err)
	}
	if asJSON {
		if err = json.NewEncoder(out).Encode(report); err != nil {
			return fmt.Errorf("orrery usage: encode local outcomes: %w", err)
		}
		return nil
	}
	return report.writeText(out)
}

const outcomeColumns = "REQUESTS\tLIST\tBILLED\tUNPRICED\tUNBILLED"

func (r *outcomeReport) writeText(out io.Writer) error {
	var text strings.Builder
	fmt.Fprintln(&text, r.Scope)
	if r.UnattributedSteps != nil {
		fmt.Fprintf(&text, "Unattributed steps: %d\n", *r.UnattributedSteps)
	}
	fmt.Fprintln(&text, "ATTEMPTS counts writer steps. MISSING counts steps without attributable finalized requests.")
	fmt.Fprintln(
		&text,
		"SPAN is seconds from first step start to final step end. RECOVERIES counts orchestrator steps. "+
			"GATE USEC sums gate durations, including overlapping runs.",
	)
	fmt.Fprintln(&text, "CPU is measured gate microseconds; UNKNOWN counts gates without CPU. RETRIES are repeat"+
		" commands within a step. A dash means absent or unknown.")
	text.WriteString("\n")
	table := tabwriter.NewWriter(&text, 0, 0, usageColumnGap, ' ', 0)
	fmt.Fprintln(
		table,
		"DESIGN\tCONTRACT\tVERSION\tPLAN\tCHANGE\tPHASE\tTAG\tTASK\tSTATUS\tREQUIREMENTS\tPROFILES\tATTEMPTS\tREVIEWS\tFAILED\tFINDINGS"+
			"\tCORRECTION ROUNDS\tRECOVERIES\tSPAN\tGATES\tRETRIES\tGATE USEC\tCPU\tUNKNOWN\tMISSING\t"+outcomeColumns,
	)
	for _, row := range r.Rows {
		span := "-"
		if row.StepSpanSeconds != nil {
			span = strconv.FormatInt(*row.StepSpanSeconds, 10)
		}
		fmt.Fprintf(
			table,
			"%s\t%s\t%d\t%d\t",
			orNone(row.Design),
			orNone(row.Contract),
			row.AuthorizedVersion,
			row.AuthorizedPlan,
		)
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%s\n",
			orNone(row.Change), row.Phase, orNone(row.ReleaseTag), orNone(row.Task), orNone(row.Status),
			orNone(strings.Join(row.Requirements, ",")), orNone(strings.Join(row.Profiles, ",")),
			row.Attempts, row.Reviews, row.FailedReviews, row.Findings, row.CorrectionRounds,
			row.Recoveries, span, row.Gates, row.GateRetries, row.GateRunUsec, row.GateCPUUsec,
			row.UnmeasuredGates, row.MissingUsageSteps, row.Total.cells())
	}
	fmt.Fprintln(table, "\nCHANGE\tTASK\tROLE\tAGENT\tMODEL\tEFFORT\t"+outcomeColumns)
	for _, row := range r.Rows {
		for _, cost := range row.Costs {
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", orNone(row.Change), orNone(row.Task), orNone(cost.Role),
				orNone(cost.Agent), orNone(cost.Model), orNone(cost.Effort), cost.cells())
		}
	}
	fmt.Fprintln(table, "total\t\t\t\t\t\t"+r.Total.cells())
	r.ByDesign.write(table, "DESIGN")
	r.ByContract.write(table, "CONTRACT")
	r.ByChange.write(table, "CHANGE")
	if len(r.Requirements) > 0 {
		fmt.Fprintln(table, "\nCHANGE\tREQUIREMENT\tEVIDENCE")
		for _, item := range r.Requirements {
			fmt.Fprintf(table, "%s\t%s\t%s\n", item.Change, item.Requirement, item.State)
		}
	}
	if err := table.Flush(); err != nil {
		return fmt.Errorf("orrery usage: render local outcomes: %w", err)
	}
	if _, err := io.WriteString(out, text.String()); err != nil {
		return fmt.Errorf("orrery usage: write local outcomes: %w", err)
	}
	return nil
}
