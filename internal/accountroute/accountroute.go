// Package accountroute holds the rules that choose the LLM account a request uses: the pin that holds its directory, the
// longest holding pin first, and otherwise the default account. Its functions read no store and no clock, so the
// gateway, orreryd and orrery serve answer from one set of rules.
package accountroute

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Pin is a directory pin as the rules read it: the directory it is on, the account it sends to, and when it was put, in
// unix seconds.
type Pin struct {
	Dir     string
	Account string
	Created int64
}

// Resolution is the account a directory uses and the pin that chose it.
type Resolution struct {
	// Account is the account the directory's requests use; empty for the caller's own login.
	Account string

	// Pin is the directory of the pin that holds the directory; empty when the default account holds it.
	Pin string
}

// Clean returns nil only for an absolute, clean directory: one that starts with /, has no empty, . or .. segment and
// has no trailing slash, except that / itself is clean.
func Clean(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("directory %q is not absolute", dir)
	}
	if clean := filepath.Clean(dir); clean != dir {
		return fmt.Errorf("directory %q is not clean; its clean form is %q", dir, clean)
	}
	return nil
}

// Holds reports whether a pin on one directory holds another directory: the other is the pin's own directory or lies
// under it by whole path segments. Both directories are expected to be clean, as Clean accepts them.
func Holds(pinDir, dir string) bool {
	if dir == pinDir {
		return true
	}
	prefix := pinDir
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return strings.HasPrefix(dir, prefix)
}

// Resolve returns the account of the longest pin in pins that holds the directory, with that pin's directory as Pin.
// When no pin holds the directory, it returns the default account with an empty Pin. The directory is expected to be
// clean, as Clean accepts it.
func Resolve(pins []Pin, defaultAccount, dir string) Resolution {
	best := -1
	for i, p := range pins {
		if !Holds(p.Dir, dir) {
			continue
		}
		if best < 0 || len(p.Dir) > len(pins[best].Dir) {
			best = i
		}
	}
	if best < 0 {
		return Resolution{Account: defaultAccount}
	}
	return Resolution{Account: pins[best].Account, Pin: pins[best].Dir}
}
