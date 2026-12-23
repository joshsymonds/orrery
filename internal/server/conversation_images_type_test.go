package server

import "testing"

func TestImageMediaType(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"a.png": "image/png", "a.PNG": "image/png", "a.jpg": "image/jpeg", "a.jpeg": "image/jpeg",
		"a.gif": "image/gif", "a.webp": "image/webp", "a.svg": "", "a.txt": "", "a": "", "": "",
	} {
		if got := imageMediaType(name); got != want {
			t.Errorf("imageMediaType(%q) = %q, want %q", name, got, want)
		}
	}
}
