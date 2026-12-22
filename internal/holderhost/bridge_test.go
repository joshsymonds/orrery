package holderhost

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/exectest"
)

func TestProviderHolder(t *testing.T) {
	for _, tc := range []struct{ h, exe, model string }{{"antigravity", "agy", "neon"}, {"muse", "muse", "ember"}} {
		t.Run(tc.h, func(t *testing.T) {
			dir := t.TempDir()
			script, err := filepath.Abs("testdata/bridge.py")
			if err != nil {
				t.Fatal(err)
			}
			exectest.WriteFile(
				t,
				filepath.Join(dir, tc.exe),
				[]byte("#!/bin/sh\nexec python3 -I \""+script+"\" \"$@\"\n"),
				0700,
			)
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			t.Setenv("OPENAI_API_KEY", "unrelated")
			l := testLocal(t, "", false)
			l.cfg.Environ = append(l.cfg.Environ, "ORRERY_SOCKET=/tmp/unused.sock")
			if err = os.Mkdir(filepath.Join(l.cfg.StateDir, tc.exe+"-home"), 0700); err != nil {
				t.Fatal(err)
			}
			spec := Spec{
				Harness: tc.h,
				Model:   tc.model,
				Session: "worker",
				Dir:     t.TempDir(),
				Step:    true,
				Schema:  `{"type":"object"}`,
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			s, err := l.Launch(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Stop(); _ = l.Clear(context.Background(), spec.Session) }()
			if err = s.Prompt("prompt", "hello"); err != nil {
				t.Fatal(err)
			}
			ready, usage := false, false
			for {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case line, ok := <-s.Lines():
					if !ok {
						t.Fatal("premature end")
					}
					for _, e := range line.Events {
						switch v := e.(type) {
						case session.Started:
							ready = v.Model == tc.model && v.SessionID == "thread"
						case session.TurnUsage:
							usage = v.Input == 7 && v.CacheRead == 3 && v.Output == 2
						case session.Exited:
							t.Fatal(v)
						case session.TurnEnded:
							if !ready || !usage || v.IsError || string(v.StructuredOutput) != `{"status":"done"}` ||
								v.Unanswered != 0 ||
								len(v.Answered) != 1 ||
								v.Answered[0] != "prompt" {
								t.Fatalf("ready=%t usage=%t end=%+v", ready, usage, v)
							}
							return
						}
					}
				}
			}
		})
	}
}
