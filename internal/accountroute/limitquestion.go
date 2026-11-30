package accountroute

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/joshsymonds/orrery/internal/ledger"
)

// WaitChoice is the choice a standing answer stores to keep an account's requests on it until its limit lifts. An
// answer names no account for it.
const WaitChoice = "wait"

// answerPrefix starts the reason a request that runs on an answer's account records.
const answerPrefix = "answer "

var (
	// ErrQuestionWithdrawn is what CheckAnswer returns for a question that is not open: its limit has lifted or moved
	// to another reset, its group has headroom again, an answer covers it, or no conversation of the host resolves to
	// its account. The error's text names which.
	ErrQuestionWithdrawn = errors.New("limit question withdrawn")

	// ErrChoiceNotOffered is what CheckAnswer returns for a choice the open question does not offer.
	ErrChoiceNotOffered = errors.New("choice not offered")
)

// Member is what a limit question knows of one stored account: its name, whether it is a billed account, and the group it
// is in, which is empty for an account in none.
type Member struct {
	Name   string
	Billed bool
	Group  string
}

// Answer is a standing answer to the limit question of one account at one reset. Choice is an account id, or WaitChoice.
type Answer struct {
	Account string
	Reset   int64
	Claim   string
	Choice  string
}

// LimitState is what the limit questions are judged from, read at one moment: the accounts, the pins and the default
// account, the directory of each conversation the serving host holds, the usage limit readings, the standing answers, and
// now in unix seconds.
type LimitState struct {
	Members       map[string]Member
	Pins          []Pin
	Default       string
	Conversations []string
	Readings      []ledger.Reading
	Answers       []Answer
	Now           int64
}

// Choice is one answer an open question offers. An account choice names the account the limited account's requests may run
// on, and is Billed when that account is billed. The wait choice has Wait set and names no account.
type Choice struct {
	Account string
	Name    string
	Billed  bool
	Wait    bool
}

// Question is the owner's question about the limit of a subscription account that the host's conversations run on: no
// other account in its group has headroom on the claim, or it has no group. Until is the limit's reset in unix seconds.
type Question struct {
	Account string
	Name    string
	Claim   string
	Until   int64
	Choices []Choice
}

// Key returns the question's notice key: its account's id, then the limit it is asked about, <claim>@<reset>.
func (q Question) Key() string {
	return QuestionKey(q.Account, q.Claim, q.Until)
}

// QuestionKey returns the key of the question about the account's limit on claim at until: <account id>@<claim>@<reset>.
func QuestionKey(account, claim string, until int64) string {
	return account + "@" + claim + "@" + strconv.FormatInt(until, 10)
}

// Questions returns the open limit questions, one for each subscription account a conversation of the host resolves to
// that is limited now, that no standing answer covers, and that failover has no target for. They are sorted by account id.
func Questions(state LimitState) []Question {
	var questions []Question
	for _, account := range resolvedAccounts(state) {
		if question, reason := judge(state, account); reason == "" {
			questions = append(questions, question)
		}
	}
	return questions
}

// CheckAnswer returns the open question about the account's limit at until, when choice is one it offers: an account the
// limited account's requests may run on, or WaitChoice. Otherwise it returns an error that matches ErrQuestionWithdrawn,
// naming why the question is not open, or ErrChoiceNotOffered.
func CheckAnswer(state LimitState, account string, until int64, choice string) (Question, error) {
	if !slices.Contains(resolvedAccounts(state), account) {
		return Question{}, fmt.Errorf("%w: no conversation of this host runs on it", ErrQuestionWithdrawn)
	}
	question, reason := judge(state, account)
	if reason == "" && question.Until != until {
		reason = reasonLimitMoved
	}
	if reason != "" {
		return Question{}, fmt.Errorf("%w: %s", ErrQuestionWithdrawn, reason)
	}
	for _, offered := range question.Choices {
		if (choice == WaitChoice && offered.Wait) || (choice != WaitChoice && offered.Account == choice) {
			return question, nil
		}
	}

	return Question{}, fmt.Errorf("%w: the question does not offer that choice", ErrChoiceNotOffered)
}

