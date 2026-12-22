package suite

import (
	"slices"
	"testing"
)

func TestFleetCutCountsSupportingWork(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("delivery-interruption", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range cases {
		for _, check := range []string{"warden-work", "all-model-work"} {
			if !slices.Contains(sc.Required, check) {
				t.Errorf("%s missing %s", sc.Name, check)
			}
		}
	}
}
