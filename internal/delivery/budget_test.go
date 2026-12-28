package delivery

import (
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestSchedulingBudgetOverride(t *testing.T) {
	f := newCaptureFixture(t)
	f.shell(t, `echo '{"activate":"host","scheduling":{"hosts":[{"host":"a"}],"budgetMicros":1000000}}' > .orrery.json
git add .orrery.json
git commit -qm recipe`)
	for policy, want := range map[string]int64{`{}`: 1000000, `{"budgetMicros":0}`: 0} {
		var req, decoded v1.ControlRequest
		input := `{"environment":{"recipe":".orrery.json","scheduling":` + policy + `}}`
		if err := protojson.Unmarshal([]byte(input), &req); err != nil {
			t.Fatal(err)
		}
		data, err := protojson.Marshal(&req)
		if err != nil {
			t.Fatal(err)
		}
		if err = protojson.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		r, err := sourceRecipe(t.Context(), f.repo, decoded.GetEnvironment())
		if err != nil {
			t.Fatal(err)
		}
		if got := r.GetScheduling().GetBudgetMicros(); got != want {
			t.Errorf("override %s gives %d, want %d", policy, got, want)
		}
	}
}
