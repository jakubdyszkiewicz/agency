package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"agency/internal/cli"
)

func main() {
	cli.ApplyLegacyEnv()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "agency:", err)
		os.Exit(1)
	}
}
