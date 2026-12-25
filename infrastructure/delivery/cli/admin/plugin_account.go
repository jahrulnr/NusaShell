package admin

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// accountPluginID is the built-in account-scoped plugin the account
// commands manage. It is fixed — the commands exist for the shipped email
// plugin, not for arbitrary plugins.
const accountPluginID = "email@nusashell-recommended"

const pluginAccountUsage = `usage: ` + CLIName + ` plugin account <list|add|edit|remove> [flags]

Accounts of the built-in email plugin, through the running server.
  list [--query Q] [--offset N] [--limit N] [--json] [--addr HOST:PORT]
  add <account> KEY=VALUE… [--password-stdin] [--json] [--addr HOST:PORT]
  edit <account> KEY=VALUE… [--password-stdin] [--json] [--addr HOST:PORT]
  remove <account> --yes [--addr HOST:PORT]
The password is never a KEY=VALUE argument — --password-stdin reads it from
the terminal without echo, or from a pipe. Every command needs the server
running (` + CLIName + ` serve).`

// pluginAccount manages the built-in email plugin's accounts over the
// running server's API — never the database directly, so the checks,
// vault, and runtime projection stay in one place.
func pluginAccount(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, pluginAccountUsage)
		return 2
	}
	op := args[0]
	if op == "-h" || op == "--help" || op == "help" {
		fmt.Fprint(stdout, pluginAccountUsage)
		return 0
	}
	switch op {
	case "list", "add", "edit", "remove":
	default:
		fmt.Fprintf(stderr, "%s: unknown plugin account command %q\n", CLIName, op)
		fmt.Fprint(stderr, pluginAccountUsage)
		return 2
	}
	fs := flag.NewFlagSet("plugin account "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	// Usage is printed by hand: -h answers on stdout, errors on stderr.
	fs.Usage = func() {}
	asJSON := fs.Bool("json", false, "JSON output")
	addr := fs.String("addr", "", "server address HOST:PORT")
	passwordStdin := fs.Bool("password-stdin", false, "read the account password from stdin")
	query := fs.String("query", "", "filter accounts by id or setting")
	limit := fs.Int("limit", 0, "page size (server default 25, max 100)")
	offset := fs.Int("offset", 0, "page offset")
	yes := fs.Bool("yes", false, "confirm removal")
	pos, err := parseInterleaved(fs, args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, pluginAccountUsage)
			return 0
		}
		fmt.Fprint(stderr, pluginAccountUsage)
		return 2
	}

	wantMin, wantMax := 0, 0
	switch op {
	case "list":
		wantMax = 0
	case "add", "edit":
		wantMin, wantMax = 1, -1
	case "remove":
		wantMin, wantMax = 1, 1
	}
	if len(pos) < wantMin || (wantMax >= 0 && len(pos) > wantMax) {
		fmt.Fprint(stderr, pluginAccountUsage)
		return 2
	}
	if op == "remove" && !*yes {
		fmt.Fprintln(stderr, CLIName+": remove needs --yes")
		return 2
	}
	if *passwordStdin && op != "add" && op != "edit" {
		fmt.Fprintln(stderr, CLIName+": --password-stdin is only valid on add and edit")
		return 2
	}
	if *offset < 0 || *limit < 0 {
		fmt.Fprintln(stderr, CLIName+": --offset and --limit must not be negative")
		return 2
	}

	var set map[string]string
	var alias string
	if op == "add" || op == "edit" {
		alias = pos[0]
		set = map[string]string{}
		for _, assignment := range pos[1:] {
			key, value, ok := strings.Cut(assignment, "=")
			if !ok || key == "" {
				fmt.Fprintf(stderr, "%s: account settings are KEY=VALUE\n", CLIName)
				return 2
			}
			if key == "password" {
				fmt.Fprintln(stderr, CLIName+": the password is never a KEY=VALUE — use --password-stdin")
				return 2
			}
			set[key] = value
		}
	} else if op == "remove" {
		alias = pos[0]
	}
	if op != "list" {
		// A bad alias fails before the password prompt or the dial.
		if err := valueobject.ValidatePluginAccountID(alias); err != nil {
			fmt.Fprintln(stderr, CLIName+":", err)
			return 2
		}
	}

	var password *string
	if *passwordStdin {
		value, err := readAccountPassword(stdin, stderr)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		password = &value
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	srv, err := dialServer(ctx, *addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer srv.close()

	base := "/api/plugins/" + url.PathEscape(accountPluginID) + "/accounts"
	switch op {
	case "list":
		params := url.Values{}
		if *query != "" {
			params.Set("q", *query)
		}
		if *limit > 0 {
			params.Set("limit", fmt.Sprint(*limit))
		}
		if *offset > 0 {
			params.Set("offset", fmt.Sprint(*offset))
		}
		if *asJSON {
			var raw []byte
			if err := srv.call(ctx, "GET", base, params, nil, &raw); err != nil {
				printErr(stderr, err)
				return 1
			}
			printJSON(stdout, raw, true)
			return 0
		}
		var page struct {
			Data       []accountViewJSON     `json:"data"`
			NextOffset *int                  `json:"nextOffset"`
		}
		if err := srv.call(ctx, "GET", base, params, nil, &page); err != nil {
			printErr(stderr, err)
			return 1
		}
		if len(page.Data) == 0 {
			fmt.Fprintln(stdout, "no accounts — add one with: "+CLIName+" plugin account add <account> address=you@example.com --password-stdin")
			return 0
		}
		for _, account := range page.Data {
			fmt.Fprintf(stdout, "%s\t%s\t%s\n", account.ID, account.State, accountSetting(account.Config, "address"))
		}
		if page.NextOffset != nil {
			fmt.Fprintf(stdout, "more accounts at --offset %d\n", *page.NextOffset)
		}
		return 0
	case "add", "edit":
		body := map[string]any{"set": set}
		if op == "add" {
			body["id"] = alias
		}
		if password != nil {
			body["password"] = *password
		}
		raw, _ := json.Marshal(body)
		method, path := "POST", base
		if op == "edit" {
			method, path = "PATCH", base+"/"+url.PathEscape(alias)
		}
		if *asJSON {
			var out []byte
			if err := srv.call(ctx, method, path, nil, raw, &out); err != nil {
				printErr(stderr, err)
				return 1
			}
			printJSON(stdout, out, true)
			return 0
		}
		var view accountViewJSON
		if err := srv.call(ctx, method, path, nil, raw, &view); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "%s  %s  %s\n", view.ID, view.State, accountSetting(view.Config, "address"))
		return 0
	case "remove":
		if err := srv.call(ctx, "DELETE", base+"/"+url.PathEscape(alias), nil, nil, nil); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "removed %s\n", alias)
		return 0
	}
	return 0
}

// accountConfigRow is the config projection plain output reads — the
// password row never carries a value.
type accountConfigRow struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type accountViewJSON struct {
	ID     string             `json:"id"`
	State  string             `json:"state"`
	Config []accountConfigRow `json:"config"`
}

// accountSetting finds one config row's stored value for plain output.
func accountSetting(config []accountConfigRow, key string) string {
	for _, row := range config {
		if row.Key == key {
			return row.Value
		}
	}
	return ""
}

// readAccountPassword reads the account password exactly once: a terminal
// gets the no-echo prompt, anything else is a bounded pipe read. The value
// is never echoed back and never becomes an argument.
func readAccountPassword(stdin io.Reader, stderr io.Writer) (string, error) {
	if isTTY(stdin) {
		file, ok := stdin.(*os.File)
		if !ok {
			return "", errors.New("password needs a terminal or a pipe")
		}
		fmt.Fprint(stderr, "password: ")
		raw, err := term.ReadPassword(int(file.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return "", err
		}
		return strings.TrimRight(string(raw), "\r\n"), nil
	}
	const maxPassword = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(stdin, maxPassword+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxPassword {
		return "", errors.New("password input is too large")
	}
	return strings.TrimRight(string(raw), "\r\n"), nil
}
