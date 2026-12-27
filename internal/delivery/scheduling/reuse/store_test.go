package reuse

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestSettlementLeavesEvidenceTextInContentOnly(t *testing.T) {
	t.Parallel()
	r := Result{Evidence: Evidence{Text: "retained separately"}}
	got := (&record{}).settle(&r, "receipt")
	if got.Evidence.Text != "" {
		t.Fatal("attempt history retains a copy of the evidence text")
	}
}

func BenchmarkCompletionRoom(b *testing.B) {
	for _, size := range []int{10, 10000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			now := time.Now()
			s := &Store{
				dir:      b.TempDir(),
				options:  Options{Now: time.Now, MaxBytes: 1 << 30},
				attempts: make(map[string]*record),
			}
			if err := os.Mkdir(filepath.Join(s.dir, contentDir), private); err != nil {
				b.Fatal(err)
			}
			next := &record{Result: &settled{Text: Artifact{Digest: "new", Size: 1}}}
			for i := range size {
				id := strconv.Itoa(i)
				s.attempts[id] = &record{
					Expires: now.Add(time.Hour),
					Result:  &settled{Text: Artifact{Digest: id, Size: 1}},
				}
			}
			for b.Loop() {
				s.kept = int64(size)
				cost, _ := next.Result.space(s.options.MaxBytes)
				if err := s.room(next, now, cost); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
