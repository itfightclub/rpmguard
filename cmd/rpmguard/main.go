package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	// Add internal package imports once their APIs exist.
)

// parse flags, choose a checker, coordinate the work, and print the report.
// Keep repository parsing out of main.

func main() {
	ctx := context.Background()

	_ = ctx // Replace as the CLI flow takes shape.
	_ = flag.String("repo", "", "Repository URL or local directory")
	_ = flag.String("format", "text", "Output format: text or json")

	fmt.Fprintln(os.Stderr, "rpmguard: not implemented")
	os.Exit(2)

	// potential function something like: run(ctx, repoRoot, format) error
}
