package admin

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	pluginassets "github.com/jahrulnr/nusashell/assets/plugins"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	serviceplugin "github.com/jahrulnr/nusashell/infrastructure/service/plugin"
	serviceprogram "github.com/jahrulnr/nusashell/infrastructure/service/program"
	"github.com/jahrulnr/nusashell/infrastructure/service/toolinstall"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/migration"
	"golang.org/x/term"
)

const pluginUsage = `usage: ` + CLIName + ` plugin <list|show|install|enable|disable|uninstall|update|config|marketplace|account|hooks|runtime> [flags]

Plugins packaged for Claude Code, Codex, Cursor, or Agent Plugins.
  list [--json]
  show <name@marketplace> [--json]
  install <dir|git-url> [--ref R] [--sha S] [--path subdir] [--json]
  install <@publisher/name|publisher/skills/name>@clawhub [--version V] [--accept-scan] [--json]
  enable <name@marketplace> [--yes]
  disable <name@marketplace>
  uninstall <name@marketplace> [--keep-data]
  update <name@marketplace> [--json]
  config <name@marketplace> [KEY=VALUE …] [--unset KEY]…
  program <name@marketplace> [--json]
  account <list|add|edit|remove> …   accounts of the built-in email plugin
  hooks allow <name@marketplace> [--yes] [--json]
  hooks block <name@marketplace> [--json]
  marketplace add <dir|git-url> [--ref R] [--path subdir] [--json]
  marketplace list [--json]
  marketplace show <name> [--search TEXT] [--all] [--json]
  marketplace show clawhub [--skills] [--search TEXT] [--category C] [--cursor C] [--all] [--json]
  marketplace refresh <name>
  marketplace remove <name>
  runtime <node|uv> [--install] [--yes] [--json]   what plugin servers start with
A direct install uses marketplace "direct". New plugins are disabled.
A plugin's hooks stay off until they are allowed.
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
	case "account":
		return pluginAccount(args[1:], stdin, stdout, stderr)
	case "hooks":
		return pluginHooks(args[1:], stdin, stdout, stderr)
	case "runtime":
		return pluginRuntime(args[1:], stdin, stdout, stderr)
	case "list", "show", "install", "enable", "disable", "uninstall", "update", "config", "program":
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
	version := fs.String("version", "", "version to install from a registry")
	acceptScan := fs.Bool("accept-scan", false, "install although the registry's security scan is not clean")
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
	app := newPluginApp(files, b)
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
		if v.Program != nil {
			prog := v.Program
			line := fmt.Sprintf("  program: %s %s — %s", prog.Name, prog.Version, prog.State)
			if prog.Size > 0 {
				line += fmt.Sprintf(" (%s)", pluginByteSize(prog.Size))
			}
			if prog.Installed != "" {
				line += ", installed " + prog.Installed
			}
			if prog.Error != "" {
				line += ": " + prog.Error
			}
			fmt.Fprintln(stdout, line)
		}
		c := v.Components
		fmt.Fprintf(stdout, "  components: %d skills, %d commands, %d agents, %d hooks, %d MCP servers\n", len(c.Skills), len(c.Commands), len(c.Agents), len(c.Hooks), len(c.MCPServers))
		if op == "show" {
			lines := []struct {
				name  string
				items []string
			}{{"skills", c.Skills}, {"commands", c.Commands}, {"agents", c.Agents}, {"hooks", c.Hooks}, {"userConfig", c.UserConfig}, {"unsupported", c.Unsupported}, {"missing", c.Missing}}
			for _, line := range lines {
				// A package whose hooks parse lists them under the hooks state
				// line below, each command with its event and timeout; the file
				// line would only name the same thing twice.
				if line.name == "hooks" && v.Hooks != nil {
					continue
				}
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
			printPluginHooks(stdout, v.Hooks, "  ")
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
					v, err := app.InstallFromMarketplace(ctx, id.Marketplace(), id.Name(), appplugin.InstallChoice{})
					if err != nil {
						printErr(stderr, err)
						return 1
					}
					printView(v)
					return 0
				}
			}
		}
		// A registry's own names hold a slash, which no plugin id does.
		if at := strings.LastIndex(pos[0], "@"); at > 0 && strings.Contains(pos[0][:at], "/") {
			if market, marketErr := app.Marketplace(ctx, pos[0][at+1:]); marketErr == nil && market.Live {
				name := pos[0][:at]
				release, err := app.Release(ctx, market.Name, name, *version)
				if err != nil {
					printErr(stderr, err)
					return 1
				}
				printScan(stderr, release)
				v, err := app.InstallFromMarketplace(ctx, market.Name, name, appplugin.InstallChoice{Version: release.Version, AcceptScan: *acceptScan})
				if err != nil {
					printErr(stderr, err)
					if apperror.As(err).Code() == "plugin_scan_review" {
						fmt.Fprintln(stderr, "Read the scan above. To install it anyway, run the same command with --accept-scan.")
					}
					return 1
				}
				printView(v)
				return 0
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
	case "program":
		id, err := valueobject.ParsePluginID(pos[0])
		if err != nil {
			printErr(stderr, err)
			return 2
		}
		// Synchronous: joins the running install (or starts it) and prints
		// progress; a failure exits non-zero — the plugin itself stays
		// installed, only its program did not land.
		lastPhase := ""
		err = app.InstallProgram(ctx, id, func(p dservice.ProgramProgress) {
			if p.Phase != lastPhase {
				lastPhase = p.Phase
				fmt.Fprintln(stderr, p.Message)
			} else if p.Phase == dservice.ProgramPhaseDownload && p.BytesTotal > 0 {
				fmt.Fprintf(stderr, "\r%s — %s/%s", p.Message, pluginByteSize(p.BytesFetched), pluginByteSize(p.BytesTotal))
			}
		})
		v, gerr := app.Get(ctx, id)
		if gerr != nil {
			printErr(stderr, gerr)
			return 1
		}
		if *asJSON {
			writeJSON(v)
		} else if v.Program != nil {
			prog := v.Program
			fmt.Fprintf(stdout, "%s %s — %s\n", prog.Name, prog.Version, prog.State)
			if prog.Error != "" {
				fmt.Fprintln(stderr, prog.Error)
			}
		}
		if err != nil {
			fmt.Fprintf(stderr, "the plugin is installed but its program is not: %s\n", err)
			return 1
		}
		if v.Program == nil || v.Program.State != "ready" {
			return 1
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
				if apperror.As(err).Code() == "plugin_scan_review" {
					if v, getErr := app.Get(ctx, id); getErr == nil && v.Catalog != nil {
						fmt.Fprintf(stderr, "To read the scan, run: nusashell plugin install %s@%s\n", v.Catalog.Ref, id.Marketplace())
					}
				}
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

// newPluginApp wires the plugin use case the way serve does: the embedded
// recommended marketplace, this machine's PATH lookup, and its GOOS.
// pluginByteSize renders a byte count for the program line — megabytes
// with one decimal above 1 MB, plain bytes below.
func pluginByteSize(n int64) string {
	const mb = 1024 * 1024
	if n >= mb {
		return strconv.FormatFloat(float64(n)/mb, 'f', 1, 64) + " MB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}

func newPluginApp(files *repoplugin.Repository, b *Boot) *appplugin.App {
	fetcher := serviceplugin.NewFetcher(pluginassets.Recommended())
	return appplugin.New(appplugin.Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files,
		Fetcher: fetcher, Registry: fetcher, Secrets: b.Secrets(), Accounts: files,
		Recommended: pluginassets.Recommended(), LookPath: system.LookPath, GOOS: runtime.GOOS,
		Programs: serviceprogram.New(filepath.Join(b.cfg.Storage.Dir, "plugins", "programs")),
		Checker:  serviceplugin.NewChecker(), Tools: toolinstall.New()})
}

// printScan shows what a registry's security scan says about one release.
func printScan(w io.Writer, entry appplugin.EntryRow) {
	if entry.Scan == nil {
		return
	}
	word := map[valueobject.PluginScanVerdict]string{valueobject.PluginScanClean: "clean", valueobject.PluginScanReview: "needs a look",
		valueobject.PluginScanMalicious: "malicious"}[entry.Scan.Verdict]
	if word == "" {
		word = "not finished"
	}
	fmt.Fprintf(w, "%s %s  security scan by ClawHub: %s\n", entry.Title, entry.Version, word)
	for line := range strings.Lines(entry.Scan.Summary) {
		if line = strings.TrimSpace(line); line != "" {
			fmt.Fprintf(w, "  %s\n", line)
		}
	}
	if entry.Scan.URL != "" {
		fmt.Fprintf(w, "  %s\n", entry.Scan.URL)
	}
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
	search := fs.String("search", "", "show only entries with these words")
	all := fs.Bool("all", false, "show entries NusaShell cannot install too")
	skills := fs.Bool("skills", false, "a registry's skills in place of its plugins")
	category := fs.String("category", "", "show only this category")
	cursor := fs.String("cursor", "", "the next page of a registry")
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
	app := newPluginApp(files, b)
	writeJSON := func(v any) {
		raw, _ := json.MarshalIndent(v, "", "  ")
		fmt.Fprintln(stdout, string(raw))
	}
	printMarket := func(v appplugin.MarketplaceView) {
		if *asJSON {
			writeJSON(v)
			return
		}
		builtIn := ""
		if v.Builtin {
			builtIn = "  built in"
		}
		if v.Live {
			fmt.Fprintf(stdout, "%s  asked live at %s\n", v.Name, v.Source.URL)
		} else {
			fmt.Fprintf(stdout, "%s%s  %d entries (%d installable, %d unavailable/unsupported)\n", v.Name, builtIn, v.Total, v.Usable, v.Total-v.Usable)
		}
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
				if entry.UpdateAvailable {
					state += ", update available"
				}
				label := cmp.Or(entry.Ref, entry.Name)
				if entry.Title != "" {
					label += " (" + entry.Title + ")"
				}
				fmt.Fprintf(stdout, "  %s  %s\n", label, state)
				if entry.Unchecked {
					fmt.Fprintln(stdout, "    not checked yet: the install looks whether NusaShell can run it")
				}
				if entry.Scan != nil && entry.Scan.Verdict != valueobject.PluginScanClean {
					fmt.Fprintf(stdout, "    security scan: %s\n", entry.Scan.Verdict)
				}
				if entry.Limit != "" {
					fmt.Fprintf(stdout, "    limit: %s\n", entry.Limit)
				}
				for _, note := range entry.Notes {
					fmt.Fprintf(stdout, "    note: %s\n", note)
				}
				for _, need := range entry.Needs {
					fmt.Fprintf(stdout, "    needs %s: %s\n", need.Kind, need.Name)
					if need.Hint != "" {
						fmt.Fprintf(stdout, "      %s\n", need.Hint)
					}
				}
				for _, missing := range entry.Missing {
					fmt.Fprintf(stdout, "    missing on this machine: %s\n", missing.Name)
					if missing.Hint != "" {
						fmt.Fprintf(stdout, "      %s\n", missing.Hint)
					}
				}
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
		suggested, err := app.Suggested(ctx)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		for _, s := range suggested {
			label := s.Title
			if label == "" {
				label = s.Name
			}
			var facts []string
			if s.Plugins > 0 {
				word := "plugins"
				if s.Plugins == 1 {
					word = "plugin"
				}
				facts = append(facts, fmt.Sprintf("%d %s", s.Plugins, word))
			}
			if s.DownloadMB > 0 {
				facts = append(facts, "about "+strconv.FormatFloat(s.DownloadMB, 'f', -1, 64)+" MB")
			}
			address := s.URL
			if s.Subdir != "" {
				address += " --path " + s.Subdir
			}
			fmt.Fprintf(stdout, "Also available: nusashell plugin marketplace add %s  (%s)\n", address, strings.Join(append([]string{label}, facts...), ", "))
		}
	case "show":
		v, err := app.Marketplace(ctx, pos[0])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		query := appplugin.EntryQuery{Marketplace: v.Name, Text: *search, Category: *category, All: *all || v.Builtin, Cursor: *cursor, Limit: max(v.Total, 1)}
		if v.Live {
			query.Limit = 50
		}
		if *skills {
			query.Kind = string(valueobject.RegistrySkills)
		}
		page, err := app.Entries(ctx, query)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		v.Entries = make([]appplugin.MarketplaceEntryView, 0, len(page.Data))
		for _, row := range page.Data {
			v.Entries = append(v.Entries, row.MarketplaceEntryView)
		}
		printMarket(v)
		if page.Hidden > 0 && !*asJSON {
			fmt.Fprintf(stdout, "%d more cannot run in NusaShell; --all shows them with the reason.\n", page.Hidden)
		}
		if page.Next != "" && !*asJSON {
			fmt.Fprintf(stdout, "More follow: --cursor %s\n", page.Next)
		}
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
