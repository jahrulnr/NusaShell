package admin

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	apphooks "github.com/jahrulnr/nusashell/application/hooks"
	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
	"golang.org/x/term"
)

const pluginHooksUsage = `usage: ` + CLIName + ` plugin hooks <allow|block> <name@marketplace> [--yes] [--json]

A plugin's hooks stay off until the owner allows them (ADR-0023 §9).
  allow <name@marketplace> [--yes]   show every command, then allow them
  block <name@marketplace>           stop the plugin's hooks from running
`

// pluginHooks answers whether a plugin's hooks may run (ADR-0023 §9): allow
// prints every command the plugin wants to run, asks, and records the answer
// for the package content the owner saw; block withdraws it.
func pluginHooks(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, pluginHooksUsage)
		return 2
	}
	op := args[0]
	switch op {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, pluginHooksUsage)
		return 0
	case "allow", "block":
	default:
		fmt.Fprintf(stderr, "%s: unknown plugin hooks command %q\n", CLIName, op)
		fmt.Fprint(stderr, pluginHooksUsage)
		return 2
	}
	fs := flag.NewFlagSet("plugin hooks "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, pluginHooksUsage) }
	asJSON := fs.Bool("json", false, "JSON output")
	yes := fs.Bool("yes", false, "allow without confirmation")
	var pos []string
	rest := args[1:]
	for {
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(pos) != 1 {
		fmt.Fprint(stderr, pluginHooksUsage)
		return 2
	}
	id, err := valueobject.ParsePluginID(pos[0])
	if err != nil {
		printErr(stderr, err)
		return 2
	}
	b, err := LoadBoot(false)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = b.Close() }()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(b.cfg.Storage.Dir, "nusashell.db"), migration.Files)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer db.Close()
	files := repoplugin.New(db, filepath.Join(b.cfg.Storage.Dir, "plugins"))
	app := newPluginApp(files, b)
	writeJSON := func(v any) {
		raw, _ := json.MarshalIndent(v, "", "  ")
		fmt.Fprintln(stdout, string(raw))
	}
	switch op {
	case "allow":
		// The commands are printed before the question: the owner allows what
		// they read, and the digest of this package is what the answer holds
		// for (ADR-0023 §9). With --json stdout carries the view alone, so
		// the list, the question, and a declined answer go to stderr.
		askOut := stdout
		if *asJSON {
			askOut = stderr
		}
		view, err := app.Get(ctx, id)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		// A plugin with nothing to allow is never asked about: the refusal
		// comes from AllowHooks itself, whether or not there is a terminal
		// and whether or not --yes was given.
		nothing := view.Hooks == nil || len(view.Hooks.Items) == 0
		digest := ""
		if !nothing {
			digest = view.Hooks.Digest
			fmt.Fprintf(askOut, "%s wants to run these commands during every thread's turn. They run as you, with no sandbox.\n", id)
			for _, hook := range view.Hooks.Items {
				fmt.Fprintf(askOut, "  %s\n", pluginHookLine(hook))
			}
		}
		if !nothing && !*yes {
			file, ok := stdin.(*os.File)
			if !ok || !term.IsTerminal(int(file.Fd())) {
				// The same exit code `plugin enable` uses for the same
				// refusal; the list above stays on screen for the script log.
				fmt.Fprintln(stderr, CLIName+": plugin hooks allow needs --yes when stdin is not a terminal")
				return 2
			}
			fmt.Fprint(askOut, "Allow? [y/N] ")
			line, _ := bufio.NewReader(stdin).ReadString('\n')
			if answer := strings.ToLower(strings.TrimSpace(line)); answer != "y" && answer != "yes" {
				fmt.Fprintln(askOut, "not allowed")
				return 1
			}
		}
		updated, err := app.AllowHooks(ctx, id, digest)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if *asJSON {
			writeJSON(updated)
			return 0
		}
		printPluginHooks(stdout, updated.Hooks, "")
	case "block":
		updated, err := app.StopHooks(ctx, id)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if *asJSON {
			writeJSON(updated)
			return 0
		}
		printPluginHooks(stdout, updated.Hooks, "")
	}
	return 0
}

// pluginHookLine renders one hook command the way the CLI lists it:
// "PreToolUse [Write|Edit]  <command>", with no matcher shown for a hook that
// names none (or matches every call as "*").
func pluginHookLine(hook apphooks.Hook) string {
	line := hook.Event
	if hook.Matcher != "" && hook.Matcher != "*" {
		line += " [" + hook.Matcher + "]"
	}
	return line + "  " + hook.Command
}

// printPluginHooks writes a plugin's hooks in the CLI's shape: the state
// line, one line per command, and the parts the documents declare but
// NusaShell does not use.
func printPluginHooks(stdout io.Writer, hooks *appplugin.HooksView, indent string) {
	if hooks == nil {
		return
	}
	state := hooks.State
	if hooks.Problem != "" {
		state += " — " + hooks.Problem
	}
	fmt.Fprintf(stdout, "%shooks: %s\n", indent, state)
	for _, hook := range hooks.Items {
		fmt.Fprintf(stdout, "%s  %s\n", indent, pluginHookLine(hook))
	}
	for _, ignored := range hooks.Ignored {
		fmt.Fprintf(stdout, "%s  not used: %s — %s\n", indent, ignored.Where, ignored.Why)
	}
}
