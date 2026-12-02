// Command dev-trust keeps an agent's delivery inside the trust loop: it checks
// the project, runs its drivers, and writes the evidence package.
package main

import (
	"fmt"
	"os"

	"github.com/lutian/dev-trust/internal/cli"
)

func main() {
	if err := cli.RunTrust(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(cli.ExitCode(err))
	}
}
