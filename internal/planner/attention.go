package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// EpicSource is the source kind of an epic notice. Its data is the epicNotice JSON that Notify stored.
const EpicSource = "epic"

// turnSucceeded is the state of a turn that returned its plan.
const turnSucceeded = "succeeded"

// attentionNeed is what an epic needs from its owner. Its name is part of the id of the notice the need routes, and
// stored ids outlive the process, so a name does not change.
type attentionNeed string

const (
	needNone      attentionNeed = "none"
	needPark      attentionNeed = "park"
	needLimit     attentionNeed = "limit"
	needQuestions attentionNeed = "questions"
	needTell      attentionNeed = "tell"
	needStuck     attentionNeed = "stuck"
)

// The blocks an epic notice opens on, as the desk and push name them.
const (
	blockQuestion    = "question"
	blockReleaseStep = "release_step"
	blockReport      = "report"
)

// epicBlock is the block an epic notice opens on: its name, and the ref that names its target, a question id Q<n> or a
// release step position. Both are empty when the notice opens on none.
type epicBlock struct {
	name, ref string
}

// epicNotice is the Source data of an epic notice: the id of its cause, the epic, its title, the body the owner reads,
// the block it opens on, and whether it is a park notice, whose desk notice is titled by the epic's title rather than
// its id. A row stored before the block was kept reads no block, and one stored before the park flag reads no park.
type epicNotice struct {
	ID       string `json:"id"`
	Epic     string `json:"epic"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Block    string `json:"block,omitempty"`
	BlockRef string `json:"blockRef,omitempty"`
	Park     bool   `json:"park,omitempty"`
	// Session, when not empty, keys the notice by that session in place of the epic: the stuck limit of a step held
	// under no epic, which is the step's own notice.
	Session string `json:"session,omitempty"`
}

// parkedPrefix heads the reason line of a park's notice body.
const parkedPrefix = "parked: "

// defaultTick is how often a Runner passes when its Config names no positive tick.
const defaultTick = 5 * time.Second

// AttentionStore is the store an Attention reads what each epic needs through, the notice rows it has stored, and
// marks its turns, tells and escalations told in. *store.Store satisfies it.
type AttentionStore interface {
	Attention(ctx context.Context) ([]store.EpicAttention, error)
	Notices(ctx context.Context) ([]store.NoticeRow, error)
	MarkTold(ctx context.Context, epic string, seq int64) error
	MarkTellTold(ctx context.Context, epic string, seq int64) error
	MarkEscalationTold(ctx context.Context, epic string, question int64) error
	MarkDueResumeTold(ctx context.Context, id string) error
	StuckStepLimits(ctx context.Context) ([]store.DueResume, error)
}

// Router routes notices to the owner. *route.Router satisfies it.
type Router interface {
	Notify(ctx context.Context, n route.Notice)
	Seen(ctx context.Context, key notice.Key, seen int64)
}

// AttentionConfig configures an Attention. A Tick that is not positive means five seconds, and a nil Now means
// time.Now. A nil Logger discards. Ticks, when not nil, is where Run takes its ticks in place of a ticker every Tick.
type AttentionConfig struct {
	Store  AttentionStore
	Router Router
	Tick   time.Duration
	Ticks  <-chan time.Time
	Now    func() time.Time
	Logger *slog.Logger
}

// Attention tells the owner, once per turn, when an epic needs them, and clears the notice of an epic that no longer
// does.
type Attention struct {
	store  AttentionStore
	router Router
	tick   time.Duration
	ticks  <-chan time.Time
	now    func() time.Time
	logger *slog.Logger
}

// NewAttention returns an Attention for cfg.
func NewAttention(cfg AttentionConfig) *Attention {
	attention := &Attention{
		store: cfg.Store, router: cfg.Router, tick: cfg.Tick, ticks: cfg.Ticks, now: cfg.Now, logger: cfg.Logger,
	}
	if attention.tick <= 0 {
		attention.tick = defaultTick
	}
	if attention.now == nil {
		attention.now = time.Now
	}
	if attention.logger == nil {
		attention.logger = slog.New(slog.DiscardHandler)
	}
	return attention
}

// Run passes at once, then once per tick, until ctx ends.
func (a *Attention) Run(ctx context.Context) {
	ticks := a.ticks
	if ticks == nil {
		ticker := time.NewTicker(a.tick)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		a.pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

// Pass attends to each epic once, as Run does on each tick.
func (a *Attention) Pass(ctx context.Context) {
	a.pass(ctx)
}

// pass attends to each epic that has a turn. It reads the ids of the epic notices stored before it routes anything, so
// a notice routed before a restart is not routed again.
func (a *Attention) pass(ctx context.Context) {
	entries, err := a.store.Attention(ctx)
	if err != nil {
		a.logger.ErrorContext(ctx, "list attention", "err", err)
		return
	}
	stored, sessions, err := a.storedIDs(ctx)
	if err != nil {
		a.logger.ErrorContext(ctx, "read stored notices", "err", err)
		return
	}
	now := a.now()
	for _, entry := range entries {
		a.attend(ctx, entry, now, stored)
	}
	a.stuckSteps(ctx, now, stored, sessions)
}

// stuckSteps routes the notice of each stuck due row of a step held under no epic that is not told, which no epic's
// attention reads, as the step's own notice keyed by its session, and marks it told (see stuckLimit). A step whose
// stuck notice is stored and that holds no stuck row any more, since its limit cleared or it was resumed, has the notice
// seen, so it ends. sessions holds the steps whose stuck notice is stored. A failed read is logged.
func (a *Attention) stuckSteps(ctx context.Context, now time.Time, stored map[string]bool, sessions map[string]bool) {
	rows, err := a.store.StuckStepLimits(ctx)
	if err != nil {
		a.logger.ErrorContext(ctx, "list stuck limits of steps with no epic", "err", err)
		return
	}
	held := make(map[string]bool, len(rows))
	for _, row := range rows {
		held[row.Target] = true
		if row.Told {
			continue
		}
		id := stuckLimitNoticeID("step "+row.Target, row.ID)
		if !stored[id] {
			stuck := epicNotice{
				ID: id, Title: "step " + row.Target, Body: stuckLimitBody("", row), Session: row.Target,
			}
			incoming := attentionNotice(stuck)
			incoming.Told = &store.ToldMark{Due: row.ID}
			data, marshalErr := json.Marshal(stuck)
			if marshalErr != nil {
				a.logger.ErrorContext(ctx, "marshal step notice", "step", row.Target, "err", marshalErr)
			} else {
				incoming.Source = route.Source{Kind: EpicSource, Data: data}
			}
			a.router.Notify(ctx, incoming)
		}
		if err = a.store.MarkDueResumeTold(ctx, row.ID); err != nil {
			a.logger.ErrorContext(ctx, "mark stuck limit told", "step", row.Target, "row", row.ID, "err", err)
		}
	}
	for step := range sessions {
		if !held[step] {
			a.router.Seen(ctx, notice.Key{Session: step}, now.Unix())
		}
	}
}

// storedIDs returns the ids of the epic notices whose rows are stored now, and the sessions those keyed by a session
// name, the steps whose stuck limit notice is stored. A row whose data does not decode is logged and skipped, as the
// Router does not restore it either.
func (a *Attention) storedIDs(ctx context.Context) (map[string]bool, map[string]bool, error) {
	rows, err := a.store.Notices(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list notices: %w", err)
	}
	ids := make(map[string]bool)
	sessions := make(map[string]bool)
	for _, row := range rows {
		if row.SourceKind != EpicSource {
			continue
		}
		var stored epicNotice
		if err = json.Unmarshal(row.Source, &stored); err != nil {
			a.logger.ErrorContext(ctx, "read epic notice row", "row", row.ID, "err", err)
			continue
		}
		ids[stored.ID] = true
		if stored.Session != "" {
			sessions[stored.Session] = true
		}
	}
	return ids, sessions, nil
}

// attend passes over one epic. An epic that needs nothing has its notice cleared. Each untold tell is then routed as
// the epic's notice, unless its audience keeps it from the owner (see store.TellAudience.OwnerTold) or it is a question
// tell the epic keeps to its steerer (see steererQuestionTell), and marked told. Each open question that is escalated
// and not yet told is routed as its escalation notice and marked told (see escalate), whether or not the epic is heard.
// Last, the latest turn, when it has ended and is not told, tells the owner once, if the need is one the owner must
// answer (see tellsOwner), and is marked told. Each notice routed here carries the mark of its turn, tell or
// escalation, which its row's write applies. stored holds the ids of the epic notices stored at the start of the pass,
// and a notice whose id is there is not routed again.
func (a *Attention) attend(ctx context.Context, entry store.EpicAttention, now time.Time, stored map[string]bool) {
	need := needOf(entry)
	if need == needNone {
		a.router.Seen(ctx, notice.Key{Epic: entry.Epic}, now.Unix())
	}
	for _, tell := range entry.Tells {
		a.tell(ctx, entry, tell, stored)
	}
	for _, question := range entry.Open {
		if question.Escalated.IsZero() || question.EscalationTold {
			continue
		}
		a.escalate(ctx, entry, question, stored)
	}
	for _, row := range entry.Stuck {
		if !row.Told {
			a.stuckLimit(ctx, entry, row, stored)
		}
	}
	if entry.Latest.Seq == 0 || entry.Latest.Told {
		return
	}
	if tellsOwner(need, entry) {
		id := turnNoticeID(entry.Epic, entry.Latest.Seq, need)
		if !stored[id] {
			a.notify(
				ctx, entry, id, bodyOf(need, entry), turnBlockOf(need, entry), need == needPark,
				store.ToldMark{Epic: entry.Epic, Seq: entry.Latest.Seq},
			)
		}
	}
	if err := a.store.MarkTold(ctx, entry.Epic, entry.Latest.Seq); err != nil {
		a.logger.ErrorContext(ctx, "mark turn told", "epic", entry.Epic, "turn", entry.Latest.Seq, "err", err)
	}
}

// tell routes tell of entry as the epic's notice, with the tell's text, unless a stored notice carries its id, and
// marks it told. A tell whose audience keeps it from the owner is only marked told and stays in the epic's tells: a
// tell for no one, a ref move that carries no park question, and a tell for the steerer, such as a failed planner turn,
// while a steering session hears the epic (see store.TellAudience.OwnerTold). A question tell the epic keeps to its
// steerer is routed to no surface either, and is marked told (see steererQuestionTell). The notice's row marks the tell
// told in the write that stores it, so a restart after the route finds the tell told whether or not the row is still
// stored. The mark after the route covers a tell whose row write failed, and a tell whose mark fails is routed again on
// the next pass only when its notice is not stored.
func (a *Attention) tell(ctx context.Context, entry store.EpicAttention, tell store.EpicTell, stored map[string]bool) {
	if tell.Audience.OwnerTold(entry.Heard) && !steererQuestionTell(entry, tell) {
		id := tellNoticeID(entry.Epic, tell.Seq)
		if !stored[id] {
			a.notify(
				ctx, entry, id, tellBody(tell), tellBlockOf(entry, tell), parkTell(tell),
				store.ToldMark{Epic: entry.Epic, Seq: tell.Seq, Tell: true},
			)
		}
	}
	if err := a.store.MarkTellTold(ctx, entry.Epic, tell.Seq); err != nil {
		a.logger.ErrorContext(ctx, "mark tell told", "epic", entry.Epic, "tell", tell.Seq, "err", err)
	}
}

// escalate routes the escalation of question, an open question of entry that is escalated and not yet told, as the
// epic's notice, unless a stored notice carries its id, and marks the escalation told. The notice opens on the
// question's block. Its row marks the escalation told in the write that stores it, and the mark after the route covers
// an escalation whose row write failed, as tell does for a tell.
func (a *Attention) escalate(
	ctx context.Context, entry store.EpicAttention, question store.EpicQuestion, stored map[string]bool,
) {
	id := escalationNoticeID(entry.Epic, question.Seq)
	if !stored[id] {
		a.notify(
			ctx, entry, id, escalationBody(question), questionBlock(question.Seq), false,
			store.ToldMark{Epic: entry.Epic, Seq: question.Seq, Escalation: true},
		)
	}
	if err := a.store.MarkEscalationTold(ctx, entry.Epic, question.Seq); err != nil {
		a.logger.ErrorContext(ctx, "mark escalation told", "epic", entry.Epic, "question", question.Seq, "err", err)
	}
}

// stuckLimit routes the notice of row, a stuck due row of entry that is not told: a usage limit with no known reset
// that its resume met again with no reading showing its account usable, so waiting does not clear it and the owner is
// told, once. The due pass goes on trying it after its backoff. The notice is routed unless a stored notice carries its
// id, and the row is marked told after the route; a failed mark is logged, and the stored notice keeps the next pass
// from routing it again.
func (a *Attention) stuckLimit(
	ctx context.Context,
	entry store.EpicAttention,
	row store.DueResume,
	stored map[string]bool,
) {
	id := stuckLimitNoticeID(entry.Epic, row.ID)
	if !stored[id] {
		a.notify(ctx, entry, id, stuckLimitBody(entry.Epic, row), epicBlock{}, false,
			store.ToldMark{Epic: entry.Epic, Due: row.ID})
	}
	if err := a.store.MarkDueResumeTold(ctx, row.ID); err != nil {
		a.logger.ErrorContext(ctx, "mark stuck limit told", "epic", entry.Epic, "row", row.ID, "err", err)
	}
}

// stuckOnSecond is the chain length of the first probe row that can be stuck, the row after one blind resume, which its
// notice names as its last resume; a longer chain names how many blind resumes came before it.
const stuckOnSecond = 2

// stuckLimitNoticeID is the id of the notice of the stuck due row row of epic.
func stuckLimitNoticeID(epic, row string) string {
	return fmt.Sprintf("%s:stuck-limit:%s", epic, row)
}

// stuckLimitBody returns the body of the notice of row, a stuck due row of epic: the account its limit holds, that the
// limit has no known reset and came back on each resume with no reading showing the account usable, what it holds,
// and the command that resumes it.
func stuckLimitBody(epic string, row store.DueResume) string {
	account := row.Account
	if account == "" {
		account = "an unknown account"
	}
	held := fmt.Sprintf("the epic's planner is paused; orrery change resume %s resumes it", epic)
	if row.Kind == "step" {
		held = fmt.Sprintf("step %s is held; step_resume with {\"id\":\"%s\"} resumes it, as the MCP tool or as "+
			"orrery tool step_resume with that JSON on stdin", row.Target, row.Target)
	}
	resumes := "its last resume"
	if row.Chain > stuckOnSecond {
		resumes = fmt.Sprintf("each of its last %d resumes", row.Chain-1)
	}
	return fmt.Sprintf("usage limit on %s with no known reset: %s met it again with no reading showing the account "+
		"usable, so waiting does not clear it; %s once the account is usable", account, resumes, held)
}

// turnNoticeID is the id of the notice that need of epic's turn seq routes. It names the turn and the need, so a later
// turn, or a different need of the same turn, has its own notice.
func turnNoticeID(epic string, seq int64, need attentionNeed) string {
	return fmt.Sprintf("%s:turn:%d:%s", epic, seq, need)
}

// tellNoticeID is the id of the notice of epic's tell seq.
func tellNoticeID(epic string, seq int64) string {
	return fmt.Sprintf("%s:tell:%d", epic, seq)
}

// escalationNoticeID is the id of the notice of the escalation of epic's question seq.
func escalationNoticeID(epic string, seq int64) string {
	return fmt.Sprintf("%s:escalation:%d", epic, seq)
}

// notify routes a notice of body for entry that opens on block, keyed by its epic, with id in its source data. park says
// whether it is a park notice. Its rows mark told.
func (a *Attention) notify(
	ctx context.Context, entry store.EpicAttention, id, body string, block epicBlock, park bool, told store.ToldMark,
) {
	stored := epicNotice{
		ID: id, Epic: entry.Epic, Title: entry.Title, Body: body, Block: block.name, BlockRef: block.ref, Park: park,
	}
	incoming := attentionNotice(stored)
	incoming.Told = &told
	data, err := json.Marshal(stored)
	if err != nil {
		a.logger.ErrorContext(ctx, "marshal epic notice", "epic", entry.Epic, "err", err)
	} else {
		incoming.Source = route.Source{Kind: EpicSource, Data: data}
	}
	a.router.Notify(ctx, incoming)
}

// RestoreNotice rebuilds the notice an epic notice stored, from its Source data. It is the route.Rebuild for
// EpicSource, and it returns the notice Notify builds for the same epic. It ignores at, the row's recorded time: an
// epic notice never ends by it.
func RestoreNotice(_ context.Context, data []byte, _ int64) (route.Notice, error) {
	var stored epicNotice
	if err := json.Unmarshal(data, &stored); err != nil {
		return route.Notice{}, fmt.Errorf("%s notice: %w", EpicSource, err)
	}
	return attentionNotice(stored), nil
}

// attentionNotice is the waiting notice of stored, keyed by its epic, or by its session when it names one, with the desk
// notice and push that show its body and the block it opens on. A park notice's desk notice is titled by the epic's
// title, a session's by its title, and any other by its id. Its alert id is the stored notice's id. Notify and
// RestoreNotice both build it.
func attentionNotice(stored epicNotice) route.Notice {
	deskTitle := stored.Epic
	key := notice.Key{Epic: stored.Epic}
	if stored.Park {
		deskTitle = stored.Title
	}
	if stored.Session != "" {
		deskTitle, key = stored.Title, notice.Key{Session: stored.Session}
	}
	return route.Notice{
		Key:     key,
		State:   string(protocol.StateWaiting),
		AlertID: stored.ID,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskstream.Notice{
				State: string(protocol.StateWaiting), Title: deskTitle, Body: stored.Body,
				Block: stored.Block, BlockRef: stored.BlockRef,
			}, nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{
				Project: stored.Title, State: protocol.StateWaiting, Summary: stored.Body,
				Block: stored.Block, BlockRef: stored.BlockRef,
			}, nil
		},
	}
}

// needOf returns what entry needs from its owner: a park that waits on the owner first (see ownerParked), then a usage
// limit that freed the epic, then open questions that wait on the owner (see ownerQuestion), then a latest tell that is
// newer than the latest ended turn, or than any turn when none has ended, then a stuck limit of the epic or of one of
// its steps that is still due, which its own notice tells (see stuckLimit), so the epic's notice is not seen while it
// holds. A park or question its steerer holds is no need of the owner's.
func needOf(entry store.EpicAttention) attentionNeed {
	switch {
	case ownerParked(entry):
		return needPark
	case entry.Paused && entry.Latest.State == turnFree && entry.Latest.Limited:
		return needLimit
	case slices.ContainsFunc(entry.Open, func(question store.EpicQuestion) bool { return ownerQuestion(entry, question) }):
		return needQuestions
	case !entry.LatestTell.IsZero() && (entry.Latest.Seq == 0 || entry.LatestTell.After(entry.Latest.Ended)):
		return needTell
	case len(entry.Stuck) > 0:
		return needStuck
	default:
		return needNone
	}
}

// tellsOwner reports whether the latest turn of entry, whose need is need, gets a notice. A park that waits on the owner
// always does. A limit does only when nothing will resume it: no due row of the epic is still due, since a due row
// resumes the epic at its reset or, for a limit with no known reset, once a limit reading shows the account usable or
// its backoff has passed. Open questions do when the turn succeeded, asked some, and its epic is not heard: a heard
// epic's steerer hears its questions, so the turn gets no notice for them.
func tellsOwner(need attentionNeed, entry store.EpicAttention) bool {
	switch need {
	case needPark:
		return true
	case needLimit:
		return !entry.Resumes
	case needQuestions:
		return !entry.Heard && entry.Latest.State == turnSucceeded && entry.LatestAsked > 0
	default:
		return false
	}
}

// bodyOf returns the body of the notice of need for entry: the park body of its open park question, the limit's reset
// time or that it names none, with the command that resumes an epic nothing else resumes, or each open question with
// its advice.
func bodyOf(need attentionNeed, entry store.EpicAttention) string {
	switch need {
	case needPark:
		return parkBody(entry.Parked, openParkQuestion(entry))
	case needLimit:
		if entry.Latest.Resets.IsZero() {
			return "usage limit, reset time unknown, and nothing resumes the epic: orrery change resume resumes it"
		}
		return "usage limit, resets " + entry.Latest.Resets.UTC().Format(time.RFC3339) +
			", and nothing resumes the epic: orrery change resume resumes it"
	default:
		lines := make([]string, 0, len(entry.Open))
		for _, question := range entry.Open {
			lines = append(lines, noticeHead(question))
			lines = append(lines, adviceLines(question)...)
		}
		return strings.Join(lines, "\n")
	}
}

// parkBody returns the body of a park with reason, given its park question, which is nil for a park with none. A
// question that declares a choice leads the body with its advice head and advice lines, then the reason. A final park's
// question declares no choice, so the reason leads and the advice follows. A park with no question is its reason alone.
func parkBody(reason string, question *store.EpicQuestion) string {
	reasonLine := parkedPrefix + reason
	if question == nil {
		return reasonLine
	}
	advice := append([]string{adviceHead(*question)}, adviceLines(*question)...)
	if len(question.Choices) == 0 {
		return strings.Join(append([]string{reasonLine}, advice...), "\n")
	}
	return strings.Join(append(advice, reasonLine), "\n")
}

// parkTell reports whether tell belongs to a park question, as a park writes its reason as a tell with that question.
func parkTell(tell store.EpicTell) bool {
	return tell.Question != nil && tell.Question.Label == store.ParkLabel
}

// steererQuestionTell reports whether tell is a question tell that entry keeps to its steerer: a tell of a question,
// park questions included, that the steerer holds (see ownerQuestion). Its steerer hears of the question, so the owner
// is not notified of it. An escalated question's tell is notified as its escalation is.
func steererQuestionTell(entry store.EpicAttention, tell store.EpicTell) bool {
	return tell.Question != nil && !ownerQuestion(entry, *tell.Question)
}

// ownerParked reports whether entry's park waits on the owner: entry is parked with a park question (store.EpicAttention
// reads a planner park as no park), and its open park question waits on the owner (ownerQuestion). A park with no open
// park question waits on the owner too, since its steerer has no question to answer or escalate.
func ownerParked(entry store.EpicAttention) bool {
	if entry.Parked == "" {
		return false
	}
	question := openParkQuestion(entry)
	return question == nil || ownerQuestion(entry, *question)
}

// ownerQuestion reports whether question, open on entry, waits on the owner rather than on entry's steerer: it is
// escalated, or no steering session hears entry (see store.SteererHolds).
func ownerQuestion(entry store.EpicAttention, question store.EpicQuestion) bool {
	return !store.SteererHolds(entry.Heard, !question.Escalated.IsZero())
}

// escalationBody returns the body of the notice of the escalation of question: the maker's phrase and the escalation's
// reason, then the question's head and advice lines.
func escalationBody(question store.EpicQuestion) string {
	lines := make([]string, 0, 2+len(question.Choices)+2)
	lines = append(lines,
		fmt.Sprintf("escalated by %s: %s", question.EscalationMaker.Phrase(), question.EscalationReason),
		noticeHead(question),
	)
	return strings.Join(append(lines, adviceLines(question)...), "\n")
}

// openParkQuestion returns the open park question of entry, or nil when it has none.
func openParkQuestion(entry store.EpicAttention) *store.EpicQuestion {
	for i := range entry.Open {
		if entry.Open[i].Label == store.ParkLabel {
			return &entry.Open[i]
		}
	}
	return nil
}

// tellBody returns the body of the notice of tell. A park's tell has the body of its park. Any other tell's body is its
// text, and when it belongs to a question, the question's advice head and advice lines after the text.
func tellBody(tell store.EpicTell) string {
	switch {
	case tell.Question == nil:
		return tell.Text
	case parkTell(tell):
		return parkBody(tell.Text, tell.Question)
	}
	advice := adviceLines(*tell.Question)
	lines := make([]string, 0, len(advice)+2)
	lines = append(lines, tell.Text, adviceHead(*tell.Question))
	return strings.Join(append(lines, advice...), "\n")
}

// turnBlockOf returns the block the notice of need for the latest turn of entry opens on: the first open question for
// open questions, the park question for a park when it has one, and none for a limit.
func turnBlockOf(need attentionNeed, entry store.EpicAttention) epicBlock {
	switch need {
	case needQuestions:
		return questionBlock(entry.Open[0].Seq)
	case needPark:
		if question := openParkQuestion(entry); question != nil {
			return questionBlock(question.Seq)
		}
		return epicBlock{}
	case needNone, needLimit, needTell, needStuck:
		return epicBlock{}
	}
	return epicBlock{}
}

// tellBlockOf returns the block the notice of tell of entry opens on. A tell with a question opens on the lowest failed
// release step when entry is stopped with one, and on its question otherwise. A tell with no question opens on the
// report of an epic in a phase that ends with one.
func tellBlockOf(entry store.EpicAttention, tell store.EpicTell) epicBlock {
	if tell.Question != nil {
		if entry.Phase == store.PhaseStopped && entry.FailedStep > 0 {
			return epicBlock{name: blockReleaseStep, ref: strconv.FormatInt(entry.FailedStep, 10)}
		}
		return questionBlock(tell.Question.Seq)
	}
	if reportedPhase(entry.Phase) {
		return epicBlock{name: blockReport}
	}
	return epicBlock{}
}

// questionBlock returns the block that opens on the question of seq.
func questionBlock(seq int64) epicBlock {
	return epicBlock{name: blockQuestion, ref: fmt.Sprintf("Q%d", seq)}
}

// reportedPhase reports whether an epic in phase ends with a report: released, verifying (a landed release, which counts as
// released), done, ended_with_gaps, stopped or a closed phase. An owner's close writes no tell, so an epic it closed has no
// notice that would open on this block.
func reportedPhase(phase string) bool {
	switch phase {
	case "released", store.PhaseVerifying, "done", "ended_with_gaps", store.PhaseStopped:
		return true
	default:
		return store.IsClosedPhase(phase)
	}
}

// noticeHead returns question as `Qseq label: text`, or as `Qseq: text` when it has no label.
func noticeHead(question store.EpicQuestion) string {
	if question.Label == "" {
		return fmt.Sprintf("Q%d: %s", question.Seq, question.Text)
	}
	return fmt.Sprintf("Q%d %s: %s", question.Seq, question.Label, question.Text)
}

// adviceHead returns the line that heads the advice of question in a park's notice or tell: `Qseq label:`.
func adviceHead(question store.EpicQuestion) string {
	return fmt.Sprintf("Q%d %s:", question.Seq, question.Label)
}

// adviceLines returns the advice question gives the owner, one line each: each declared choice as its waitChoiceLine,
// then other when the question offers it, then the recommendation as `  recommended: id (confidence): why` when it
// recommends one.
func adviceLines(question store.EpicQuestion) []string {
	lines := make([]string, 0, len(question.Choices)+2)
	for _, choice := range question.Choices {
		lines = append(lines, waitChoiceLine(choice))
	}
	if question.OffersOther {
		lines = append(lines, fmt.Sprintf("  %s: answer in your own words", store.ChoiceOther))
	}
	if question.Recommended != "" {
		lines = append(lines, fmt.Sprintf("  recommended: %s (%s): %s",
			question.Recommended, question.Confidence, question.Why))
	}
	return lines
}
