// checkprices validates a candidate price table against the bundled catalog.
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/daemonx666/code-speed/internal/pricing"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: checkprices CANDIDATE.json")
		os.Exit(2)
	}
	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	version, changed, err := pricing.CheckBundledUpdate(data, time.Now())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "Bundled price table v%d, upstream v%d\n", pricing.Bundled.Version, version)
	fmt.Println(changed)
}
