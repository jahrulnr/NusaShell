package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	reporuntime "github.com/jahrulnr/nusashell/infrastructure/repository/runtime"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	serviceruntime "github.com/jahrulnr/nusashell/infrastructure/service/runtime"
)

// managedInvocation tells whether this process is one of the programs NusaShell
// provisions: named by the first argument, or on Windows by the launcher this
// binary was started as. main asks before it looks at anything else, because
// every argument after the command belongs to the program.
func managedInvocation(args []string) (string, []string, bool) {
	if runtime.GOOS == "windows" {
		if executable, err := os.Executable(); err == nil {
			if command, ok := launcherCommand(executable); ok {
				_ = os.Setenv("NUSASHELL_RUNTIME_DIR", filepath.Dir(filepath.Dir(executable)))
				return command, args, true
			}
		}
	}
	if len(args) > 0 {
		switch args[0] {
		case "python", "skill-python", "office2pdf":
			return args[0], args[1:], true
		}
	}
	return "", nil, false
}

func launcherCommand(executable string) (string, bool) {
	name := strings.ToLower(filepath.Base(executable))
	command, ok := reporuntime.Launchers[strings.TrimSuffix(name, ".exe")]
	return command, ok
}

// runManaged runs a program NusaShell provisions itself; the launchers in
// <storage.dir>/runtimes/bin call it.
func runManaged(command string, args []string) int {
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
	store := reporuntime.NewLocal(root)
	name, program := "Python", serviceruntime.NewPython(store, root)
	switch command {
	case "skill-python":
		program = serviceruntime.NewSkillPython(store, root)
		// Windows Python otherwise reads and prints in the machine's old code
		// page, so a script fails on text it handles elsewhere.
		if _, set := os.LookupEnv("PYTHONUTF8"); !set {
			_ = os.Setenv("PYTHONUTF8", "1")
		}
	case "office2pdf":
		name, program = "office2pdf", serviceruntime.NewOffice2PDF(store)
	}
	return admin.RunManaged(ctx, name, args, os.Stdin, os.Stdout, os.Stderr, program)
}
