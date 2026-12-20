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

	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	"github.com/jahrulnr/nusashell/migration"
	"golang.org/x/term"
)

const pluginUsage = `usage: ` + CLIName + ` plugin <list|show|install|enable|disable|uninstall|update|config|marketplace> [flags]

Plugins packaged for Claude Code, Codex, Cursor, or Agent Plugins.
  list [--json]
  show <name@marketplace> [--json]
  install <dir|git-url> [--ref R] [--sha S] [--path subdir] [--json]
  enable <name@marketplace> [--yes]
  disable <name@marketplace>
  uninstall <name@marketplace> [--keep-data]
  update <name@marketplace> [--json]
  config <name@marketplace> [KEY=VALUE …] [--unset KEY]…
  marketplace add <dir|git-url> [--ref R] [--path subdir] [--json]
  marketplace list [--json]
  marketplace show <name> [--json]
  marketplace refresh <name>
  marketplace remove <name>
A direct install uses marketplace "direct". New plugins are disabled.
`

type repeatStrings []string

func (r *repeatStrings) String() string { return strings.Join(*r, ",") }
func (r *repeatStrings) Set(v string) error {
	*r = append(*r, v)
	return nil
}

// Plugin manages installed plugins.
func Plugin(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, pluginUsage)
		return 2
	}
	op := args[0]
	switch op {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, pluginUsage)
		return 0
	case "marketplace":
		return pluginMarketplace(args[1:], stdout, stderr)
	case "list", "show", "install", "enable", "disable", "uninstall", "update", "config":
	default:
		fmt.Fprintf(stderr, "%s: unknown plugin command %q\n", CLIName, op)
		fmt.Fprint(stderr, pluginUsage)
		return 2
	}
	fs := flag.NewFlagSet("plugin "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, pluginUsage) }
	asJSON := fs.Bool("json", false, "JSON output")
	ref := fs.String("ref", "", "git branch or tag")
	sha := fs.String("sha", "", "git commit")
	subdir := fs.String("path", "", "plugin subdirectory in the repository")
	yes := fs.Bool("yes", false, "enable without confirmation")
	keepData := fs.Bool("keep-data", false, "keep plugin data")
	var unset repeatStrings
	fs.Var(&unset, "unset", "remove a plugin config key")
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
	wantPos := 1
	if op == "list" {
		wantPos = 0
	}
	if len(pos) != wantPos && !(op == "config" && len(pos) >= 1) {
		fmt.Fprint(stderr, pluginUsage)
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
	app := appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files, Fetcher: serviceplugin.NewFetcher(), Secrets: b.Secrets()})
	writeJSON := func(v any) {
		raw, _ := json.MarshalIndent(v, "", "  ")
		fmt.Fprintln(stdout, string(raw))
	}
	printView := func(v appplugin.View) {
		if *asJSON {
			writeJSON(v)
			return
		}
		state := "disabled"
		if v.Enabled {
			state = "enabled"
		}
		fmt.Fprintf(stdout, "%s  %s  %s  %s\n", v.ID, state, v.Format, v.Version)
		if v.Description != "" {
			fmt.Fprintf(stdout, "  %s\n", v.Description)
		}
		if v.Problem != "" {
			fmt.Fprintf(stdout, "  problem: %s\n", v.Problem)
		}
		c := v.Components
		fmt.Fprintf(stdout, "  components: %d skills, %d commands, %d agents, %d hooks, %d MCP servers\n", len(c.Skills), len(c.Commands), len(c.Agents), len(c.Hooks), len(c.MCPServers))
		if op == "show" {
			lines := []struct {
				name  string
				items []string
			}{{"skills", c.Skills}, {"commands", c.Commands}, {"agents", c.Agents}, {"hooks", c.Hooks}, {"userConfig", c.UserConfig}, {"unsupported", c.Unsupported}, {"missing", c.Missing}}
			for _, line := range lines {
				if len(line.items) > 0 {
					fmt.Fprintf(stdout, "  %s: %s\n", line.name, strings.Join(line.items, ", "))
				}
			}
			for _, server := range c.MCPServers {
				target := server.URL
				if server.Command != "" {
					target = server.Command
				}
				fmt.Fprintf(stdout, "  mcp %s (%s): %s\n", server.Name, server.Type, target)
			}
		}
	}

	switch op {
	case "list":
		list, err := app.List(ctx)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if *asJSON {
			writeJSON(list)
			return 0
		}
		if len(list) == 0 {
			fmt.Fprintln(stdout, "no plugins — install one with: "+CLIName+" plugin install <dir|git-url>")
		}
		for _, v := range list {
			printView(v)
		}
	case "show":
		id, err := valueobject.ParsePluginID(pos[0])
		if err != nil {
			printErr(stderr, err)
			return 2
		}
		v, err := app.Get(ctx, id)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		printView(v)
	case "install":
		if id, idErr := valueobject.ParsePluginID(pos[0]); idErr == nil {
			if _, statErr := os.Stat(pos[0]); os.IsNotExist(statErr) {
				if _, marketErr := app.Marketplace(ctx, id.Marketplace()); marketErr == nil {
					v, err := app.InstallFromMarketplace(ctx, id.Marketplace(), id.Name())
					if err != nil {
						printErr(stderr, err)
						return 1
					}
					printView(v)
					return 0
				}
			}
		}
		source := valueobject.PluginSource{Ref: *ref, SHA: *sha, Subdir: *subdir}
		if st, err := os.Stat(pos[0]); err == nil && st.IsDir() {
			abs, err := filepath.Abs(pos[0])
			if err != nil {
				printErr(stderr, err)
				return 2
			}
			source.Kind, source.Path = enum.PluginSourcePath, abs
		} else {
			source.Kind, source.URL = enum.PluginSourceGit, pos[0]
		}
		v, err := app.Install(ctx, source, "")
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		printView(v)
	case "config":
		id, err := valueobject.ParsePluginID(pos[0])
		if err != nil {
			printErr(stderr, err)
			return 2
		}
		set := map[string]string{}
		stdinValues := 0
		for _, assignment := range pos[1:] {
			key, value, ok := strings.Cut(assignment, "=")
			if !ok || strings.TrimSpace(key) == "" {
				fmt.Fprintf(stderr, "%s: plugin config assignments are KEY=VALUE\n", CLIName)
				return 2
			}
			if value == "-" {
				stdinValues++
			}
			set[key] = value
		}
		if stdinValues > 0 {
			if stdinValues > 1 {
				fmt.Fprintln(stderr, CLIName+": only one config value may be read from stdin")
				return 2
			}
			var value string
			if file, ok := stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
				for key, v := range set {
					if v != "-" {
						continue
					}
					fmt.Fprintf(stderr, "%s: ", key)
					raw, err := term.ReadPassword(int(file.Fd()))
					fmt.Fprintln(stderr)
					if err != nil {
						printErr(stderr, err)
						return 1
					}
					value = string(raw)
				}
			} else {
				raw, err := io.ReadAll(stdin)
				if err != nil {
					printErr(stderr, err)
					return 1
				}
				value = strings.TrimRight(string(raw), "\r\n")
			}
			for key, v := range set {
				if v == "-" {
					set[key] = value
				}
			}
		}
		var v appplugin.View
		if len(set) > 0 || len(unset) > 0 {
			v, err = app.Configure(ctx, id, set, []string(unset))
			if err != nil {
				printErr(stderr, err)
				return 1
			}
		} else {
			v, err = app.Get(ctx, id)
			if err != nil {
				printErr(stderr, err)
				return 1
			}
		}
		if *asJSON {
			writeJSON(v)
			return 0
		}
		fmt.Fprintln(stdout, "KEY\tTYPE\tREQUIRED\tSENSITIVE\tSET\tVALUE")
		for _, row := range v.Config {
			fmt.Fprintf(stdout, "%s\t%s\t%t\t%t\t%t\t%s\n", row.Key, row.Type, row.Required, row.Sensitive, row.Set, row.Value)
		}
	case "enable", "disable", "uninstall", "update":
		id, err := valueobject.ParsePluginID(pos[0])
		if err != nil {
			printErr(stderr, err)
			return 2
		}
		switch op {
		case "enable":
			if !*yes {
				file, ok := stdin.(*os.File)
				if !ok || !term.IsTerminal(int(file.Fd())) {
					fmt.Fprintln(stderr, CLIName+": enable needs --yes when stdin is not a terminal")
					return 2
				}
				preview, err := app.Get(ctx, id)
				if err != nil {
					printErr(stderr, err)
					return 1
				}
				for _, server := range preview.Components.MCPServers {
					if server.Type == "stdio" && server.Command != "" {
						fmt.Fprintf(stdout, "MCP server %q will run: %s %s\n", server.Name, server.Command, strings.Join(server.Args, " "))
					}
				}
				fmt.Fprint(stdout, "Enable? [y/N] ")
				line, _ := bufio.NewReader(stdin).ReadString('\n')
				if strings.ToLower(strings.TrimSpace(line)) != "y" && strings.ToLower(strings.TrimSpace(line)) != "yes" {
					fmt.Fprintln(stdout, "not enabled")
					return 1
				}
			}
			result, err := app.Enable(ctx, id)
			if err != nil {
				printErr(stderr, err)
				return 1
			}
			if *yes {
				for _, command := range result.MCPCommands {
					fmt.Fprintf(stdout, "MCP server %q will run: %s %s\n", command.Name, command.Command, strings.Join(command.Args, " "))
				}
			}
			printView(result.View)
		case "disable":
			v, err := app.Disable(ctx, id)
			if err != nil {
				printErr(stderr, err)
				return 1
			}
			printView(v)
		case "uninstall":
			if err := app.Uninstall(ctx, id, *keepData); err != nil {
				printErr(stderr, err)
				return 1
			}
			fmt.Fprintf(stdout, "uninstalled %s\n", id)
		case "update":
			v, noop, err := app.Update(ctx, id)
			if err != nil {
				printErr(stderr, err)
				return 1
			}
			if noop {
				fmt.Fprintln(stdout, "already up to date")
			}
			printView(v)
		}
	}
	return 0
}

