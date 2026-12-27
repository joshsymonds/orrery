package reuse_test

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func fail(tb testing.TB, why string, note []any) {
	tb.Helper()
	if len(note) > 0 {
		if format, ok := note[0].(string); ok {
			why = fmt.Sprintf(format, note[1:]...) + ": " + why
		}
	}
	tb.Fatal(why)
}

func equal(tb testing.TB, want, got any, note ...any) {
	tb.Helper()
	if !reflect.DeepEqual(want, got) {
		fail(tb, fmt.Sprintf("got %#v; want %#v", got, want), note)
	}
}

func differ(tb testing.TB, a, b any, note ...any) {
	tb.Helper()
	if reflect.DeepEqual(a, b) {
		fail(tb, fmt.Sprintf("both are %#v", a), note)
	}
}

func isNil(tb testing.TB, err error, note ...any) {
	tb.Helper()
	if err != nil {
		fail(tb, "unexpected error: "+err.Error(), note)
	}
}

func isErr(tb testing.TB, err, want error, note ...any) {
	tb.Helper()
	if !errors.Is(err, want) {
		fail(tb, fmt.Sprintf("got error %v; want %v", err, want), note)
	}
}

func yes(tb testing.TB, got bool, note ...any) {
	tb.Helper()
	equal(tb, true, got, note...)
}

func no(tb testing.TB, got bool, note ...any) {
	tb.Helper()
	equal(tb, false, got, note...)
}

func blank(value any) bool {
	v := reflect.ValueOf(value)
	if v.Kind() == reflect.Slice || v.Kind() == reflect.Map {
		return v.Len() == 0
	}
	return !v.IsValid() || v.IsZero()
}

func empty(tb testing.TB, got any, note ...any) {
	tb.Helper()
	if !blank(got) {
		fail(tb, fmt.Sprintf("got %#v; want nothing", got), note)
	}
}

func present(tb testing.TB, got any, note ...any) {
	tb.Helper()
	if blank(got) {
		fail(tb, "got nothing", note)
	}
}

func count(tb testing.TB, got any, want int, note ...any) {
	tb.Helper()
	if n := reflect.ValueOf(got).Len(); n != want {
		fail(tb, fmt.Sprintf("got %d in %#v; want %d", n, got, want), note)
	}
}

func contains(tb testing.TB, text, part string) {
	tb.Helper()
	if !strings.Contains(text, part) {
		tb.Fatalf("%q does not contain %q", text, part)
	}
}

func absent(tb testing.TB, path string) {
	tb.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		tb.Fatalf("%s exists (%v)", path, err)
	}
}

// softErr reports from goroutines, which may not end the test.
func softErr(tb testing.TB, err error) {
	tb.Helper()
	if err != nil {
		tb.Errorf("unexpected error: %v", err)
	}
}
