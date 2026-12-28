package stepmcp

import (
	"encoding/json"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestEngineerInspectSchema(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"Engineer", "Director", "Implementer", "Shipper", "Reviewer", discoveryRole, materialityRole, experimentRole} {
		raw, err := requestSchema(&v1.InspectRequest{}, role)
		if err != nil {
			t.Fatal(err)
		}
		var inspect choiceSchema
		if err = json.Unmarshal(raw, &inspect); err != nil {
			t.Fatal(err)
		}
		for _, part := range []string{"pressure", "verification"} {
			want := role == "Engineer" || role == "Shipper" && part == "verification"
			if slices.Contains(inspect.Properties["part"].Enum, part) != want {
				t.Errorf("incorrect %s access for %s", part, role)
			}
		}
	}
}
