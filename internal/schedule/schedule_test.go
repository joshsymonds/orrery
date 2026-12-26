package schedule_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/schedule"
)

func at(t *testing.T, text string) time.Time {
	t.Helper()
	got, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestResolve checks that each form of timing resolves in its zone, and that calendar days keep the time of day across a
// clock change.
func TestResolve(t *testing.T) {
	t.Parallel()
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	now := at(t, "2027-03-10T01:30:00Z").In(tokyo)
	for _, tc := range []struct {
		name    string
		request schedule.Request
		first   string
	}{
		{"ten days", schedule.Request{After: "10d"}, "Sat 2027-03-20 10:30 JST"},
		{"mixed", schedule.Request{After: "1w1d2h5m"}, "Thu 2027-03-18 12:35 JST"},
		{"days across a clock change", schedule.Request{After: "10d", Zone: "America/New_York"}, "Fri 2027-03-19 20:30 EDT"},
		{"hours across a clock change", schedule.Request{After: "240h", Zone: "America/New_York"}, "Fri 2027-03-19 21:30 EDT"},
		{"local time", schedule.Request{At: "2027-04-01 09:00"}, "Thu 2027-04-01 09:00 JST"},
		{"local time elsewhere", schedule.Request{At: "2027-04-01T09:00", Zone: "UTC"}, "Thu 2027-04-01 09:00 UTC"},
		{"offset", schedule.Request{At: "2027-04-01T09:00:00Z"}, "Thu 2027-04-01 18:00 JST"},
		{"weekly", schedule.Request{Cron: " 0 9  * * 1 "}, "Mon 2027-03-15 09:00 JST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			timing, err := schedule.Resolve(tc.request, now)
			if err != nil {
				t.Fatal(err)
			}
			next, err := timing.Next(now)
			if err != nil || timing.Show(next) != tc.first {
				t.Errorf("first run = %q, %v; want %q", timing.Show(next), err, tc.first)
			}
		})
	}
}

// TestResolveRefuses checks that each refusal says what is wrong with the input.
func TestResolveRefuses(t *testing.T) {
	t.Parallel()
	now := at(t, "2027-03-10T01:30:00Z").UTC()
	for _, tc := range []struct {
		request schedule.Request
		reason  string
	}{
		{schedule.Request{}, "exactly one"},
		{schedule.Request{After: "10d", Cron: "0 9 * * 1"}, "exactly one"},
		{schedule.Request{After: "ten days"}, "such as 10d"},
		{schedule.Request{After: "999999999999d"}, "too long"},
		{schedule.Request{After: "0m"}, "has passed"},
		{schedule.Request{At: "2027-03-09 09:00"}, "it is now Wed 2027-03-10 01:30 UTC"},
		{schedule.Request{At: "next Monday"}, "not a date and time"},
		{schedule.Request{Cron: "0 25 * * 1"}, "hour: 25 is outside 0-23"},
		{schedule.Request{Cron: "0 9 30 2 *"}, "never matches"},
		{schedule.Request{After: "1d", Zone: "Mars/Olympus"}, "IANA name"},
	} {
		_, err := schedule.Resolve(tc.request, now)
		if !errors.Is(err, schedule.ErrTiming) || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("Resolve(%+v) = %v, want a refusal with %q", tc.request, err, tc.reason)
		}
	}
}

// TestCatch checks that one run stands in for every match that passed, and that the next run is ahead of now.
func TestCatch(t *testing.T) {
	t.Parallel()
	weekly := schedule.Timing{Cron: "0 9 * * 1", Zone: "UTC"}
	latest, next, missed, err := weekly.Catch(at(t, "2027-03-01T09:00:00Z"), at(t, "2027-03-24T12:00:00Z"))
	if err != nil || missed != 3 || weekly.Stamp(latest) != "2027-03-22T09:00:00Z" ||
		weekly.Stamp(next) != "2027-03-29T09:00:00Z" {
		t.Errorf("Catch = %v, %v, %d, %v", latest, next, missed, err)
	}
	due := at(t, "2027-03-01T09:00:00Z")
	once := schedule.Timing{At: due.Unix(), Zone: "UTC"}
	latest, next, missed, err = once.Catch(due, due.Add(time.Hour))
	if err != nil || missed != 0 || !latest.Equal(due) || !next.IsZero() {
		t.Errorf("one-shot Catch = %v, %v, %d, %v", latest, next, missed, err)
	}
}

