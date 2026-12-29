package server

import (
	"testing"

	"github.com/joshsymonds/vada/internal/store"
)

// TestPromptClientPromptItemCarriesTheSendingClient checks that a session's prompt item carries the client of the
// request that sent its prompt: vada-android for a prompt sent from the phone, and "vada web", which is no phone
// client, for a prompt sent from Vada web.
func TestPromptClientPromptItemCarriesTheSendingClient(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "prompt sent from the phone carries vada-android",
			payload: `{"text":"fix the build","promptId":"p1","client":"vada-android"}`,
			want:    "vada-android",
		},
		{
			name:    "Vada web prompt keeps its vada web client header",
			payload: `{"text":"fix the build","promptId":"p2","client":"vada web"}`,
			want:    "vada web",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok, err := sessionItem(store.EngineEvent{
				Seq: 1, Kind: store.EventEnginePrompt, At: 100, Payload: tt.payload,
			})
			if err != nil || !ok {
				t.Fatalf("sessionItem ok = %v, err = %v, want a prompt item", ok, err)
			}
			if got.GetKind() != "prompt" || got.GetClient() != tt.want {
				t.Fatalf("item kind %q client %q, want kind %q client %q",
					got.GetKind(), got.GetClient(), "prompt", tt.want)
			}
		})
	}
}
