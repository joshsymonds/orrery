package selection

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	week = 7
	// steps bounds the search for an opening. A daily window has one opening a day, so this looks more than a year ahead.
	steps = 400
)

// span is a compiled Window.
type span struct {
	days       [week]bool
	start, end time.Time // only the clock is used
	zone       *time.Location
}

func compile(windows []Window) ([]span, error) {
	names := [week]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	out := make([]span, 0, len(windows))
	for _, w := range windows {
		s := span{}
		for _, d := range w.Days {
			i := slices.Index(names[:], d)
			if i < 0 {
				return nil, fmt.Errorf("%w: a window opens on %q; use mon to sun", ErrInvalid, d)
			}
			s.days[i] = true
		}
		if len(w.Days) == 0 {
			s.days = [week]bool{true, true, true, true, true, true, true}
		}
		var err error
		if s.start, err = time.Parse("15:04", w.Start); err != nil {
			return nil, fmt.Errorf("%w: window start: %w", ErrInvalid, err)
		}
		if s.end, err = time.Parse("15:04", w.End); err != nil {
			return nil, fmt.Errorf("%w: window end: %w", ErrInvalid, err)
		}
		if s.zone, err = time.LoadLocation(w.Zone); err != nil {
			return nil, fmt.Errorf("%w: window zone: %w", ErrInvalid, err)
		}
		out = append(out, s)
	}
	return out, nil
}

// on returns the interval that starts offset days from t's date, and whether the window opens that day.
func (s span) on(t time.Time, offset int) (from, until time.Time, open bool) {
	y, m, d := t.In(s.zone).Date()
	from = time.Date(y, m, d+offset, s.start.Hour(), s.start.Minute(), 0, 0, s.zone)
	wrap := 0
	if !s.end.After(s.start) {
		wrap = 1
	}
	until = time.Date(y, m, d+offset+wrap, s.end.Hour(), s.end.Minute(), 0, 0, s.zone)
	noon := time.Date(y, m, d+offset, 12, 0, 0, 0, time.UTC)
	return from, until, s.days[noon.Weekday()]
}

// opening returns t when a window is open then, and otherwise the next start.
func opening(windows []span, t time.Time) time.Time {
	if len(windows) == 0 {
		return t
	}
	var next time.Time
	for _, s := range windows {
		for offset := -1; offset <= week; offset++ {
			from, until, open := s.on(t, offset)
			if !open || !until.After(t) || !until.After(from) {
				continue
			}
			if !from.After(t) {
				return t
			}
			next = earliest(next, from)
		}
	}
	return next.UTC()
}

