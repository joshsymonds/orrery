package interpret

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestIntegratorRoleTakesOriginsSideOfAMeasuredFile asserts that the role text has a conflicted file that records a
// measurement the Done gates or evidence commands check taken whole from origin, never measured again in the turn, with
// a kept that says the check that measures the merged tree reads origin's newer file. It names no path of any one
// repository.
func TestIntegratorRoleTakesOriginsSideOfAMeasuredFile(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"a baseline, a recorded measurement or a snapshot of measured values, such as a recorded table of test times or " +
			"binary sizes,",
		"whose content the epic's Done gates or evidence commands measure again or check",
		"Take origin's whole version of such a file, with took origin",
		"even when the repository has a command that measures it again",
		"do not measure it again and do not edit it by hand",
		"Its kept says that the check that measures the merged tree reads origin's newer file, so a real " +
			"regression still fails that check.",
		"A check that fails against a measured file you took from origin is never answered by measuring the file " +
			"again",
	} {
		if !strings.Contains(integratorRole, want) {
			t.Errorf("integrator role lacks %q", want)
		}
	}
	for _, path := range []string{"testdata/", "test-budget.json", "remote-test-budget-update", "CPU budget"} {
		if strings.Contains(integratorRole, path) {
			t.Errorf("integrator role names the repository path %q", path)
		}
	}
}

// TestIntegratorRoleRegeneratesAFileGeneratedFromItsSources asserts that a file the repository generates from its
// sources is still made again with the repository's generator, and that a snapshot is no longer among them.
func TestIntegratorRoleRegeneratesAFileGeneratedFromItsSources(t *testing.T) {
	t.Parallel()
	want := "A file the repository generates from its sources, such as code generated from a schema or a lock file, is " +
		"never resolved by hand: resolve its sources, then make it again with the repository's own generator, and its " +
		"took is regenerated."
	if !strings.Contains(integratorRole, want) {
		t.Errorf("integrator role lacks %q", want)
	}
	if strings.Contains(integratorRole, "a lock file or a snapshot is never resolved by hand") {
		t.Error("integrator role still has a snapshot made again by its generator")
	}
}

// TestIntegratorRoleRunsEveryCommandToItsEnd asserts that the role text has every command the integrator starts run to
// its end within its turn, a long one in the background that orreryd waits for, and forbids a log watcher.
func TestIntegratorRoleRunsEveryCommandToItsEnd(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"Run every command to its end and read its result before you return.",
		"A command that runs longer than one shell call allows runs in the background, with the shell's own option " +
			"for that, and orreryd waits for it; return only once it has ended and you have read its result.",
		"Start no watcher of a log, such as `tail -f` or a monitor",
		"the turn ends in one structured return",
	} {
		if !strings.Contains(integratorRole, want) {
			t.Errorf("integrator role lacks %q", want)
		}
	}
}

// TestIntegratorRoleMergesCleanOrConflicting asserts that the role text covers a merge git made cleanly as well as one
// that conflicts, and says that orreryd runs no Done gate or capture on the merge.
func TestIntegratorRoleMergesCleanOrConflicting(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"git may have merged the two cleanly, or the merge may conflict",
		"It runs no Done gate and no evidence capture on the merge, so the checks you run are the only ones the " +
			"merged tree gets before it ships.",
		"When the merge conflicts, read every conflict before you edit any.",
		"Look also at what git merged without conflict, which is the whole merge when it is clean.",
		"A clean merge has none.",
	} {
		if !strings.Contains(integratorRole, want) {
			t.Errorf("integrator role lacks %q", want)
		}
	}
	for _, gone := range []string{"runs the epic's Done gates and evidence captures on it", "Previous attempt"} {
		if strings.Contains(integratorRole, gone) {
			t.Errorf("integrator role still says %q", gone)
		}
	}
}

