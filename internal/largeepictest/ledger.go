package largeepictest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/keylines"
	"github.com/joshsymonds/orrery/internal/store"
)

// PromptLimit is the line every prompt of the large epic stays under: 256 KiB, past which Claude refuses a prompt.
const PromptLimit = 256 << 10

// The shape of the large epic's failure ledger: its open items, how many of them are in the failing package, and how
// many of the others the epic itself reported.
const (
	LedgerOpen      = 1000
	LedgerInPackage = 200
	LedgerReported  = 20
	ledgerAreas     = 40
)

// LedgerListed is how many of the items the large epic reported a slice of its ledger lists whole: the first
// store.KnownFailuresShown of them. The rest of its open items are counted, not listed.
const LedgerListed = min(LedgerReported, store.KnownFailuresShown)

// FailingPackage is the package the large epic's failing gate fails in, as the ledger keys it: its directory under the
// module. FailingImport is its import path, as the gate's output prints it.
const (
	FailingPackage = "internal/hot"
	FailingImport  = "github.com/example/large/" + FailingPackage
)

// ledgerKinds are the kinds the ledger's items cycle through.
func ledgerKinds() []string {
	return []string{
		store.FailureKindHang, store.FailureKindAssertion, store.FailureKindCleanup, store.FailureKindEnvironment,
		store.FailureKindPanic,
	}
}

// LedgerPackage returns the package item n of the ledger is in: FailingPackage for the first LedgerInPackage items,
// and one of ledgerAreas other packages, none of which the failing gate's output names, for the rest.
func LedgerPackage(n int) string {
	if n < LedgerInPackage {
		return FailingPackage
	}
	return fmt.Sprintf("internal/area%02d", n%ledgerAreas)
}

// LedgerIdentity returns the identity of item n of the ledger: its package, a test and subtest of its own, the test
// file, a kind, and a description of the length the store's items have, so an item's identity and description are
// about 300 bytes as a prompt lists them.
func LedgerIdentity(n int) store.FailureIdentity {
	pkg := LedgerPackage(n)
	return store.FailureIdentity{
		Package: pkg,
		Test:    fmt.Sprintf("TestLedgerReattach%04d/after_restart", n),
		File:    pkg + "/holder_reattach_test.go",
		Kind:    ledgerKinds()[n%len(ledgerKinds())],
		Description: fmt.Sprintf("holder_reattach_test.go:%d: waited 30s for the holder to report its pane ended, "+
			"got state running; tmux on the test's socket answered has-session with exit 1, so the pane was gone "+
			"before the holder read its last line (31.%02ds)", 100+n%400, n%100),
	}
}

// RecordLedger records the large epic's failure ledger in st, under repository: LedgerOpen open items, one occurrence
// each, the first LedgerInPackage in FailingPackage. LedgerReported of the others are reported by epic, which must be
// an epic of repository in st, and the rest are upkeep findings with no epic.
func RecordLedger(tb testing.TB, st *store.Store, epic, repository string) {
	tb.Helper()
	at := time.Unix(ledgerUnix, 0)
	for n := range LedgerOpen {
		rec := store.FailureRecord{
			Repository: repository, Source: fmt.Sprintf("ledger:%d", n), Commit: "c0ffee",
			Ruling: store.FailureRulingUpkeep, Identity: LedgerIdentity(n),
		}
		if n >= LedgerInPackage && n < LedgerInPackage+LedgerReported {
			rec.Epic, rec.Ruling = epic, store.FailureRulingBase
		}
		rec.KeyLines = rec.Identity.Description
		if err := st.RecordFailure(tb.Context(), rec, at.Add(time.Duration(n)*time.Second)); err != nil {
			tb.Fatalf("record ledger item %d: %v", n, err)
		}
	}
}

// ledgerUnix is the unix second the ledger's first item is recorded at; each later item is recorded a second after.
const ledgerUnix = 1_765_000_000

// The shape of the failing gate's output GateOutput gives: more of each stream than any tail keeps, an ok line for a
// quiet package after every quietEvery passing tests, and a stderr log line stamped each second of a minute.
const (
	gateStdoutBytes = 64 << 10
	gateStderrBytes = 16 << 10
	quietEvery      = 50
	quietDigit      = 7
	minute          = 60
)

// GateOutput returns the output of the large epic's failing gate, a go test run that fails one test in FailingImport
// after the quiet packages pass: its stdout, its stderr, and its key lines, as a holder keeps them: the first
// keylines.HeadLines lines of each stream and every failure line, capped by keylines.Cap. No other package of the
// ledger is in it.
func GateOutput() (stdout, stderr string, keyLines []string) {
	var out strings.Builder
	for n := 0; out.Len() < gateStdoutBytes; n++ {
		fmt.Fprintf(&out, "=== RUN   TestHotSteady%04d\n--- PASS: TestHotSteady%04d (0.%02ds)\n", n, n, n%100)
		if n%quietEvery == quietEvery-1 {
			fmt.Fprintf(&out, "ok  \tgithub.com/example/large/internal/quiet%02d\t%d.%03ds\n", n/quietEvery,
				n%quietDigit, n)
		}
	}
	out.WriteString("=== RUN   TestHotReattach\n" +
		"    hot_test.go:212: waited 30s for the holder to report its pane ended, got state running\n" +
		"--- FAIL: TestHotReattach (31.02s)\nFAIL\nFAIL\t" + FailingImport + "\t48.113s\nFAIL\n")
	var errs strings.Builder
	for n := 0; errs.Len() < gateStderrBytes; n++ {
		fmt.Fprintf(&errs, "time=2026-12-09T10:%02d:%02dZ level=INFO msg=\"holder attached\" pane=%%%d socket=/tmp/"+
			"orrery-test-%d/tmux-1000/default\n", n/minute%minute, n%minute, n, n)
	}
	stdout, stderr = out.String(), errs.String()
	for _, stream := range []string{stdout, stderr} {
		seen := 0
		for line := range strings.SplitSeq(stream, "\n") {
			if line == "" {
				continue
			}
			seen++
			if seen <= keylines.HeadLines || keylines.Failure(line) {
				keyLines = append(keyLines, line)
			}
		}
	}
	return stdout, stderr, keylines.Cap(keyLines)
}

// sectionLogBytes is the size from which CheckSize logs a section of a prompt on its own, and headingLogBytes how much
// of the section's first line it logs to name it.
const (
	sectionLogBytes = 8 << 10
	headingLogBytes = 40
)

// CheckSize fails tb when prompt, the named prompt of the large epic, is not under PromptLimit bytes. It logs the
// prompt's size, and the size of each of its sections, headed `## `, of sectionLogBytes or more.
func CheckSize(tb testing.TB, name, prompt string) {
	tb.Helper()
	tb.Logf("%s prompt: %d bytes", name, len(prompt))
	for section := range strings.SplitSeq(prompt, "\n## ") {
		if len(section) >= sectionLogBytes {
			heading, _, _ := strings.Cut(section, "\n")
			if len(heading) > headingLogBytes {
				heading = heading[:headingLogBytes] + "..."
			}
			tb.Logf("  %s section %q: %d bytes", name, heading, len(section))
		}
	}
	if len(prompt) >= PromptLimit {
		tb.Errorf("%s prompt is %d bytes, want under %d", name, len(prompt), PromptLimit)
	}
}
