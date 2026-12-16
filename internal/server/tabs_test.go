package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
)

func TestTabsSharedStrip(t *testing.T) {
	t.Parallel()
	cfg := server.Config{
		Logins: []string{allowedLogin, otherLogin},
		Tmux:   newTmuxClient(t),
		Push:   newPushStore(t),
		TabDir: t.TempDir(),
	}
	start := func() string {
		handler, err := server.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		return srv.URL
	}
	url := start()
	layout := func(login string, before, after, want []*v1.SharedTab) {
		t.Helper()
		client := orreryv1connect.NewTabsClient(
			&http.Client{Transport: headerTransport{base: http.DefaultTransport, login: login}},
			url,
		)
		reply, err := client.Sync(t.Context(), connect.NewRequest(&v1.TabsSyncRequest{Before: before, After: after}))
		if err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(reply.Msg, &v1.TabsSyncResponse{Tabs: want}) {
			t.Fatalf("got %v, want %v", reply.Msg, want)
		}
	}
	first := &v1.SharedTab{Id: "first", Window: "desktop", Targets: []*v1.TabTarget{{Session: "one"}}}
	second := &v1.SharedTab{Id: "copy", Window: "desktop", Targets: []*v1.TabTarget{{Session: "one"}, {Session: "two"}}}
	phone := &v1.SharedTab{Id: "phone", Targets: []*v1.TabTarget{{Session: "three"}}}
	initial := []*v1.SharedTab{first, second}
	reordered := []*v1.SharedTab{second, first}
	combined := []*v1.SharedTab{second, first, phone}
	final := []*v1.SharedTab{second, phone}
	layout(allowedLogin, nil, initial, initial)
	client := orreryv1connect.NewTabsClient(
		&http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}},
		url,
	)
	duplicate := &v1.SharedTab{Id: "existing-phone-reader", Targets: first.GetTargets()}
	response, err := client.Sync(
		t.Context(),
		connect.NewRequest(&v1.TabsSyncRequest{Initial: true, After: []*v1.SharedTab{duplicate}}),
	)
	if err != nil || !proto.Equal(response.Msg, &v1.TabsSyncResponse{Tabs: initial}) {
		t.Fatalf("initial import: %v, %v", response, err)
	}
	_, err = client.Sync(t.Context(), connect.NewRequest(&v1.TabsSyncRequest{After: []*v1.SharedTab{first, first}}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("duplicate identity: %v", err)
	}

	layout(allowedLogin, initial, reordered, reordered)
	layout(allowedLogin, initial, []*v1.SharedTab{first, second, phone}, combined)
	layout(allowedLogin, combined, final, final)
	layout(allowedLogin, initial, initial, final)
	url = start()
	layout(allowedLogin, nil, nil, final)
	layout(otherLogin, nil, nil, nil)
	layout(allowedLogin, final, nil, nil)
	layout(allowedLogin, nil, nil, nil)
}