// The reasons a question is withdrawn, as CheckAnswer's error names them.
const (
	reasonLimitLifted   = "its limit has lifted"
	reasonLimitMoved    = "its limit has lifted or moved to another reset"
	reasonAnswered      = "it was answered already"
	reasonGroupHeadroom = "its group has headroom again, so failover takes its requests"
)

// judge returns the question about account's limit now, or the reason it is not open. It is judged on the limit that
// limits the account now, so a limit that has lifted, or an answer to it, withdraws the question.
func judge(state LimitState, account string) (Question, string) {
	limit, limited := Limited(state.Readings, account, state.Now)
	if !limited {
		return Question{}, reasonLimitLifted
	}
	if _, answered := answerOf(state.Answers, account, limit.Until); answered {
		return Question{}, reasonAnswered
	}
	if _, ok := Choose(failoverRouting(state.Members), state.Readings, account, state.Now); ok {
		return Question{}, reasonGroupHeadroom
	}
	member := state.Members[account]

	return Question{
		Account: account,
		Name:    member.Name,
		Claim:   limit.Claim,
		Until:   limit.Until,
		Choices: choicesOf(state, account, limit),
	}, ""
}

// choicesOf returns the choices of the question about account's limit: each other account that failover may not take on its
// own, and waiting. Those are a billed account, an account of another group or of none that has headroom on the claim, and
// never an account of the same group, which failover takes. Accounts are in id order, and waiting is last.
func choicesOf(state LimitState, account string, limit Limit) []Choice {
	source := state.Members[account]
	var choices []Choice
	for _, id := range slices.Sorted(maps.Keys(state.Members)) {
		member := state.Members[id]
		if id == account {
			continue
		}
		if !member.Billed {
			if source.Group != "" && member.Group == source.Group {
				continue
			}
			if !hasHeadroom(state.Readings, id, limit.Claim, state.Now) {
				continue
			}
		}
		choices = append(choices, Choice{Account: id, Name: member.Name, Billed: member.Billed})
	}

	return append(choices, Choice{Wait: true})
}

// resolvedAccounts returns the sorted ids of the subscription accounts the conversations of the host run on: the account each
// conversation's directory resolves to, when it is a stored subscription account.
func resolvedAccounts(state LimitState) []string {
	seen := make(map[string]bool)
	for _, dir := range state.Conversations {
		account := Resolve(state.Pins, state.Default, filepath.Clean(dir)).Account
		member, ok := state.Members[account]
		if account == "" || !ok || member.Billed {
			continue
		}
		seen[account] = true
	}

	return slices.Sorted(maps.Keys(seen))
}

// failoverRouting returns what failover knows of each account in members.
func failoverRouting(members map[string]Member) map[string]Account {
	accounts := make(map[string]Account, len(members))
	for id, member := range members {
		accounts[id] = Account{Subscription: !member.Billed, Group: member.Group}
	}

	return accounts
}

// hasHeadroom reports whether account has headroom on claim at now: its current reading of the claim exists and is not
// rejected. A reading is current when it is not dropped and its reset, if it names one, is ahead of now.
func hasHeadroom(readings []ledger.Reading, account, claim string, now int64) bool {
	reading, ok := readingOf(readings, account, claim)
	if !ok || reading.Dropped || reading.Status == statusRejected {
		return false
	}

	return reading.Reset == nil || *reading.Reset > now
}

// answerOf returns the standing answer to account's limit at reset, and whether one is stored.
func answerOf(answers []Answer, account string, reset int64) (Answer, bool) {
	for _, answer := range answers {
		if answer.Account == account && answer.Reset == reset {
			return answer, true
		}
	}

	return Answer{}, false
}

// Answered returns the standing answer that covers account's limit now, with the limit, when account is limited now and an
// answer is stored for that limit's reset. It reports false otherwise.
func Answered(readings []ledger.Reading, answers []Answer, account string, now int64) (Answer, Limit, bool) {
	limit, limited := Limited(readings, account, now)
	if !limited {
		return Answer{}, Limit{}, false
	}
	answer, ok := answerOf(answers, account, limit.Until)

	return answer, limit, ok
}

// AnswerReason is the reason a request that runs on an answer's account records: answer <claim> until <reset>, where the
// reset is in unix seconds.
func AnswerReason(claim string, until int64) string {
	return answerPrefix + claim + untilSeparator + strconv.FormatInt(until, 10)
}
