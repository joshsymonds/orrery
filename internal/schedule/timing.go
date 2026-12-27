// Package schedule holds what a project's schedule is and when it runs next. It keeps no state and reads no clock.
package schedule

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // A stored zone must load on a host without zone files.

	"github.com/joshsymonds/orrery/internal/cron"
)

// ErrTiming is matched by each error that says why a timing cannot be scheduled. Its text is for the person who wrote it.
var ErrTiming = errors.New("timing not accepted")

// TimeLayout is how a schedule's times are shown, such as Mon 2027-01-04 09:00 JST.
const TimeLayout = "Mon 2006-01-02 15:04 MST"

// localZone names the controller's zone when it has no IANA name to store.
const localZone = "Local"

// daysPerWeek is the days that a w in a duration stands for.
const daysPerWeek = 7

// maxAmount bounds each number of a relative duration, so that a sum of them cannot overflow a time.
const maxAmount = 100_000

// Request is a timing as its author wrote it: exactly one of At, After and Cron, read in Zone.
type Request struct {
	At, After, Cron, Zone string
}

// Timing is a resolved timing: one run at At, in unix seconds, or a run at each match of Cron, in Zone.
type Timing struct {
	At   int64  `json:"at,omitempty"`
	Cron string `json:"cron,omitempty"`
	Zone string `json:"zone"`
}

// Resolve reads request at now. An empty zone is the zone of now. Its errors match ErrTiming.
func Resolve(request Request, now time.Time) (Timing, error) {
	set := 0
	for _, value := range []string{request.At, request.After, request.Cron} {
		if strings.TrimSpace(value) != "" {
			set++
		}
	}
	if set != 1 {
		return Timing{}, refuse("set exactly one of at (a date and time), after (such as 10d) and cron")
	}
	zone := request.Zone
	if zone == "" {
		zone = zoneName(now.Location())
	}
	timing := Timing{Zone: zone}
	loc, err := timing.location()
	if err != nil {
		return Timing{}, err
	}
	now = now.In(loc)
	if expr := strings.Join(strings.Fields(request.Cron), " "); expr != "" {
		timing.Cron = expr
		next, nextErr := timing.Next(now)
		if nextErr != nil {
			return Timing{}, nextErr
		}
		if next.IsZero() {
			return Timing{}, refuse("cron %q never matches a date", expr)
		}
		return timing, nil
	}
	var at time.Time
	if request.After != "" {
		at, err = later(strings.TrimSpace(request.After), now)
	} else {
		at, err = moment(strings.TrimSpace(request.At), loc)
	}
	if err != nil {
		return Timing{}, err
	}
	if !at.After(now) {
		return Timing{}, refuse("%s has passed: it is now %s", at.Format(TimeLayout), now.Format(TimeLayout))
	}
	timing.At = at.Unix()
	return timing, nil
}

// Next returns the first run after after, in the timing's zone, or the zero time when none is left.
func (t Timing) Next(after time.Time) (time.Time, error) {
	following, err := t.following()
	if err != nil {
		return time.Time{}, err
	}
	return following(after), nil
}

// Catch settles a run that was due at due and starts at now. Of the matches from due to now only the latest is run, and
// missed counts the others. next is the first match after now, or the zero time.
func (t Timing) Catch(due, now time.Time) (latest, next time.Time, missed int64, err error) {
	following, err := t.following()
	if err != nil {
		return due, time.Time{}, 0, err
	}
	latest = due
	for {
		next = following(latest)
		if next.IsZero() || next.After(now) {
			return latest, next, missed, nil
		}
		latest = next
		missed++
	}
}

// following returns the function that Next is, with the zone read and the cron expression parsed once, so that a walk over
// many matches does not load the zone or parse the expression again for each one.
func (t Timing) following() (func(after time.Time) time.Time, error) {
	loc, err := t.location()
	if err != nil {
		return nil, err
	}
	if t.Cron == "" {
		at := time.Unix(t.At, 0).In(loc)
		return func(after time.Time) time.Time {
			if at.After(after) {
				return at
			}
			return time.Time{}
		}, nil
	}
	sched, err := cron.Parse(t.Cron)
	if err != nil {
		return nil, refuse("cron %q is not valid: %v", t.Cron, err)
	}
	return func(after time.Time) time.Time { return sched.Next(after.In(loc)) }, nil
}

// Show returns at in the timing's zone, as an owner reads it. The zero time is "".
func (t Timing) Show(at time.Time) string {
	loc, err := t.location()
	if err != nil || at.IsZero() {
		return ""
	}
	return at.In(loc).Format(TimeLayout)
}

// Stamp returns at in the timing's zone as RFC 3339.
func (t Timing) Stamp(at time.Time) string {
	loc, err := t.location()
	if err != nil {
		loc = time.UTC
	}
	return at.In(loc).Format(time.RFC3339)
}

func (t Timing) location() (*time.Location, error) {
	loc, err := time.LoadLocation(t.Zone)
	if err != nil {
		return nil, refuse("time zone %q is not known; use an IANA name such as Asia/Tokyo", t.Zone)
	}
	return loc, nil
}

// moment reads a date and time. One without an offset is in loc.
func moment(text string, loc *time.Location) (time.Time, error) {
	if at, err := time.Parse(time.RFC3339, text); err == nil {
		return at.In(loc), nil
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if at, err := time.ParseInLocation(layout, text, loc); err == nil {
			return at, nil
		}
	}
	return time.Time{}, refuse("%q is not a date and time; write 2027-01-04 09:00 or 2027-01-04T09:00:00+09:00", text)
}

var (
	amounts = regexp.MustCompile(`^(\d+[wdhms])+$`)
	amount  = regexp.MustCompile(`(\d+)([wdhms])`)
)

// later adds a duration such as 1w2d or 90m to now. Weeks and days are calendar days, so they keep the time of day.
func later(text string, now time.Time) (time.Time, error) {
	if !amounts.MatchString(text) {
		return time.Time{}, refuse(
			"%q is not a duration; write numbers with w, d, h, m or s, such as 10d or 1d12h",
			text,
		)
	}
	days, rest := 0, time.Duration(0)
	units := map[string]time.Duration{"h": time.Hour, "m": time.Minute, "s": time.Second}
	for _, part := range amount.FindAllStringSubmatch(text, -1) {
		n, err := strconv.Atoi(part[1])
		if err != nil || n > maxAmount {
			return time.Time{}, refuse("%s%s is too long", part[1], part[2])
		}
		switch part[2] {
		case "w":
			days += n * daysPerWeek
		case "d":
			days += n
		default:
			rest += time.Duration(n) * units[part[2]]
		}
	}
	return now.AddDate(0, 0, days).Add(rest), nil
}

// zoneName returns the IANA name of loc. The machine's own zone is named by TZ or by the file /etc/localtime links to,
// so that a stored schedule keeps its meaning when the machine's zone changes.
func zoneName(loc *time.Location) string {
	name := loc.String()
	if name != localZone {
		if _, err := time.LoadLocation(name); err == nil {
			return name
		}
		return localZone
	}
	candidates := []string{strings.TrimPrefix(os.Getenv("TZ"), ":")}
	if link, err := os.Readlink("/etc/localtime"); err == nil {
		_, file, _ := strings.Cut(link, "zoneinfo/")
		candidates = append(candidates, file)
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if _, err := time.LoadLocation(candidate); err == nil {
			return candidate
		}
	}
	return localZone
}

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrTiming}, args...)...)
}
