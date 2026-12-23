package store

import (
	jsonwire "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// TaskLinks groups contributions for one integration without making them start
// prerequisites of one another. Planner returns name prerequisites by title or
// T number. Stored links name them by resolved sequence.
type TaskLinks[T string | int64] struct {
	IntegrationGroup int64 `json:"integration_group"` //nolint:tagliatelle // Planner wire key.
	Requires         []T   `json:"requires"`
}

// ResolveIntegrationGroups converts labels local to one proposal to the first
// original member's sequence. That key survives splits and cannot collide with
// labels in a later turn. Older tasks cannot depend on a new title.
func ResolveIntegrationGroups(tasks []EpicTaskInput, highest int64) (map[int64]int64, error) {
	if !slices.ContainsFunc(tasks, func(t EpicTaskInput) bool { return t.IntegrationGroup != 0 }) {
		return map[int64]int64{}, nil
	}
	first := make(map[int64]int64)
	counts := make(map[int64]int)
	titles := make(map[string]int64)
	for i, t := range tasks {
		seq := highest + int64(i) + 1
		titles[t.Title] = seq
		label := t.IntegrationGroup
		if label < 0 {
			return nil, fmt.Errorf("%w: integration_group must be positive", ErrBadDependency)
		}
		if label > 0 {
			if counts[label] == 0 {
				first[label] = seq
			}
			counts[label]++
		}
	}
	graph := make(dependencyGraph, len(tasks))
	for i, t := range tasks {
		if counts[t.IntegrationGroup] == 1 {
			return nil, fmt.Errorf("%w: integration_group %d needs at least two tasks in this return",
				ErrBadDependency, t.IntegrationGroup)
		}
		seq := highest + int64(i) + 1
		task := &ChangeTask{Seq: seq, IntegrationGroup: first[t.IntegrationGroup]}
		for _, name := range t.DependsOn {
			if dep := titles[name]; dep != 0 && !taskRef.MatchString(name) {
				task.DependsOn = append(task.DependsOn, dep)
			}
		}
		graph[seq] = task
	}
	if err := graph.checkGroups(tasks, first, highest); err != nil {
		return nil, err
	}
	return first, nil
}

func (g dependencyGraph) checkGroups(tasks []EpicTaskInput, first map[int64]int64, highest int64) error {
	for i, task := range tasks {
		label := task.IntegrationGroup
		seq := first[label]
		if seq != highest+int64(i)+1 {
			continue
		}
		if err := g.checkCycle(seq); err != nil {
			return fmt.Errorf("%w: integration_group %d waits for itself. Separate the group or remove the wait: %w",
				ErrBadDependency, label, err)
		}
	}
	return nil
}

// Keep the original sequence encoding for independent tasks. Store joint
// membership with the prerequisites so copying a split parent's links is atomic.
func encodeTaskLinks(deps []int64, group int64) (string, error) {
	if group == 0 {
		return encodeSeqs(deps), nil
	}
	raw, err := jsonwire.Marshal(TaskLinks[int64]{IntegrationGroup: group, Requires: deps})
	if err != nil {
		return "", fmt.Errorf("encode task links: %w", err)
	}
	return string(raw), nil
}

func decodeTaskLinks(raw string) ([]int64, int64, error) {
	if !strings.HasPrefix(raw, "{") {
		deps, err := decodeSeqs(raw)
		return deps, 0, err
	}
	var links TaskLinks[int64]
	if err := jsonwire.Unmarshal([]byte(raw), &links, jsonwire.RejectUnknownMembers(true)); err != nil {
		return nil, 0, fmt.Errorf("decode task links: %w", err)
	}
	if links.IntegrationGroup <= 0 || links.Requires == nil ||
		slices.ContainsFunc(links.Requires, func(seq int64) bool { return seq <= 0 }) {
		return nil, 0, errors.New("invalid integration group or prerequisites")
	}
	if len(links.Requires) == 0 {
		links.Requires = nil
	}
	return links.Requires, links.IntegrationGroup, nil
}
