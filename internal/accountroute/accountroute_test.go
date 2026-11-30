package accountroute

import "testing"

// routePins returns the pins the resolver tests use: one on /home/ada/Work and a deeper one on /home/ada/Work/globex.
func routePins() []Pin {
	return []Pin{
		{Dir: "/home/ada/Work", Account: "acme", Created: 1},
		{Dir: "/home/ada/Work/globex", Account: "globex", Created: 2},
	}
}

func TestAccountRouteResolve(t *testing.T) {
	const defaultAccount = "personal"
	tests := []struct {
		name string
		dir  string
		want Resolution
	}{
		{
			"deeper pin wins over the pin above it",
			"/home/ada/Work/globex/api",
			Resolution{Account: "globex", Pin: "/home/ada/Work/globex"},
		},
		{
			"pin's own directory",
			"/home/ada/Work/globex",
			Resolution{Account: "globex", Pin: "/home/ada/Work/globex"},
		},
		{
			"pin above holds a sibling",
			"/home/ada/Work/acme",
			Resolution{Account: "acme", Pin: "/home/ada/Work"},
		},
		{
			"sibling by prefix only is the default",
			"/home/ada/Workshop",
			Resolution{Account: defaultAccount},
		},
		{
			"unrelated directory is the default",
			"/home/ada/Personal/notes",
			Resolution{Account: defaultAccount},
		},
	}
	inOrder := routePins()
	reversed := routePins()
	reversed[0], reversed[1] = reversed[1], reversed[0]
	orders := map[string][]Pin{
		"pins in order": inOrder,
		"pins reversed": reversed,
	}
	for orderName, pins := range orders {
		for _, tt := range tests {
			t.Run(orderName+"/"+tt.name, func(t *testing.T) {
				if got := Resolve(pins, defaultAccount, tt.dir); got != tt.want {
					t.Errorf("Resolve(%s) = %+v, want %+v", tt.dir, got, tt.want)
				}
			})
		}
	}
}

func TestAccountRouteNoDefault(t *testing.T) {
	for _, dir := range []string{"/home/ada/Workshop", "/home/ada/Personal/notes"} {
		if got := Resolve(routePins(), "", dir); got != (Resolution{}) {
			t.Errorf("Resolve(%s) with no default = %+v, want the caller's own login with no pin", dir, got)
		}
	}
	want := Resolution{Account: "acme", Pin: "/home/ada/Work"}
	if got := Resolve(routePins(), "", "/home/ada/Work/acme"); got != want {
		t.Errorf("Resolve(/home/ada/Work/acme) with no default = %+v, want the pin's account", got)
	}
}

func TestAccountRouteClean(t *testing.T) {
	accepted := []string{"/", "/home/ada/Work", "/home/ada/Work/globex/api"}
	refused := []string{
		"",
		"home/ada/Work",
		"./home/ada/Work",
		"/home/ada/Work/",
		"/home/ada/../ada",
		"/home//ada",
		"/home/ada/.",
	}
	for _, dir := range accepted {
		if err := Clean(dir); err != nil {
			t.Errorf("Clean(%q) = %v, want nil", dir, err)
		}
	}
	for _, dir := range refused {
		if err := Clean(dir); err == nil {
			t.Errorf("Clean(%q) = nil, want an error", dir)
		}
	}
}

func TestAccountRouteHolds(t *testing.T) {
	tests := []struct {
		pinDir, dir string
		want        bool
	}{
		{"/home/ada/Work", "/home/ada/Work", true},
		{"/home/ada/Work", "/home/ada/Work/acme", true},
		{"/home/ada/Work", "/home/ada/Workshop", false},
		{"/home/ada/Work", "/home/ada", false},
		{"/home/ada/Work/globex", "/home/ada/Work", false},
		{"/", "/", true},
		{"/", "/home/ada/Work", true},
	}
	for _, tt := range tests {
		if got := Holds(tt.pinDir, tt.dir); got != tt.want {
			t.Errorf("Holds(%q, %q) = %v, want %v", tt.pinDir, tt.dir, got, tt.want)
		}
	}
}
