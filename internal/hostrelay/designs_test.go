package hostrelay

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestForwardDesignIdentity(t *testing.T) {
	t.Parallel()
	const session = "conversation"
	state := t.TempDir()
	dir, err := holder.SessionDir(filepath.Join(state, "holders"), session)
	if err != nil {
		t.Fatal(err)
	}
	if err = holder.PrepareDir(dir); err != nil {
		t.Fatal(err)
	}
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		t.Fatal(err)
	}
	const startField = 19
	start := strings.Fields(string(stat)[bytes.LastIndexByte(stat, ')')+1:])[startField]
	if err = holder.WritePids(
		filepath.Join(dir, holder.PidsName),
		holder.Pids{Child: os.Getpid(), ChildStart: start},
	); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claim := r.Header.Get(protocol.HeaderSession)
		if got := VerifiedSessionHost(r.Context(), r.Header, claim); got != "" {
			t.Error("ordinary connection verified", got)
		}
		ctx := context.WithValue(r.Context(), hostKey{}, "agent")
		w.Header().Set("Verified", VerifiedSessionHost(ctx, r.Header, claim))
	}))
	t.Cleanup(upstream.Close)
	socket := startForwardWith(
		t,
		ForwardConfig{Address: upstream.Listener.Addr().String(), StateDir: state, Secret: testSecret},
	)
	client := unixClient(t, socket)
	for _, tc := range []struct{ path, id, want string }{
		{enginev1connect.DesignsSubmitDesignsProcedure, session, "agent"},
		{enginev1connect.DesignsReadDesignProcedure, session, "agent"},
		{orreryv1connect.SchedulesCreateProcedure, session, "agent"},
		{orreryv1connect.SchedulesRunNowProcedure, session, "agent"},
		{orreryv1connect.SchedulesListProcedure, session, "agent"},
		{orreryv1connect.SchedulesGetProcedure, session, "agent"},
		{orreryv1connect.SchedulesUpdateProcedure, session, "agent"},
		{orreryv1connect.SchedulesPauseProcedure, session, "agent"},
		{orreryv1connect.SchedulesResumeProcedure, session, "agent"},
		{orreryv1connect.SchedulesCancelProcedure, session, "agent"},
		{orreryv1connect.SchedulesListProcedure, "other", ""},
		{enginev1connect.DesignsSubmitDesignsProcedure, "other", ""},
		{enginev1connect.DeliveryAgreeProcedure, session, ""},
	} {
		req, requestErr := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://forward"+tc.path, nil)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		req.Header.Set(protocol.HeaderSession, tc.id)
		req.Header.Set(verifiedSession, tc.id)
		resp, callErr := client.Do(req)
		if callErr != nil {
			t.Fatal(callErr)
		}
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if got := resp.Header.Get("Verified"); got != tc.want {
			t.Errorf("%+v got %q", tc, got)
		}
	}
}
