// Command ik is the interactive terminal UI for InfraKitchen.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/rustyrien/ikctl/internal/ik"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := ik.Execute(ctx, ik.IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr}, os.Args[1:])
	stop()
	os.Exit(code)
}
