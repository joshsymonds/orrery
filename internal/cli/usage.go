package cli

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// usageDefaultDays is the span `orrery usage` reads when --days does not name one.
const usageDefaultDays = 7

const (
	usageURLFlag  = "url"
	usageDaysFlag = "days"
	usageJSONFlag = "json"
)

// secondsPerDay is the length of one day of --days, in seconds.
const secondsPerDay = 24 * 60 * 60

// usageColumnGap is the spaces between two columns of a table.
const usageColumnGap = 2

// usageNone is what a table prints for a model, session kind or role that is empty.
const usageNone = "-"

// Usage writes to out what the LLM requests in the ledger of the serve at --url did over the --days days before now,
// from its Usage API's ModelTotals: first each model's requests, tokens and list cost by token kind, then each model,
// session kind and step role, both sorted by list cost, the highest first. The span ends at the second after now, so a
// request that started at now counts. With --json it writes the ModelTotals answer as one JSON object in place of the
// tables. List costs are what the requests cost at list price; billed costs are what was billed, and a subscription
// bills nothing.
func Usage(ctx context.Context, args []string, out io.Writer, now func() time.Time) error {
	flags := flag.NewFlagSet("usage", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	rawURL := flags.String(usageURLFlag, "", "base URL of the serve to read")
	days := flags.Int64(usageDaysFlag, usageDefaultDays, "days before now to read")
	asJSON := flags.Bool(usageJSONFlag, false, "write the answer as JSON")
	if err := flags.Parse(args); err != nil {
		return usageError{msg: fmt.Sprintf("orrery usage: %v", err), cause: err}
	}
	if flags.NArg() > 0 {
		return usageError{msg: fmt.Sprintf("orrery usage: unexpected argument %q", flags.Arg(0))}
	}
	if *rawURL == "" {
		return usageError{msg: "orrery usage: --url is required"}
	}
	if *days <= 0 {
		return usageError{msg: fmt.Sprintf("orrery usage: --days %d is not a positive number of days", *days)}
	}

	to := now().Unix() + 1
	from := to - *days*secondsPerDay
	client := orreryv1connect.NewUsageClient(
		ServeHTTPClient(), *rawURL)
	resp, err := client.ModelTotals(ctx, connect.NewRequest(&orreryv1.UsageModelTotalsRequest{From: from, To: to}))
	if err != nil {
		return fmt.Errorf("orrery usage: model totals: %w", err)
	}
	if *asJSON {
		encoded, encodeErr := protojson.Marshal(resp.Msg)
		if encodeErr != nil {
			return fmt.Errorf("orrery usage: encode the answer: %w", encodeErr)
		}
		_, err = fmt.Fprintf(out, "%s\n", encoded)
		return err //nolint:wrapcheck // a failed write to out is reported as the writer gives it
	}
	return writeUsage(out, from, to, resp.Msg.GetTotals())
}

// writeUsage writes the span and the two tables of totals to out.
func writeUsage(out io.Writer, from, to int64, totals []*orreryv1.UsageModelTotal) error {
	var text strings.Builder
	fmt.Fprintf(&text, "LLM requests that started from %s to %s UTC. LIST is the cost at list price, "+
		"BILLED what was billed; a subscription bills nothing. UNPRICED counts the requests with no list price.\n\n",
		usageTime(from), usageTime(to))
	models := byListCost(usageByModel(totals))
	// The table aligns its numbers right, so each model name is padded to the widest one to read from the left.
	width := len("total")
	for _, total := range models {
		width = max(width, len(orNone(total.GetModel())))
	}
	table := tabwriter.NewWriter(&text, 0, 0, usageColumnGap, ' ', tabwriter.AlignRight)
	fmt.Fprintf(table, "%-*s\tREQUESTS\tINPUT\tOUTPUT\tCACHE READ\tCACHE WRITE\t"+
		"LIST\tLIST INPUT\tLIST OUTPUT\tLIST CACHE READ\tLIST CACHE WRITE\tBILLED\tUNPRICED\t\n", width, "MODEL")
	var sum orreryv1.UsageModelTotal
	for _, total := range models {
		fmt.Fprintf(table, "%-*s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t\n",
			width, orNone(total.GetModel()), total.GetRequests(),
			usageTokens(total.GetInputTokens()), usageTokens(total.GetOutputTokens()),
			usageTokens(total.GetCacheReadTokens()), usageTokens(total.GetCacheWriteTokens()),
			usageDollars(total.GetListCostNanoUsd()), usageDollars(total.GetListInputNanoUsd()),
			usageDollars(total.GetListOutputNanoUsd()), usageDollars(total.GetListCacheReadNanoUsd()),
			usageDollars(total.GetListCacheWriteNanoUsd()), usageDollars(total.GetBilledCostNanoUsd()),
			total.GetUnpricedRequests())
		addUsage(&sum, total)
	}
	fmt.Fprintf(
		table,
		"%-*s\t%d\t\t\t\t\t%s\t\t\t\t\t%s\t%d\t\n",
		width,
		"total",
		sum.GetRequests(),
		usageDollars(sum.GetListCostNanoUsd()),
		usageDollars(sum.GetBilledCostNanoUsd()),
		sum.GetUnpricedRequests(),
	)
	if err := table.Flush(); err != nil {
		return fmt.Errorf("orrery usage: write the models: %w", err)
	}
	if sum.GetCompleteUsage()+sum.GetPartialUsage()+sum.GetMissingUsage() > 0 {
		fmt.Fprintf(
			&text,
			"\nAccounting rows with classified usage: %d complete, %d partial, %d missing. Counts include aggregate reports.\n",
			sum.GetCompleteUsage(),
			sum.GetPartialUsage(),
			sum.GetMissingUsage(),
		)
		if sum.GetReasoningReports() > 0 {
			fmt.Fprintf(
				&text,
				"Output includes %d reasoning tokens across %d reports.\n",
				sum.GetReasoningTokens(),
				sum.GetReasoningReports(),
			)
		}
	}
	text.WriteString("\nKIND is the orrery session that made the requests (- for none), and ROLE a step's agent.\n\n")
	table = tabwriter.NewWriter(&text, 0, 0, usageColumnGap, ' ', 0)
	fmt.Fprintln(table, "MODEL\tKIND\tROLE\tREQUESTS\tLIST\tBILLED\tUNPRICED")
	for _, total := range byListCost(totals) {
		fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%s\t%s\t%d\n",
			orNone(total.GetModel()), orNone(total.GetSessionKind()), orNone(total.GetRole()), total.GetRequests(),
			usageDollars(total.GetListCostNanoUsd()), usageDollars(total.GetBilledCostNanoUsd()),
			total.GetUnpricedRequests())
	}
	if err := table.Flush(); err != nil {
		return fmt.Errorf("orrery usage: write the uses: %w", err)
	}
	_, err := io.WriteString(out, text.String())
	return err //nolint:wrapcheck // a failed write to out is reported as the writer gives it
}

