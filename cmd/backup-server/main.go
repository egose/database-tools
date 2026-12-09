package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/egose/database-tools/internal/backupserver"
)

var version = "localdev"

func main() {
	configPath, listenAddress, showVersion := backupserver.BindFlags(flag.CommandLine)
	flag.Parse()
	if *showVersion {
		fmt.Println("backup-server version:", version)
		return
	}
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := backupserver.Run(ctx, *configPath, *listenAddress); err != nil {
		fmt.Fprintln(os.Stderr, "backup-server:", err)
		os.Exit(1)
	}
}
