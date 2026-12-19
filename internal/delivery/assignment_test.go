package delivery

import "testing"

func TestAssignedPrincipals(t *testing.T) {
	c := Claim{Authors: []string{"a", "b"}, Reviewers: []string{"c", "d"}}
	if !c.Assigned("d") || c.Assigned("b") || c.Assigned("other") {
		t.Fatal("author or unassigned principal could review")
	}
	cloned := c.Clone()
	cloned.Authors[0], cloned.Authors[1] = "b", "a"
	cloned.Reviewers[0], cloned.Reviewers[1] = "d", "c"
	if !c.Equal(cloned) || c.Authors[0] != "a" || c.Reviewers[0] != "c" {
		t.Fatal("order changed identity or slices were shared")
	}
	for _, bad := range [][]string{nil, {"a", "a"}, {"a", " "}, {"a", " b"}, {"a", "b "}, {"a", "c"}} {
		changed := c
		changed.Authors = bad
		if changed.ValidAssignment() || changed.Assigned("d") || changed.Equal(c) {
			t.Errorf("accepted authors %q", bad)
		}
	}
	cloned.Reviewers[1] = "another"
	if c.Equal(cloned) {
		t.Fatal("different assignments are equal")
	}
}
