package blueprint

import (
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestAgreementDemonstrations(t *testing.T) {
	t.Parallel()
	const body = `{"blueprints":[{"id":"stage","revision":1,"title":"Performance","references":[{"path":"reference/stage.svg","commit":"1234567890123456789012345678901234567890"}],"scenarios":[{"id":"rest","stimulus":"P2 holds","expected":"Keep the countdown hidden","simulated":"chart","requirements":["R1"]},{"id":"mic","open":"Need a room measurement"}],"clarifications":["Decorative spark paths may vary"]}]}`
	var original, restored enginev1.EpicContract
	if err := protojson.Unmarshal([]byte(body), &original); err != nil {
		t.Fatal(err)
	}
	data, err := protojson.Marshal(&original)
	if err != nil {
		t.Fatal(err)
	}
	if err = protojson.Unmarshal(data, &restored); err != nil || !proto.Equal(&original, &restored) {
		t.Fatalf("lost accepted references on read: %v", err)
	}
}
