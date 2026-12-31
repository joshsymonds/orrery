package hostrelay

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/holder"
	"github.com/joshsymonds/vada/internal/protocol"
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
		{enginev1connect.DeliveryActProcedure, session, "agent"},
		{enginev1connect.DeliveryInspectProcedure, session, "agent"},
		{enginev1connect.DeliveryActProcedure, "other", ""},
		{enginev1connect.DeliveryControlProcedure, session, "agent"},
		{enginev1connect.SessionPlacementMoveProcedure, session, "agent"},
		{enginev1connect.DeliveryControlProcedure, "other", ""},
		{enginev1connect.SessionPlacementMoveProcedure, "other", ""},
		{vadav1connect.SchedulesCreateProcedure, session, "agent"},
		{vadav1connect.SchedulesRunNowProcedure, session, "agent"},
		{vadav1connect.SchedulesListProcedure, session, "agent"},
		{vadav1connect.SchedulesGetProcedure, session, "agent"},
		{vadav1connect.SchedulesUpdateProcedure, session, "agent"},
		{vadav1connect.SchedulesPauseProcedure, session, "agent"},
		{vadav1connect.SchedulesResumeProcedure, session, "agent"},
		{vadav1connect.SchedulesCancelProcedure, session, "agent"},
		{vadav1connect.SchedulesListProcedure, "other", ""},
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

// A node vouches for a schedule call from a tmux pane when its caller passes as the owner's own process, and for nothing a
// caller says of itself.
func TestForwardVouchesForPanes(t *testing.T) {
	t.Parallel()
	const pane, session = "%7", "conversation"
	refused := errors.New("refused")
	for name, tc := range map[string]struct {
		path, session, want string
		refusal             error
	}{
		"owner's pane":            {vadav1connect.SchedulesListProcedure, "", "agent", nil},
		"process of a session":    {vadav1connect.SchedulesListProcedure, "", "", refused},
		"call that names both":    {vadav1connect.SchedulesListProcedure, session, "", nil},
		"call that takes no pane": {enginev1connect.StepsStartStepProcedure, "", "", nil},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tc.path, nil)
		req.Header.Set(protocol.HeaderSession, tc.session)
		req.Header.Set(protocol.HeaderTmuxPane, pane)
		req.Header.Set(verifiedPane, pane)
		var got string
		sessionForwarder{
			next: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if direct := VerifiedPaneHost(r.Context(), r.Header, pane); direct != "" {
					t.Errorf("%s: verified as %q without the relay", name, direct)
				}
				got = VerifiedPaneHost(context.WithValue(r.Context(), hostKey{}, "agent"), r.Header, pane)
			}),
			authorize: func(_ context.Context, _, claimed string) error {
				if claimed != tc.session {
					t.Errorf("%s: authorized as %q", name, claimed)
				}
				return tc.refusal
			},
		}.ServeHTTP(httptest.NewRecorder(), req)
		if got != tc.want {
			t.Errorf("%s: verified on %q, want %q", name, got, tc.want)
		}
	}
}
