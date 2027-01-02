package admin

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/jahrulnr/nusashell/infrastructure/service/toolinstall"
)

// pluginRuntime shows a runtime plugin servers start with and, with --install,
// installs it after the owner read what that changes. It needs no data
// directory and no running server.
func pluginRuntime(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("plugin runtime", flag.ContinueOnError)
	fs.SetOutput(stderr)
	install := fs.Bool("install", false, "install it when it is missing")
	yes := fs.Bool("yes", false, "install without confirmation")
	asJSON := fs.Bool("json", false, "JSON output")
	var pos []string
	for rest := args; ; rest = fs.Args()[1:] {
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
	}
	if len(pos) != 1 {
		fmt.Fprint(stderr, pluginUsage)
		return 2
	}
	ctx := context.Background()
	tools := toolinstall.New()
	offer, err := tools.Offer(ctx, pos[0])
	if err != nil {
		printErr(stderr, fmt.Errorf("%s: %w; NusaShell offers node and uv", pos[0], err))
		return 2
	}
	if *install && !offer.Installed && offer.CanInstall {
		for _, step := range offer.Steps {
			fmt.Fprintln(stderr, "- "+step)
		}
		if !*yes {
			file, ok := stdin.(*os.File)
			if !ok || !term.IsTerminal(int(file.Fd())) {
				fmt.Fprintln(stderr, "Nothing was installed. Add --yes to go on without a question.")
				return 1
			}
			fmt.Fprintf(stderr, "Install %s? [y/N] ", offer.Title)
			line, _ := bufio.NewReader(stdin).ReadString('\n')
			if answer := strings.ToLower(strings.TrimSpace(line)); answer != "y" && answer != "yes" {
				fmt.Fprintln(stderr, "Nothing was installed.")
				return 1
			}
		}
		if offer, err = tools.Install(ctx, pos[0]); err != nil {
			printErr(stderr, err)
			return 1
		}
	}
	switch {
	case *asJSON:
		raw, _ := json.MarshalIndent(offer, "", "  ")
		fmt.Fprintln(stdout, string(raw))
	case offer.Installed:
		fmt.Fprintf(stdout, "%s %s is installed\n", offer.Title, offer.Version)
	case offer.CanInstall:
		fmt.Fprintf(stdout, "%s is not installed. nusashell plugin runtime %s --install gets it through %s.\n", offer.Title, offer.Tool, offer.Method)
	default:
		fmt.Fprintf(stdout, "%s is not installed. %s %s\n", offer.Title, offer.Guide, offer.GuideURL)
	}
	if *install && !offer.Installed {
		return 1
	}
	return 0
}
