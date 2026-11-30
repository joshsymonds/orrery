// Command doccites reports each Go symbol docs/ cites that no package declares (see doccites.Check), run from the
// repository's root. It prints each broken cite and exits 1 when there is one.
package main

import (
	"fmt"
	"os"

	"github.com/joshsymonds/orrery/internal/doccites"
)

func main() {
	packages, err := doccites.Load(".")
	if err != nil {
		fmt.Fprintf(os.Stderr, "doccites: %v\n", err)
		os.Exit(1)
	}
	broken, err := doccites.Check(".", "docs", packages)
	if err != nil {
		fmt.Fprintf(os.Stderr, "doccites: %v\n", err)
		os.Exit(1)
	}
	for _, cite := range broken {
		fmt.Fprintf(os.Stderr, "%s\n", cite)
	}
	if len(broken) > 0 {
		fmt.Fprintf(os.Stderr, "doccites: %d cite(s) name a symbol no package declares; cite what it became\n",
			len(broken))
		os.Exit(1)
	}
	fmt.Println("doccites: every cited Go symbol in docs/ is declared")
}