func pluginMarketplace(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, pluginUsage)
		return 2
	}
	op := args[0]
	switch op {
	case "add", "list", "show", "refresh", "remove":
	default:
		fmt.Fprintf(stderr, "%s: unknown plugin marketplace command %q\n", CLIName, op)
		return 2
	}
	fs := flag.NewFlagSet("plugin marketplace "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "JSON output")
	ref := fs.String("ref", "", "git branch or tag")
	subdir := fs.String("path", "", "marketplace subdirectory in the repository")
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
	want := 1
	if op == "list" {
		want = 0
	}
	if len(pos) != want {
		fmt.Fprint(stderr, pluginUsage)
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
	app := appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files, Fetcher: serviceplugin.NewFetcher(), Secrets: b.Secrets()})
	writeJSON := func(v any) {
		raw, _ := json.MarshalIndent(v, "", "  ")
		fmt.Fprintln(stdout, string(raw))
	}
	printMarket := func(v appplugin.MarketplaceView) {
		if *asJSON {
			writeJSON(v)
			return
		}
		installable := 0
		for _, entry := range v.Entries {
			if entry.Installable {
				installable++
			}
		}
		fmt.Fprintf(stdout, "%s  %d entries (%d installable, %d unavailable/unsupported)\n", v.Name, len(v.Entries), installable, len(v.Entries)-installable)
		if v.Problem != "" {
			fmt.Fprintf(stdout, "  problem: %s\n", v.Problem)
		}
		if op == "show" {
			for _, entry := range v.Entries {
				state := "installable"
				if !entry.Installable {
					state = "not installable: " + entry.Reason
				} else if entry.Installed {
					state = "installed"
					if entry.Enabled {
						state += ", enabled"
					}
				}
				fmt.Fprintf(stdout, "  %s  %s\n", entry.Name, state)
			}
		}
	}
	switch op {
	case "add":
		source := valueobject.PluginSource{Ref: *ref, Subdir: *subdir}
		if st, err := os.Stat(pos[0]); err == nil && st.IsDir() {
			abs, err := filepath.Abs(pos[0])
			if err != nil {
				printErr(stderr, err)
				return 2
			}
			source.Kind, source.Path = enum.PluginSourcePath, abs
		} else {
			source.Kind, source.URL = enum.PluginSourceGit, pos[0]
		}
		v, err := app.AddMarketplace(ctx, source)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		printMarket(v)
	case "list":
		list, err := app.Marketplaces(ctx)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if *asJSON {
			writeJSON(list)
			return 0
		}
		for _, v := range list {
			printMarket(v)
		}
	case "show":
		v, err := app.Marketplace(ctx, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		printMarket(v)
	case "refresh":
		v, err := app.RefreshMarketplace(ctx, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		printMarket(v)
	case "remove":
		if err := app.RemoveMarketplace(ctx, pos[0]); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "removed marketplace %s\n", pos[0])
	}
	return 0
}
