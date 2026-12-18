package registry_test

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
)

func TestPacksSelectCasesExactlyOnceInDeclarationOrder(t *testing.T) {
	t.Parallel()
	all := []journeys.Scenario{
		{Name: "delivery", Smoke: true, Groups: []string{"delivery", "proof"}},
		{Name: "lost", Sad: true, Groups: []string{"proof"}},
		{Name: "healthy", Groups: []string{"conversation"}},
	}
	for selector, want := range map[string][]string{
		"happy": {"delivery", "healthy"}, "sad": {"lost"}, "remaining": {"lost", "healthy"}, "all": {"delivery", "lost", "healthy"},
		"proof": {"delivery", "lost"}, "case-healthy": {"healthy"}, "case-lost": {"lost"},
		"case-proof": nil, "nothing": nil, "": nil,
	} {
		chosen, err := registry.Pack(all, selector)
		if (err == nil) != (want != nil) {
			t.Errorf("selection %q: %v", selector, err)
		}
		names := make([]string, 0, len(chosen))
		for _, c := range chosen {
			names = append(names, c.Name)
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s: got %v, want %v", selector, names, want)
		}
	}
	if _, err := registry.Pack(all[:1], "remaining"); err == nil {
		t.Fatal("empty pack accepted")
	}
}
