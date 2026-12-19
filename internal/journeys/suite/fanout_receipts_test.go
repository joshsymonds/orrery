package suite

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	fanoutHeading   = regexp.MustCompile(`(?m)^T[0-9]+ `)
	fanoutRevisions = regexp.MustCompile(`(?m)^Task base ([a-f0-9]{40}), candidate ([a-f0-9]{40})$`)
	fanoutReceipt   = regexp.MustCompile(
		`(?m)^(red|green) receipt ([a-f0-9]{32}) at ([a-f0-9]{40}): exit ([0-9]+), ran`,
	)
)

// Bind each named failure and pass to the task, command and revisions the
// release brief presents. The R1 reproduction is independent of those runs.
func fanoutReceipts(text string) bool {
	if !ordinaryReceipts(text) {
		return false
	}
	tasks, _, _ := strings.Cut(text, "\nReproduction ")
	seen := map[string]bool{}
	for i, task := range []string{fanoutInterface, fanoutFormal, fanoutBrief} {
		_, body, ok := strings.Cut(tasks, "\n"+task+" ")
		if !ok {
			return false
		}
		if next := fanoutHeading.FindStringIndex(body); next != nil {
			body = body[:next[0]]
		}
		test := fanoutTests()[i]
		command, err := json.Marshal(fanoutArgv(test))
		if err != nil || !strings.Contains(body, "\nCommand: "+string(command)+" (limit ") {
			return false
		}
		revs := fanoutRevisions.FindStringSubmatch(body)
		runs := fanoutReceipt.FindAllStringSubmatch(body, -1)
		if revs == nil || len(runs) != 2 {
			return false
		}
		red, green := runs[0], runs[1]
		for _, run := range runs {
			if seen[run[2]] {
				return false
			}
			seen[run[2]] = true
		}
		_, outputs, _ := strings.Cut(body, red[0])
		before, after, _ := strings.Cut(outputs, green[0])
		if red[1] != "red" || red[3] != revs[1] || red[4] != "1" || !strings.Contains(before, "--- FAIL: "+test+" ") ||
			green[1] != "green" || green[3] != revs[2] || green[4] != "0" || !strings.Contains(after, "--- PASS: "+test+" ") {
			return false
		}
	}
	return true
}