// usageByModel sums totals by model, whatever their session kind and role.
func usageByModel(totals []*orreryv1.UsageModelTotal) []*orreryv1.UsageModelTotal {
	models := map[string]*orreryv1.UsageModelTotal{}
	for _, total := range totals {
		sum, ok := models[total.GetModel()]
		if !ok {
			sum = &orreryv1.UsageModelTotal{Model: total.GetModel()}
			models[total.GetModel()] = sum
		}
		addUsage(sum, total)
	}
	summed := make([]*orreryv1.UsageModelTotal, 0, len(models))
	for _, sum := range models {
		summed = append(summed, sum)
	}
	return summed
}

// addUsage adds total's requests, tokens, costs and counts to sum.
func addUsage(sum, total *orreryv1.UsageModelTotal) {
	sum.Requests += total.GetRequests()
	sum.ReasoningTokens += total.GetReasoningTokens()
	sum.ReasoningReports += total.GetReasoningReports()
	sum.CompleteUsage += total.GetCompleteUsage()
	sum.PartialUsage += total.GetPartialUsage()
	sum.MissingUsage += total.GetMissingUsage()
	sum.InputTokens += total.GetInputTokens()
	sum.OutputTokens += total.GetOutputTokens()
	sum.CacheReadTokens += total.GetCacheReadTokens()
	sum.CacheWriteTokens += total.GetCacheWriteTokens()
	sum.BilledCostNanoUsd += total.GetBilledCostNanoUsd()
	sum.ListCostNanoUsd += total.GetListCostNanoUsd()
	sum.ListInputNanoUsd += total.GetListInputNanoUsd()
	sum.ListOutputNanoUsd += total.GetListOutputNanoUsd()
	sum.ListCacheReadNanoUsd += total.GetListCacheReadNanoUsd()
	sum.ListCacheWriteNanoUsd += total.GetListCacheWriteNanoUsd()
	sum.UnpricedRequests += total.GetUnpricedRequests()
	sum.UnbilledRequests += total.GetUnbilledRequests()
}

// byListCost returns totals sorted by list cost, the highest first, then by model, session kind and role.
func byListCost(totals []*orreryv1.UsageModelTotal) []*orreryv1.UsageModelTotal {
	sorted := slices.Clone(totals)
	slices.SortFunc(sorted, func(a, b *orreryv1.UsageModelTotal) int {
		return cmp.Or(
			cmp.Compare(b.GetListCostNanoUsd(), a.GetListCostNanoUsd()),
			cmp.Compare(a.GetModel(), b.GetModel()),
			cmp.Compare(a.GetSessionKind(), b.GetSessionKind()),
			cmp.Compare(a.GetRole(), b.GetRole()),
		)
	})
	return sorted
}

// usageDollars returns nano US dollars as dollars, rounded to the cent, such as $1234.57.
func usageDollars(nano int64) string {
	const nanoPerCent = 10_000_000
	cents := (nano + nanoPerCent/2) / nanoPerCent
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

// usageTokens returns a token count in millions, rounded to a tenth, such as 7338.2M.
func usageTokens(tokens int64) string {
	const perTenth = 100_000
	tenths := (tokens + perTenth/2) / perTenth
	return fmt.Sprintf("%d.%dM", tenths/10, tenths%10)
}

// usageTime returns a unix time as a UTC date and minute.
func usageTime(unix int64) string {
	return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04")
}

// orNone returns text, or usageNone when it is empty.
func orNone(text string) string {
	if text == "" {
		return usageNone
	}
	return text
}
