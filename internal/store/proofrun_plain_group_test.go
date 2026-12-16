package store

import (
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

// refuse reserves a group of manual and second under id and auth, with edit applied to the set. The reservation
// must fail with one of want and create nothing.
func (g *gateStage) refuse(
	t *testing.T,
	id string,
	auth proof.RunAuthority,
	second *proofConsumer,
	members []string,
	edit func(*proof.MemberSet),
	want ...error,
) {
	t.Helper()
	event, set := g.set(t, id, auth, g.manual, []*proofConsumer{g.manual, second}, members)
	if edit != nil {
		edit(&set)
	}
	res, err := g.runs.ReserveOrJoin(t.Context(), event, set)
	if res.Created {
		t.Fatalf("refused group %s created %+v", id, res.Work)
	}
	for _, w := range want {
		if errors.Is(err, w) {
			return
		}
	}
	t.Fatalf("group %s: %v, want one of %v", id, err, want)
}

// A plain shared execution binds each receiver only to its own witness member.
func TestGroupedPlainStageBindsOwnWitness(t *testing.T) {
	g := newPlainGateStage(t)
	event, set := g.set(
		t,
		g.groupID(),
		g.auth,
		g.manual,
		[]*proofConsumer{g.manual, g.review},
		[]string{"docs", "notes"},
	)
	res, err := g.runs.ReserveOrJoin(t.Context(), event, set)
	if err != nil || !res.Created {
		t.Fatalf("grouped reservation %+v: %v", res, err)
	}
	wantBindings(t, g.bindings(t, res.Work.WorkID), map[string][]string{
		"manual": {"docs"},
		"review": {"notes"},
	})
}

// A plain group holds its receivers' live work like a task-gate group: a singleton for either receiver conflicts,
// before and after a restart.
func TestGroupedPlainStageRejectsOverlap(t *testing.T) {
	t.Run("singleton_after_group", func(t *testing.T) {
		g := newPlainGateStage(t)
		if _, res, err := g.grouped(t); err != nil || !res.Created {
			t.Fatalf("grouped reservation %+v: %v", res, err)
		}
		if _, err := g.single(t, g.review, "notes"); !errors.Is(err, proof.ErrConflict) {
			t.Fatalf("singleton overlapping plain group: %v, want conflict", err)
		}
	})
	t.Run("restart_keeps_guard", func(t *testing.T) {
		g := newPlainGateStage(t)
		if _, res, err := g.grouped(t); err != nil || !res.Created {
			t.Fatalf("grouped reservation %+v: %v", res, err)
		}
		g.reopen(t)
		if _, err := g.single(t, g.manual, "docs"); !errors.Is(err, proof.ErrConflict) {
			t.Fatalf("singleton overlapping plain group after restart: %v, want conflict", err)
		}
	})
}

// An unmarked multi-consumer set keeps the semantics it had before the group marker. Task consumers still bind each
// receiver to its own witness, and are refused when fresh. Plain consumers keep the cross product of consumers and
// members, as every other caller's set does.
func TestUnmarkedMultiConsumerSetKeepsCrossProduct(t *testing.T) {
	t.Run("plain", func(t *testing.T) {
		g := newPlainGateStage(t)
		event, set := g.set(
			t,
			"unmarked",
			g.auth,
			g.manual,
			[]*proofConsumer{g.manual, g.review},
			[]string{"docs", "notes"},
		)
		res, err := g.runs.ReserveOrJoin(t.Context(), event, set)
		if err != nil || !res.Created {
			t.Fatalf("unmarked reservation %+v: %v", res, err)
		}
		wantBindings(t, g.bindings(t, res.Work.WorkID), map[string][]string{
			"manual": {"docs", "notes"},
			"review": {"docs", "notes"},
		})
	})
	t.Run("task", func(t *testing.T) {
		g := newGateStage(t)
		_, res, err := g.reserve(
			t,
			"unmarked",
			g.auth,
			g.manual,
			[]*proofConsumer{g.manual, g.review},
			[]string{"docs", "notes"},
		)
		if err != nil || !res.Created {
			t.Fatalf("unmarked task reservation %+v: %v", res, err)
		}
		wantBindings(t, g.bindings(t, res.Work.WorkID), map[string][]string{
			"manual": {"docs"},
			"review": {"notes"},
		})
		fresh := newGateStage(t)
		freshAuth := fresh.auth
		freshAuth.Fresh, freshAuth.FreshnessID = true, "invocation"
		fresh.refuse(t, "unmarked", freshAuth, fresh.review, []string{"docs", "notes"}, nil, proof.ErrForbidden)
	})
}

// A plain group is refused, and creates nothing, when it names another stage's group, names no stage, is fresh or
// unmeasured, or its receivers disagree on requirement, phase, task or witness.
func TestGroupedPlainStageRefusesMismatches(t *testing.T) {
	members := []string{"docs", "notes"}
	t.Run("other_stage_group", func(t *testing.T) {
		g := newPlainGateStage(t)
		other := g.auth.Access.Stage
		other.Stage = "other-stage"
		g.refuse(t, other.Key()+"/group/group", g.auth, g.review, members, nil, proof.ErrForbidden)
	})
	t.Run("no_stage", func(t *testing.T) {
		g := newPlainGateStage(t)
		staged := g.groupID()
		stageless := g.auth
		stageless.Access.Stage = proof.StageKey{}
		// Without a stage the stage snapshot is stale before the group check runs; either refusal keeps it out.
		g.refuse(t, staged, stageless, g.review, members, nil, proof.ErrForbidden, proof.ErrStale)
	})
	t.Run("fresh", func(t *testing.T) {
		g := newPlainGateStage(t)
		fresh := g.auth
		fresh.Fresh, fresh.FreshnessID = true, "invocation"
		g.refuse(t, g.groupID(), fresh, g.review, members, nil, proof.ErrForbidden)
	})
	t.Run("unmeasured", func(t *testing.T) {
		g := newPlainGateStage(t)
		unmeasured := func(set *proof.MemberSet) { set.Inputs.Unknowns = []string{"unmeasured toolchain"} }
		g.refuse(t, g.groupID(), g.auth, g.review, members, unmeasured, proof.ErrForbidden, proof.ErrInvalid)
	})
	t.Run("other_requirement", func(t *testing.T) {
		g := newPlainGateStage(t)
		other := proto.CloneOf(g.review)
		other.Requirement = "R8"
		g.refuse(t, g.groupID(), g.auth, other, members, nil, proof.ErrForbidden, proof.ErrInvalid)
	})
	t.Run("other_phase", func(t *testing.T) {
		g := newPlainGateStage(t)
		other := proto.CloneOf(g.review)
		other.Phase = "red"
		g.refuse(t, g.groupID(), g.auth, other, members, nil, proof.ErrForbidden, proof.ErrInvalid)
	})
	t.Run("task_on_one_receiver", func(t *testing.T) {
		g := newPlainGateStage(t)
		other := proto.CloneOf(g.review)
		other.Task, other.TaskVersion, other.TaskTry = "lint-task", 1, 1
		g.refuse(t, g.groupID(), g.auth, other, members, nil, proof.ErrForbidden, proof.ErrInvalid)
	})
	t.Run("witness_outside_members", func(t *testing.T) {
		g := newPlainGateStage(t)
		g.refuse(t, g.groupID(), g.auth, g.review, []string{"docs"}, nil, proof.ErrInvalid, proof.ErrForbidden)
	})
	t.Run("same_obligation_twice", func(t *testing.T) {
		g := newPlainGateStage(t)
		twin := proto.CloneOf(g.manual)
		g.refuse(t, g.groupID(), g.auth, twin, members, nil, proof.ErrInvalid, proof.ErrForbidden)
	})
}
