package main

import (
	"encoding/json"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
)

func query[T any](t *testing.T, fx *fixture, req connect.AnyRequest) *T {
	t.Helper()
	response, err := fx.WrapUnary(nil)(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	msg, ok := response.Any().(*T)
	if !ok {
		t.Fatalf("unexpected response %T", response.Any())
	}
	return msg
}

func localEntry(status *v1.HostStatusResponse) *v1.HostEntry {
	for _, host := range status.Hosts {
		if host.GetName() == "local" {
			return host
		}
	}
	return nil
}

func TestDiscovery(t *testing.T) {
	for range 2 {
		fx := newFixture(nil)
		for _, include := range []bool{false, true} {
			status := query[v1.HostStatusResponse](
				t,
				fx,
				connect.NewRequest(&v1.HostStatusRequest{IncludeCheckouts: include}),
			)
			if status.OwnerScope != strings.Repeat("a", 64) {
				t.Fatalf("owner %q", status.OwnerScope)
			}
			local := localEntry(status)
			if !local.GetReachable() {
				t.Fatal("local unreachable")
			}
			if !include {
				if len(local.Checkouts)+len(local.Folders) != 0 {
					t.Fatal("unexpected discovery")
				}
				continue
			}
			if len(local.Checkouts) != 2 || len(local.Folders) != 2 {
				t.Fatalf("local %v", local)
			}
			for i, repo := range []string{"vada", "atlas"} {
				dir := "/work/" + repo
				resolved := query[v1.ResolveProjectResponse](
					t,
					fx,
					connect.NewRequest(&v1.ResolveProjectRequest{Host: "local", Dir: dir}),
				)
				if resolved.Dir != dir || resolved.RepositoryId != repo || local.Folders[i] != dir ||
					local.Checkouts[i].Dir != dir ||
					local.Checkouts[i].RepositoryId != repo {
					t.Fatalf("inconsistent %v %v", local, resolved)
				}
			}
		}
	}
}

func TestRemap(t *testing.T) {
	fx := newFixture(nil)
	for _, wire := range []string{
		`{"op":"seed","rows":[{"host":"local","project":"/work/vada"}]}`,
		`{"op":"discovery","ownerScope":"second","checkouts":[{"dir":"/work/vada","repositoryId":"atlas"}]}`,
	} {
		var cmd command
		if err := json.Unmarshal([]byte(wire), &cmd); err != nil {
			t.Fatal(err)
		}
		if _, ok := fx.control(cmd); !ok {
			t.Fatal(cmd)
		}
	}
	status := query[v1.HostStatusResponse](t, fx, connect.NewRequest(&v1.HostStatusRequest{IncludeCheckouts: true}))
	sessions := query[v1.ListHeadlessResponse](t, fx, connect.NewRequest(&v1.ListHeadlessRequest{}))
	var repository string
	for _, checkout := range localEntry(status).GetCheckouts() {
		if checkout.GetDir() == "/work/vada" {
			repository = checkout.GetRepositoryId()
			break
		}
	}
	if status.OwnerScope != "second" || repository != "atlas" || len(sessions.Sessions) == 0 ||
		sessions.Sessions[0].RepositoryId != "vada" {
		t.Fatalf("remap %v %v", status, sessions)
	}
}
