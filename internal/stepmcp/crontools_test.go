package stepmcp

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/vada/internal/gen/orrery/engine/v1"
)

type cronReply string

func (r cronReply) CronCall(
	context.Context, *connect.Request[v1.CronCallRequest],
) (*connect.Response[v1.CronCallResponse], error) {
	return connect.NewResponse(&v1.CronCallResponse{Reason: string(r)}), nil
}

func TestCronToolRecognizesCurrentAndLegacyReplies(t *testing.T) {
	t.Parallel()
	const (
		detail   = " refused this call, so nothing was scheduled or canceled: the id is empty."
		canceled = " canceled job cron-12345678; it will not fire again."
		list     = "This session's Vada cron jobs:\ncron-12345678  prompt \"orrery refused this call\""
	)
	for _, tc := range []struct {
		tool, input, reason, want string
		refused                   bool
	}{
		{"CronDelete", "{}", "Vada" + detail, "Vada" + detail, true},
		{"CronDelete", "{}", "orrery" + detail, "Vada" + detail, true},
		{"CronDelete", `{"id":"cron-12345678"}`, "Vada" + canceled, "Vada" + canceled, false},
		{"CronDelete", `{"id":"cron-12345678"}`, "orrery" + canceled, "orrery" + canceled, false},
		{"CronList", "{}", list, list, false},
	} {
		got, err := cronCall(t.Context(), cronReply(tc.reason), tc.tool, tc.input)
		if err != nil || got.IsError != tc.refused || len(got.Content) != 1 || got.Content[0].Text != tc.want {
			t.Errorf("reply %q gave %+v, err %v, want text %q and IsError %t", tc.reason, got, err, tc.want, tc.refused)
		}
	}
}
