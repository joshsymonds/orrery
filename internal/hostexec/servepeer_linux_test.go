package hostexec

import "testing"

func TestDeliveryUnmanagedPeerRequiresSharedLauncher(t *testing.T) {
	t.Parallel()
	const group = "0::/user.slice/session.scope\n"
	if !publicServiceGroup(group, group, true) || publicServiceGroup(group, group, false) ||
		publicServiceGroup(group, "0::/user.slice/model.scope\n", true) || publicServiceGroup("", "", true) {
		t.Fatal("an unmanaged serve must be launched alongside the controller")
	}
}

func TestDeliveryManagedPeerRequiresServeUnit(t *testing.T) {
	t.Parallel()
	const controller = "0::/user.slice/user@1000.service/app.slice/orreryd.service\n"
	for _, tc := range []struct {
		peer string
		want bool
	}{
		{"0::/user.slice/user@1000.service/app.slice/orrery-serve.service\n", true},
		{controller, false},
		{"0::/user.slice/user@1000.service/app.slice/session.scope\n", false},
		{"0::/user.slice/user@1000.service/app.slice/session.scope/orrery-serve.service\n", false},
		{"0::/user.slice/user@1001.service/app.slice/orrery-serve.service\n", false},
		{"", false},
	} {
		if got := publicServiceGroup(controller, tc.peer, true); got != tc.want {
			t.Errorf("%q: admitted = %v, want %v", tc.peer, got, tc.want)
		}
	}
}