// TestIntegratorRoleRunsTheDoneGatesUnlessASkipIsShown asserts that the role text has the integrator run every Done gate
// on the merged tree by default, skip one only with a reason grounded in what the two sides changed since the merge
// base, never skip a gate declared always, stop on a gate that does not resolve, and run narrower checks of its own only
// beside the gates; read the evidence commands as references; run heavy commands where the repository's own
// instructions say they run without naming any one project's command; list every command it ran and its choice of each
// Done gate; and return done only when all of them passed or failed for a cause it showed the merge did not bring. The
// narrow-checks-as-a-default text it replaces is gone, and the places it names where the sides meet name no one
// repository's clients.
func TestIntegratorRoleRunsTheDoneGatesUnlessASkipIsShown(t *testing.T) {
	t.Parallel()
	if !strings.Contains(IntegratorSchema, "covering gate") {
		t.Error("gate reasons must allow a covering gate on the merged tree")
	}
	for _, want := range []string{
		"by default you run every one of them on the merged tree",
		"Choose the least costly set of gates",
		"Name the covering gate",
		"Matching test names alone",
		"Run both when coverage is uncertain",
		"Read the epic's whole change since the merge base and origin's change since it",
		"`git diff <merge base> HEAD` and `git diff <merge base> MERGE_HEAD` show each side's change",
		"The merge needs checking where the two sides meet",
		"a migration or schema and the code that reads it, generated code and the sources it is made from, each " +
			"client, app or module the repository builds from code either side changed, and the documents that cite " +
			"code either side moved.",
		"such as a gate that checks only one client or module when neither side changed it or anything it is built " +
			"from.",
		"A skip needs a reason grounded in what the two sides changed",
		"When you cannot show that a skip is safe, run the gate",
		"A gate declared always is never skipped.",
		"A gate that does not resolve has no command to run and cannot be skipped, so the merged tree cannot pass it: " +
			"stop and return blocked, with evidence that names it.",
		"You may also run narrower checks of your own where the sides meet",
		"a narrower check never stands in for a gate you skip without a reason of its own",
		"Evidence commands lists each Requirement's evidence command, which you read as a reference for what the " +
			"repository checks and how.",
		"Run heavy commands, such as builds and test suites, as `orrery command run --limit S -- COMMAND ARGS...` from " +
			"the worktree, the command written as it is in a shell there and S its limit in seconds.",
		"`orrery command run` waits for a machine with room, prints the command's output and exits with the command's " +
			"exit status.",
		"Return done only when every command you ran passed on the committed merge, or failed for a cause you " +
			"showed the merge did not bring, as above.",
		"checks: each command you ran on the merged tree, with command and result; a done return lists at least one. " +
			"The Done gates you ran are among them.",
		"gates: one entry for each Done gate, with gate, its name; run, true when you ran it on the merged tree and " +
			"false when you skipped it; and reason",
		"orreryd refuses a done return that leaves out a Done gate or a reviewer Earlier reviews lists, names one " +
			"twice or names one that is not listed, gives an entry no reason, or skips a gate declared always.",
		"The side is merge when the decision is how to resolve the merge itself, such as which side's behavior " +
			"holds. Either way",
		"A check fails for a cause the candidate's side alone holds.",
	} {
		if !strings.Contains(integratorRole, want) {
			t.Errorf("integrator role lacks %q", want)
		}
	}
	for _, gone := range []string{
		"Verification references",
		"not as a list to run",
		"choose the narrowest command that shows the merge holds there",
		"may need no more than a build",
		"the web client",
		"Android",
	} {
		if strings.Contains(integratorRole, gone) {
			t.Errorf("integrator role still says %q", gone)
		}
	}
	for _, command := range []string{"just remote", "just check", "go test", "golangci-lint"} {
		if strings.Contains(integratorRole, command) {
			t.Errorf("integrator role names the project command %q", command)
		}
	}
}

// TestIntegratorRoleDecidesWhetherEachEarlierVerdictStands asserts that the role text has the integrator decide, for
// each release reviewer Earlier reviews lists, whether its verdict on the candidate it last read stands for the merge,
// from origin's change since that candidate and its own changes outside git's merge, with doubt counting against it,
// and give one reviews entry for each listed reviewer.
func TestIntegratorRoleDecidesWhetherEachEarlierVerdictStands(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"Earlier reviews lists each release reviewer's verdict on the candidate it last read, with what its review " +
			"returned, when the release made a candidate from this same release tip before origin's default branch moved past " +
			"it and git merges origin's commit into the tip without conflict",
		"Origin since the reviewed candidates gives origin's change since each such candidate",
		"For each reviewer Earlier reviews lists, decide whether its verdict still stands for the merge you make.",
		"It stands when nothing origin changed since that candidate, and nothing you changed outside git's merge, " +
			"bears on what that reviewer reads and the verdict it gave, as its return shows.",
		"When you cannot tell, its verdict does not stand.",
		"When Earlier reviews says None., every reviewer reviews the new candidate in full.",
		"reviews: one entry for each release reviewer Earlier reviews lists, with reviewer, its name; stands, true " +
			"when its earlier verdict still stands for the merge you made; and reason",
	} {
		if !strings.Contains(integratorRole, want) {
			t.Errorf("integrator role lacks %q", want)
		}
	}
}