// earliest treats zero as unknown.
func earliest(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// rules resolves policy, instructions and grants for one target.
type rules struct {
	in      *Input
	policy  Policy
	windows []span
	// custom holds the compiled windows of each instruction.
	custom [][]span
}

// setting is one resolved value.
type setting[T any] struct {
	value  T
	source string
	rank   int
	at     time.Time
}

func (s *setting[T]) offer(value T, i Instruction) {
	rank := i.Scope.rank()
	if s.rank > rank || s.rank == rank && i.At.Before(s.at) {
		return
	}
	*s = setting[T]{value, i.ID, rank, i.At}
}

type settings struct {
	wait    setting[time.Duration]
	limit   setting[int]
	windows setting[[]span]
	text    string // the windows, as written
	holds   []Instruction
	ignored []Instruction
}

// rank orders scopes, the most specific highest.
func (s Scope) rank() int {
	rank := 0
	for i, field := range []string{s.Repository, s.Destination, s.Design, s.Change} {
		if field != "" {
			rank += 1 << i
		}
	}
	return rank
}

func (s Scope) matches(t Target) bool {
	return (s.Repository == "" || s.Repository == t.Repository) &&
		(s.Destination == "" || s.Destination == t.Destination)
}

func (i Instruction) covers(t Target, w *work) bool {
	return i.Scope.matches(t) && (i.Scope.Design == "" || slices.ContainsFunc(w.Covers, func(c Covered) bool {
		return c.Design == i.Scope.Design && (i.Scope.Change == "" || slices.Contains(c.Changes, i.Scope.Change))
	}))
}

func (i Instruction) inForce(t time.Time) bool {
	return !i.From.After(t) && (i.Until.IsZero() || t.Before(i.Until))
}

func (i Instruction) sets() bool {
	return i.WaitSeconds != nil || i.Limit != nil || len(i.Windows) > 0 || i.IgnoreWindows
}

func newRules(in *Input) (*rules, error) {
	r := &rules{in: in, policy: Policy{Version: "no policy"}}
	if err := r.choose(in.Policies); err != nil {
		return nil, err
	}
	for _, i := range in.Instructions {
		if i.ID == "" || i.WaitSeconds != nil && *i.WaitSeconds < 0 || i.Limit != nil && *i.Limit < 0 {
			return nil, fmt.Errorf("%w: an instruction needs an ID and no negative setting", ErrInvalid)
		}
		windows, err := compile(i.Windows)
		if err != nil {
			return nil, err
		}
		r.custom = append(r.custom, windows)
	}
	return r, nil
}

// choose takes the policy with the most specific scope.
func (r *rules) choose(policies []Policy) error {
	rank := -1
	for _, p := range policies {
		if p.Version == "" || p.Scope.Design != "" || p.Scope.Change != "" || p.WaitSeconds < 0 || p.Limit < 0 ||
			p.Ceiling < 0 {
			return fmt.Errorf("%w: a policy needs a version, a repository or destination scope and no negative"+
				" setting", ErrInvalid)
		}
		windows, err := compile(p.Windows)
		if err != nil {
			return err
		}
		if !p.Scope.matches(r.in.Target) || p.Scope.rank() < rank {
			continue
		}
		if p.Scope.rank() == rank {
			return fmt.Errorf("%w: policies %s and %s have the same scope", ErrInvalid, r.policy.Version, p.Version)
		}
		rank = p.Scope.rank()
		r.policy, r.windows = p, windows
	}
	return nil
}

// at resolves the settings of one piece of work at one time.
func (r *rules) at(w *work, t time.Time) settings {
	s := settings{
		wait:    setting[time.Duration]{seconds(r.policy.WaitSeconds), r.policy.Version, -1, time.Time{}},
		limit:   setting[int]{r.policy.Limit, r.policy.Version, -1, time.Time{}},
		windows: setting[[]span]{r.windows, r.policy.Version, -1, time.Time{}},
		text:    describe(r.policy.Windows),
	}
	for n, i := range r.in.Instructions {
		if !i.covers(r.in.Target, w) || !i.inForce(t) {
			continue
		}
		if i.Hold {
			s.holds = append(s.holds, i)
		}
		if i.Authority != "" {
			s.apply(i, r.custom[n])
		} else if i.sets() {
			s.ignored = append(s.ignored, i)
		}
	}
	if most := r.policy.Ceiling; most > 0 && (s.limit.value == 0 || s.limit.value > most) {
		s.limit = setting[int]{most, r.policy.Version, -1, time.Time{}}
	}
	return s
}

func (s *settings) apply(i Instruction, windows []span) {
	if i.WaitSeconds != nil {
		s.wait.offer(seconds(*i.WaitSeconds), i)
	}
	if i.Limit != nil {
		s.limit.offer(*i.Limit, i)
	}
	if !i.IgnoreWindows && len(i.Windows) == 0 {
		return
	}
	text := describe(i.Windows)
	if i.IgnoreWindows {
		windows, text = nil, "ignored by exception"
	}
	s.windows.offer(windows, i)
	if s.windows.source == i.ID {
		s.text = text
	}
}

func seconds(n int64) time.Duration { return time.Duration(n) * time.Second }

func describe(windows []Window) string {
	if len(windows) == 0 {
		return "always open"
	}
	out := make([]string, 0, len(windows))
	for _, w := range windows {
		days := cmp.Or(strings.Join(w.Days, ","), "daily")
		out = append(out, days+" "+w.Start+"-"+w.End+" "+cmp.Or(w.Zone, "UTC"))
	}
	return strings.Join(out, "; ")
}

// explain lists the rules in force for a group, once each.
func (r *rules) explain(group []*work, t time.Time) []Rule {
	out := []Rule{{"publisher", cmp.Or(r.policy.Publisher, "undefined"), r.policy.Version}}
	for _, w := range group {
		s := r.at(w, t)
		found := []Rule{
			{"wait", s.wait.value.String(), s.wait.source},
			{"limit", limitText(s.limit.value), s.limit.source},
			{"windows", s.text, s.windows.source},
		}
		for _, i := range s.holds {
			found = append(found, Rule{"hold", holdText(i), i.ID})
		}
		for _, i := range s.ignored {
			found = append(found, Rule{"ignored", "no owner authority", i.ID})
		}
		for _, rule := range found {
			if !slices.Contains(out, rule) {
				out = append(out, rule)
			}
		}
	}
	return out
}

func limitText(n int) string {
	if n == 0 {
		return "none"
	}
	return strconv.Itoa(n)
}

func holdText(i Instruction) string {
	if i.Until.IsZero() {
		return "until withdrawn"
	}
	return "until " + i.Until.Format(time.RFC3339)
}

// limit is the tightest one in a group. Zero is none.
func (r *rules) limit(group []*work, t time.Time) int {
	tightest := 0
	for _, w := range group {
		if n := r.at(w, t).limit.value; n > 0 && (tightest == 0 || n < tightest) {
			tightest = n
		}
	}
	return tightest
}

// blockers are the holds, publisher and authority that stop the work at one time. Closed windows are separate, because
// they never prevent selection.
func (r *rules) blockers(w *work, t time.Time) []Blocker {
	var out []Blocker
	if r.policy.Publisher == "" &&
		slices.ContainsFunc(w.Covers, func(c Covered) bool { return !slices.Contains(r.in.Delegated, c.Design) }) {
		why := "no publisher is defined for this target (" + r.policy.Version + ")"
		out = append(out, Blocker{BlockedPublisher, why})
	}
	for _, i := range r.at(w, t).holds {
		out = append(out, Blocker{BlockedHold, i.ID + " " + holdText(i)})
	}
	for n, c := range w.Covers {
		if why := r.unauthorized(c, w.granted[n] || slices.Contains(r.in.Delegated, c.Design), t); why != "" {
			out = append(out, Blocker{BlockedAuthority, why})
		}
	}
	return out
}

// closed is the window that keeps the work from starting at one time, or nil.
func (r *rules) closed(w *work, t time.Time) *Blocker {
	current := r.at(w, t)
	if opening(current.windows.value, t).Equal(t) {
		return nil
	}
	return &Blocker{BlockedWindow, w.name() + " is outside " + current.text + " (" + current.windows.source + ")"}
}

func (g Grant) covers(c Covered, destination string) bool {
	return g.Design == c.Design && (g.Candidate == "" || g.Candidate == c.Candidate) && g.Destination == destination
}

func (r *rules) unauthorized(c Covered, recorded bool, t time.Time) string {
	var last *Grant
	for _, g := range r.in.Grants {
		if g.covers(c, r.in.Target.Destination) && !g.At.After(t) && (last == nil || !g.At.Before(last.At)) {
			last = &g
		}
	}
	switch {
	case last == nil && !recorded:
		return c.Design + " grants no publication of " + c.Candidate + " here"
	case last == nil:
		return ""
	case last.Revoked:
		return "grant " + last.ID + revoked
	case !last.Expires.IsZero() && !t.Before(last.Expires):
		return "grant " + last.ID + " expired at " + last.Expires.Format(time.RFC3339)
	}
	return ""
}

// clear returns the first time from t on at which every rule permits the whole group. It is false when time alone never
// brings one.
func (r *rules) clear(group []*work, t time.Time) (time.Time, bool) {
	for range steps {
		permitted := true
		var next time.Time
		for _, w := range group {
			open := opening(r.at(w, t).windows.value, t)
			if len(r.blockers(w, t)) > 0 {
				permitted = false
			}
			if !open.Equal(t) {
				permitted = false
				next = earliest(next, open)
			}
		}
		if permitted {
			return t, true
		}
		next = earliest(next, r.edge(t))
		if next.IsZero() {
			return time.Time{}, false
		}
		t = next
	}
	return time.Time{}, false
}

// edge is the next time at which an instruction or a grant begins or ends.
func (r *rules) edge(t time.Time) time.Time {
	var next time.Time
	for _, e := range r.edges() {
		if e.After(t) {
			next = earliest(next, e)
		}
	}
	return next
}

// edges are the times at which an instruction or a grant begins or ends.
func (r *rules) edges() []time.Time {
	out := make([]time.Time, 0, 2*(len(r.in.Instructions)+len(r.in.Grants)))
	for _, i := range r.in.Instructions {
		out = append(out, i.From, i.Until)
	}
	for _, g := range r.in.Grants {
		out = append(out, g.At, g.Expires)
	}
	return out
}
