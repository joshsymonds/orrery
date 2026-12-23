package build

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type taskTip struct{ hostexec.Host }

func (taskTip) Git(context.Context, hostexec.GitCall) ([]byte, error) {
	return []byte("base"), nil
}

// Each read sees its own immutable snapshot. Count attempted stale writes even
// if the store would independently have rejected the build comparison.
type assessmentStore struct {
	Store
	mu         sync.Mutex
	row        store.ChangeRow
	receipts   []store.NodeCheck
	parks      []int64
	moveOnPark bool
}

func (s *assessmentStore) Epic(context.Context, string) (store.ChangeRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.row
	row.Tasks = slices.Clone(row.Tasks)
	return row, nil
}

func (s *assessmentStore) NodeCheck(_ context.Context, id string) (store.NodeCheck, error) {
	for _, c := range s.receipts {
		if c.ID == id {
			return c, nil
		}
	}
	return store.NodeCheck{}, store.ErrNoNodeCheck
}

func (s *assessmentStore) OrdinaryChecks(
	context.Context, string, store.ChangeTask, string, string,
) ([]store.NodeCheck, error) {
	return s.receipts, nil
}

func (s *assessmentStore) ParkTask(
	_ context.Context, _ string, seq int64, _, to store.TaskBuild, class store.ParkClass,
	reason string, _ time.Time, _ ...store.Tell,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.parks = append(s.parks, seq)
	if s.moveOnPark {
		s.row.Candidate = "replacement"
	}
	task := &s.row.Tasks[seq-1]
	task.Build, task.Park = to, store.TaskPark{Class: class, Reason: reason}
	return nil
}

type taskJudgments struct {
	stagedTask
	release chan struct{}
	holdAll bool
	starts  []string
}

func (s *taskJudgments) ResolveTaskProof(
	ctx context.Context, req enginehost.TaskProofRequest,
) (*enginehost.TaskProofPlan, error) {
	if req.Stage == enginehost.TaskWitness {
		s.block(ctx, req.Task)
		return nil, &enginehost.ClaimIdentificationError{Reason: "ambiguous"}
	}
	return s.stagedTask.ResolveTaskProof(ctx, req)
}

func (s *taskJudgments) PrepareStage(
	ctx context.Context, _ proof.RunAuthority, spec proof.ActivationSpec, _ proof.StageBinding,
) (proof.StageKey, error) {
	s.block(ctx, spec.Task)
	return proof.StageKey{}, enginehost.ErrBaselineRefused
}

func (s *taskJudgments) block(ctx context.Context, task string) {
	s.mu.Lock()
	s.starts = append(s.starts, task)
	s.mu.Unlock()
	if s.holdAll || task == "T1" {
		select {
		case <-s.release:
		case <-ctx.Done():
		}
	}
}

func assessmentTasks(n int, stage string) *assessmentStore {
	s := &assessmentStore{row: store.ChangeRow{ID: passEpic, Phase: "accepted", Branch: branchCreated, Base: "base"}}
	for i := range n {
		task := store.ChangeTask{
			Seq:      int64(i + 1),
			Status:   taskOpen,
			Version:  1,
			Evidence: passPlan().Tasks[0].Evidence,
			Build:    store.TaskBuild{Stage: StageRed, Attempt: 1, Base: "base", Revision: "tip"},
		}
		for _, phase := range []string{StageRed, StageGreen} {
			task.Build.Stage = phase
			c := store.NodeCheck{
				ID:       task.CaptureCheckID(passEpic, 0),
				Epic:     passEpic,
				Revision: ordinaryRevision(task.Build),
				Path:     store.OrdinaryReceiptPath(task.Seq, 0, phase, 0),
				State:    store.NodeEnded,
				Argv:     task.Evidence.Capture,
				Limit:    task.Evidence.Limit,
				Ended:    passClock(),
			}
			s.receipts = append(s.receipts, c)
			if phase == stage {
				break
			}
		}
		s.row.Tasks = append(s.row.Tasks, task)
	}
	return s
}