// TestCatchLongOutage checks that a per-minute schedule off for 90 days walks every match up to now, and that a zone or
// expression that cannot be read is refused by Catch.
func TestCatchLongOutage(t *testing.T) {
	t.Parallel()
	perMinute := schedule.Timing{Cron: "* * * * *", Zone: "Asia/Tokyo"}
	due := at(t, "2027-01-04T00:00:00Z")
	now := due.Add(90 * 24 * time.Hour)
	latest, next, missed, err := perMinute.Catch(due, now)
	if err != nil || missed != 90*24*60 || !latest.Equal(now) || !next.Equal(now.Add(time.Minute)) {
		t.Errorf(
			"Catch = %v, %v, %d, %v; want the last minute, the next one and %d matches",
			latest, next, missed, err, 90*24*60,
		)
	}
	badZone := schedule.Timing{Cron: "* * * * *", Zone: "Nowhere/Nowhere"}
	if _, _, _, err = badZone.Catch(due, now); !errors.Is(err, schedule.ErrTiming) {
		t.Errorf("Catch in an unknown zone = %v, want ErrTiming", err)
	}
	badCron := schedule.Timing{Cron: "every minute", Zone: "UTC"}
	if _, _, _, err = badCron.Catch(due, now); !errors.Is(err, schedule.ErrTiming) {
		t.Errorf("Catch of a bad cron = %v, want ErrTiming", err)
	}
}

// TestEffective checks that each override leaves the other inherited values alone, and that a model never follows its
// schedule to a harness it was not chosen for.
func TestEffective(t *testing.T) {
	t.Parallel()
	inherited := schedule.Selection{Host: "alpha", Harness: "claude", Model: "opus", Effort: "high"}
	for _, tc := range []struct {
		name            string
		overrides, want schedule.Selection
	}{
		{"none", schedule.Selection{}, schedule.Selection{Host: "alpha", Dir: "/p", Harness: "claude", Model: "opus", Effort: "high"}},
		{"host", schedule.Selection{Host: "beta", Dir: "/q"}, schedule.Selection{Host: "beta", Dir: "/q", Harness: "claude", Model: "opus", Effort: "high"}},
		{"model", schedule.Selection{Model: "haiku"}, schedule.Selection{Host: "alpha", Dir: "/p", Harness: "claude", Model: "haiku"}},
		{"both", schedule.Selection{Host: "beta", Model: "haiku"}, schedule.Selection{Host: "beta", Dir: "/p", Harness: "claude", Model: "haiku"}},
		{"harness", schedule.Selection{Harness: "codex"}, schedule.Selection{Host: "alpha", Dir: "/p", Harness: "codex"}},
	} {
		if got := (schedule.State{Inherited: inherited, Overrides: tc.overrides}).Effective("/p"); got != tc.want {
			t.Errorf("%s: Effective = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// TestProjectDir checks the cases of projectOf in web/src/tree.ts that place a directory.
func TestProjectDir(t *testing.T) {
	t.Parallel()
	for dir, want := range map[string]string{
		"/home/u/code/app":                   "/home/u/code/app",
		"/home/u/code/app/":                  "/home/u/code/app",
		"/home/u/code/app.worktrees/fix":     "/home/u/code/app",
		"/home/u/code/app-worktrees/fix/web": "/home/u/code/app/web",
		"/home/u/code/app.worktrees":         "/home/u/code/app.worktrees",
		"/home/u.worktrees/x":                "/home/u.worktrees/x",
		"/srv/.worktrees/x":                  "/srv/.worktrees/x",
		"/":                                  "/",
	} {
		if got := schedule.ProjectDir(dir); got != want {
			t.Errorf("ProjectDir(%q) = %q, want %q", dir, got, want)
		}
	}
}
