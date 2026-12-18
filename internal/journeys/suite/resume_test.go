package suite

import (
	"context"
	"errors"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
)

// The R6 disconnected resume. The owner starts one Codex Director session on the worker through Control.Start, and
// its first turn runs there in a fresh thread. The owner's second prompt reaches the same process, which takes it into
// the thread and keeps its turn open. The fixture then kills the session's holder (partitionKillHolder) and attaches
// resumeFiller more user messages to the thread (peer.RecordCodexHistory), so the second prompt's record lies several
// pages deep. The owner's third prompt resumes the session in a new process. The controller carries the unanswered
// second prompt to that launch, and the production driver must read the thread's history through every page, find the
// second prompt already taken and send only the third, under the policy the first process ran with.
//
// Vocabulary. The verdict reads these events and nothing else.
//
//	source    kind      name          phase       meaning
//	owner     Protocol  start         end         Control.Start answered; Host the worker, Outcome ok
//	peer      Process   model         start       a model process launched (instrument); Role director for the session
//	peer      Barrier   resume-turn   end         a director turn reached its backend: Attempt its process, Data the JSON
//	                                              of resumeTurn
//	peer      Protocol  history-page  end         one thread/items/list page the Codex peer answered: Attempt its process,
//	                                              Data the JSON of resumePage
//	fleet     Recovery  kill-holder   start, end  the holder loss: before the call, and once the holder has exited
//	observer  Command   history       end         the filler attached to the thread; Data the JSON of resumeHistory
//	owner     Protocol  send          end         Inbox.Send answered; Data the prompt's ordinal, Outcome ok
//	owner     Protocol  prompt        end         one prompt item of a single conversation read from 0; Data its text
//	owner     Protocol  reply         end         one reply item of that read; Data its text
//	owner     Protocol  state         end         the session's state in that read
//
// The verdict, by event position in the recorder's order. The first and second director processes are those of the
// first and second director model starts.
//
//	started               exactly one owner start, Outcome ok, Host the worker
//	accepted-before-loss  a kill-holder start, and before it a turn 2 in the first director process
//	holder-lost           fleet Recovery events exactly kill-holder start then end, Host the worker; exactly one send of
//	                      2 and one of 3, both Outcome ok; send 2 before the kill start; exactly one history event, after
//	                      the kill end; send 3 after it
//	paged                 a second director process; at least resumePages history pages, every one in that process, on
//	                      the history's thread, after its start and before its first turn; the first with no cursor, each
//	                      later one at the cursor the page before named next, and only the last naming none; their items
//	                      add up to the history's items and the resumeTaken items the first process recorded
//	no-duplicate          turn ordinals exactly 1, 2, 3
//	resumed               exactly two director processes, the second started after the kill end; every turn in one of
//	                      them and on the history's thread; the first's turns not resumed, the second's resumed, and at
//	                      least one in the second
//	resumed-policy        every turn of the second process has the model and the effective policy, apart from Resumed, of
//	                      the first turn of the first
//	conversation          prompt texts exactly the first, second and third prompts; reply texts exactly turn 1 then turn 3
//	settled               exactly one state, Outcome done
const (
	resumeName   = "routing-resume"
	resumeWorker = "worker-a"
	resumeFirst  = "Answer the resume journey's first prompt."
	resumeSecond = "Take the resume journey's second prompt and keep its turn open."
	resumeThird  = "Answer the resume journey's third prompt."
	// resumeFiller is how many user messages the fixture attaches to the thread after the holder is lost.
	resumeFiller = 70
	// resumeTaken is how many items the first process records: turn 1's prompt and answer, and turn 2's prompt.
	resumeTaken = 3
	// resumePages is the fewest history pages that count as several.
	resumePages = 3
)

// Event labels of the vocabulary above. The fleet events use partitionSource.
const (
	resumeTurnEvent    = "resume-turn"
	resumePageEvent    = "history-page"
	resumeHistoryEvent = "history"
	resumeKill         = "kill-holder"
	resumeSendEvent    = "send"
	resumePromptEvent  = "prompt"
	resumeReplyEvent   = "reply"
	resumeStateEvent   = "state"
	// resumeSettled is the state a headless session records once its turn has ended.
	resumeSettled = "done"
)

// resumeTurn is one director turn as its backend received it: the ordinal of its prompt, the thread it ran in, and the
// model and effective policy its launch reported.
type resumeTurn struct {
	Ordinal, Thread, Model string
	Policy                 peer.Policy
}

// resumePage is one thread/items/list page the Codex peer answered: the thread, the cursor it was asked at (nil for the
// newest page), how many items it served and the cursor it named next (nil for the oldest page).
type resumePage struct {
	Thread       string
	Cursor, Next *string
	Items        int
}

// resumeHistory is the filler the fixture attached: the thread and how many items.
type resumeHistory struct {
	Thread string
	Items  int
}

// errResumeUnbuilt fails the stub stages, so a selected run reports the case as not built rather than passing.
var errResumeUnbuilt = errors.New("resume: the journey is not built yet")

// resumeReplyText is the reply to the turn of the prompt with ordinal.
func resumeReplyText(ordinal string) string {
	return "resume turn " + ordinal
}

func resumeRequired() []string {
	return []string{
		"started", "accepted-before-loss", "holder-lost", "paged", "no-duplicate", "resumed", "resumed-policy",
		"conversation", "settled",
	}
}

func resumeCase() journeys.Scenario {
	rt := new(runtime)
	return journeys.Scenario{
		Name: resumeName, Sad: true, Groups: []string{"routing"}, Required: resumeRequired(),
		Setup:   func(context.Context, journeys.Recorder) error { return errResumeUnbuilt },
		Actor:   func(context.Context, journeys.Recorder) error { return errResumeUnbuilt },
		Verdict: resumeChecks,
		Cleanup: rt.close,
	}
}

// resumeChecks judges the case from the vocabulary above. It is a stub that reports no check, so journeys.Verify
// rejects every trace until the verdict is built.
func resumeChecks([]journeys.Event) []journeys.Check {
	return nil
}