func TestTasksAdvanceDuringAssessment(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{StageRed, StageGreen} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := assessmentTasks(2, stage)
				judgments := &taskJudgments{release: make(chan struct{})}
				r := New(Config{Store: s, ProofStages: judgments, Hosts: hostexec.Map{"": taskTip{}}, Now: passClock})
				done := make(chan store.BuildPass, 1)
				go func() { done <- r.PassTasks(t.Context(), passEpic, []int64{1, 2, 1}) }()
				synctest.Wait()
				if !slices.Equal(s.parks, []int64{2}) {
					t.Errorf("T2 did not park before T1 returned: starts %v, parks %v", judgments.starts, s.parks)
				}
				// Replacement with the same build cursor must discard T1's pending result.
				s.row.Tasks[0].Generation++
				close(judgments.release)
				report := <-done
				slices.Sort(judgments.starts)
				if !slices.Equal(judgments.starts, []string{"T1", "T2"}) || !slices.Equal(s.parks, []int64{2}) ||
					!report.Moved || report.Problem != "" {
					t.Fatalf("starts %v, parks %v, report %+v", judgments.starts, s.parks, report)
				}
			})
		})
	}
}

func TestBoundedAssessmentQueue(t *testing.T) {
	t.Parallel()
	for _, event := range []string{"cancel", "pause", "replaced", "moved"} {
		t.Run(event, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := assessmentTasks(taskProofReaders*2, StageGreen)
				judgments := &taskJudgments{release: make(chan struct{}), holdAll: true}
				r := New(Config{Store: s, ProofStages: judgments, Hosts: hostexec.Map{"": taskTip{}}, Now: passClock})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				seqs := openSeqs(s.row)
				done := make(chan store.BuildPass, 1)
				go func() { done <- r.PassTasks(ctx, passEpic, seqs) }()
				synctest.Wait()
				if len(judgments.starts) != taskProofReaders {
					t.Errorf("admitted %v, want %d active readers", judgments.starts, taskProofReaders)
				}
				want := 0
				switch event {
				case "cancel":
					cancel()
				case "pause":
					s.row.Paused = true
				case "moved":
					want = 1
					s.moveOnPark = true
				case "replaced":
					want = taskProofReaders
					for i := taskProofReaders; i < len(s.row.Tasks); i++ {
						s.row.Tasks[i].Version++
					}
				}
				if event != "cancel" {
					close(judgments.release)
				}
				report := <-done
				if event == "pause" && len(report.Tasks) != len(seqs) {
					t.Errorf("pause lost active or queued observations: %+v", report)
				}
				if len(judgments.starts) != taskProofReaders || len(s.parks) != want {
					t.Fatalf("%s: admitted %v and parked %v", event, judgments.starts, s.parks)
				}
			})
		})
	}
}

func TestFreshTaskAdmission(t *testing.T) {
	t.Parallel()
	s := assessmentTasks(3, StageGreen)
	judgments := &taskJudgments{release: make(chan struct{})}
	close(judgments.release)
	r := New(Config{Store: s, ProofStages: judgments, Hosts: hostexec.Map{"": taskTip{}}, Now: passClock})
	d := newTaskDrive(r, s.row, "base", store.BuildPass{})
	// Simulate a stale completion and an older queued assignment. T3
	// exhausted its prior pass before the interpreter gave it a new turn.
	old := taskRead{task: d.epic.Tasks[0], epic: d.epic}
	d.reading[1] = true
	d.pending = append(d.pending, d.epic.Tasks[1])
	d.queued[2] = true
	d.actions[3] = maxActions
	d.epic.Tasks[0].Title = "new first"
	d.epic.Tasks[1].Title = "new second"
	d.dispatch(t.Context(), TaskUpdate{Change: d.epic, Tasks: []int64{1, 2, 3}})
	d.complete(t.Context(), old)
	d.readers.Wait()
	slices.Sort(judgments.starts)
	if !slices.Equal(judgments.starts, []string{"T1", "T2", "T3"}) {
		t.Fatalf("newly eligible tasks lost during a blocked drive: %v", judgments.starts)
	}
}
