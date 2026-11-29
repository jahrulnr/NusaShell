package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	reporuntime "github.com/jahrulnr/nusashell/infrastructure/repository/runtime"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	serviceruntime "github.com/jahrulnr/nusashell/infrastructure/service/runtime"
)

func runPython(args []string) int {
	root := os.Getenv("NUSASHELL_RUNTIME_DIR")
	if root == "" {
		cfg, _, err := admin.LoadConfig(true)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		lease, err := admin.AcquireStorageLease(&cfg, storagelease.RoleStorageCLI)
		if err != nil {
			fmt.Fprintln(os.Stderr, admin.CLIName+":", err)
			return 1
		}
		defer func() { _ = lease.Close() }()
		root = filepath.Join(cfg.Storage.Dir, "runtimes")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return admin.Python(ctx, args, os.Stdin, os.Stdout, os.Stderr, serviceruntime.NewPython(reporuntime.NewLocal(root), root))
}