// TestIntegratorRoleNamesEveryTookTheSchemaAccepts asserts that the role text names the values of took that
// IntegratorSchema accepts, in the schema's order.
func TestIntegratorRoleNamesEveryTookTheSchemaAccepts(t *testing.T) {
	t.Parallel()
	var schema struct {
		Properties struct {
			Resolutions struct {
				Items struct {
					Properties struct {
						Took struct {
							Enum []string `json:"enum"`
						} `json:"took"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"resolutions"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(IntegratorSchema), &schema); err != nil {
		t.Fatalf("decode IntegratorSchema: %v", err)
	}
	took := schema.Properties.Resolutions.Items.Properties.Took.Enum
	if len(took) == 0 {
		t.Fatal("IntegratorSchema has no took values")
	}
	want := "took, which is " + strings.Join(took[:len(took)-1], ", ") + " or " + took[len(took)-1]
	if !strings.Contains(integratorRole, want) {
		t.Errorf("integrator role lacks %q, the took values IntegratorSchema accepts", want)
	}
}

// TestIntegratorRoleJudgesAFailedCheck asserts that the role text has the integrator find out why a check failed
// before deciding, weighing both ways of being wrong; gather the evidence that answers whose failure it is; let a
// failure the merge did not cause, a flake, the machine or origin's own, leave the merge going on; hold a failure in code
// either side's change reaches, or one it cannot explain, against the merge; and say what it found, so the call can be
// checked. Its list of reasons to stop is examples, not the whole of it. The fixed rules it replaces are gone: a flake
// counted as a failure, and an origin failure shown only by failing the same way again.
func TestIntegratorRoleJudgesAFailedCheck(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"When a check fails, find out why before you decide anything, as an engineer who knows this repository would.",
		"A merge that ships a real break is the worst result.",
		"A merge stopped for a failure the merge did not cause costs the epic a planner turn that finds nothing to " +
			"change, a new merge and every check again.",
		"So the question is whether the merged tree is broken, and if it is, by which side's change.",
		"run the failing test again, alone or a few times, run the same command on origin's commit or on the release tip",
		"a test that ran past a time limit on a busy machine says little about the code",
		"A failure the merge did not cause does not stop the merge: a flaky test that neither side's change reaches, a " +
			"failure of the machine or the network, or a failure origin's default branch already has",
		"A failure in code either side changed, or that either side's change reaches, counts against the merge until " +
			"you show otherwise, and so does a failure you cannot explain.",
		"say in the check's result and in the evidence what failed, what you did to find out why, and what that " +
			"showed, so that someone who has not seen this worktree can check your call.",
		"Stop, and return status blocked, when you cannot finish a merge you can stand behind",
		"They are examples, not the whole of it: stop for any reason of the same weight, and say what it is.",
	} {
		if !strings.Contains(integratorRole, want) {
			t.Errorf("integrator role lacks %q", want)
		}
	}
	for _, gone := range []string{
		"A check that fails and then passes when run again has not passed",
		"where it fails the same way",
		"Stop, and return status blocked, when any of these holds.",
		"failed for a cause origin's side alone holds",
	} {
		if strings.Contains(integratorRole, gone) {
			t.Errorf("integrator role still says %q", gone)
		}
	}
}

// TestTaskIntegratorRoleClashesOnAnyReasonOfTheSameWeight asserts that the task integrator's reasons to return clash
// are examples of a merge it cannot stand behind, not a closed list.
func TestTaskIntegratorRoleClashesOnAnyReasonOfTheSameWeight(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"Return clash when you cannot finish a merge you can stand behind, because finishing it would mean deciding " +
			"what neither the task nor the candidate decided.",
		"They are examples, not the whole of it: return clash for any reason of the same weight, and say what it is.",
		"The two sides decide one behavior differently, and neither the task nor the candidate says which holds.",
	} {
		if !strings.Contains(taskIntegratorRole, want) {
			t.Errorf("task integrator role lacks %q", want)
		}
	}
	if strings.Contains(taskIntegratorRole, "Return clash when any of these holds.") {
		t.Error("task integrator role still gives a closed list of reasons to clash")
	}
}

// TestIntegratorRoleChecksTheCommittedMerge: the release integrator commits the merge before it runs its checks, and
// runs them on the commit, since a check that compares the tree with HEAD, as a check that generated files are committed
// does, reads the release tip on a merge in progress and never passes there. A fix a check calls for amends the merge
// commit, which keeps its parents, so the commit's shape holds.
func TestIntegratorRoleChecksTheCommittedMerge(t *testing.T) {
	t.Parallel()
	commit := strings.Index(integratorRole, "Then commit the merge")
	verify := strings.Index(integratorRole, "Done gates lists the epic's Done gates")
	if commit < 0 || verify < 0 || commit > verify {
		t.Errorf(
			"role text commits at %d and lists the Done gates at %d, want the commit before the checks",
			commit,
			verify,
		)
	}
	for _, want := range []string{
		"The checks run on the committed merge, not on the merge in progress",
		"Then commit, and run the checks you chose on the commit.",
		"passed on the committed merge",
		"goes into the same commit with `git commit --amend`, which keeps its parents and its message",
	} {
		if !strings.Contains(integratorRole, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
	if strings.Contains(integratorRole, "passed on the merged tree") {
		t.Errorf("role text still asks for checks that passed on the uncommitted merged tree")
	}
}
