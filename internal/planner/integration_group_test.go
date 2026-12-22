package planner

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestIntegrationGroupRetainsStartDependencies(t *testing.T) {
	t.Parallel()
	a, b, c := validTask("open", "a.go"), validTask("close", "b.go"), validTask("types", "c.go")
	a.IntegrationGroup, b.IntegrationGroup = 3, 3
	a.DependsOn = []string{c.Title}
	raw, err := json.Marshal(map[string]any{"tasks": []*Task{&a, &b, &c}})
	if err != nil {
		t.Fatal(err)
	}
	ret, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if bad := checkEncodedPlan(raw, ret, false); len(bad) > 0 {
		t.Fatal(bad)
	}
	checkLines(t, checkPlan(ret, nil))
	tasks := planOf(ret).Tasks
	if tasks[0].IntegrationGroup != 3 || tasks[1].IntegrationGroup != 3 || tasks[2].IntegrationGroup != 0 ||
		len(tasks[0].DependsOn) != 1 || tasks[0].DependsOn[0] != c.Title || len(tasks[1].DependsOn) != 0 {
		t.Fatalf("lost joint handoff or invented a start wait: %s", raw)
	}
	if !strings.Contains(taskHead(store.ChangeTask{Seq: 9, IntegrationGroup: 7}), "group T7") {
		t.Fatal("missing group in recovery")
	}
}

func TestIntegrationGroupTypedDependencyInput(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		`{"integration_group":1}`, `{"requires":[]}`, `{"requires":[],"integration_group":0}`,
		`{"requires":[],"integration_group":"one"}`,
		`{"requires":[null],"integration_group":1}`, `{"requires":[],"integration_group":1,"other":2}`,
		`{"requires":[],"integration_group":1,"integration_group":2}`,
	} {
		var task Task
		readDependsOn(&task, bad)
		if task.DependsOnError == "" {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestIntegrationGroupNoCircularHandoff(t *testing.T) {
	t.Parallel()
	a, b, c, d := validTask("a", "a"), validTask("b", "b"), validTask("c", "c"), validTask("d", "d")
	a.IntegrationGroup, b.IntegrationGroup = 4, 4
	c.IntegrationGroup, d.IntegrationGroup = 7, 7
	a.DependsOn = []string{"c"}
	d.DependsOn = []string{"b"}
	if bad := checkPlan(Return{Tasks: []Task{a, b, c, d}}, nil); len(bad) == 0 {
		t.Fatal("two groups each wait for a sibling of the other")
	}
	d.DependsOn = nil
	checkLines(t, checkPlan(Return{Tasks: []Task{a, b, c, d}}, nil))
	if len(checkPlan(Return{Tasks: []Task{a, b, c}}, nil)) == 0 {
		t.Fatal("unpaired declaration")
	}
}
