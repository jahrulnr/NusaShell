package admin

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	cliterm "github.com/jahrulnr/nusashell/infrastructure/delivery/cli/term"
)

const watcherUsage = `usage: ` + CLIName + ` watcher <command> [flags]

NusaBoss's watchers, through the running server: checks it runs on a
schedule without a model, waking NusaBoss only when their condition
holds. A watcher is addressed by its id or its name. Every command takes
--addr HOST:PORT (default $` + EnvAddr + `, else the configured port) and
--json for the raw response.

  list                  every watcher: name, check, schedule, status
  get <name>            one watcher (JSON)
  add [flags]           create one — needs --name and exactly one of --tcp or --url
  set <name> [flags]    edit one; only the given flags change
  enable <name>         turn it on
  disable <name>        turn it off (it starts over when turned back on)
  remove <name>         delete it and close its incidents
  run <name>            run its check now and show the outcome

add/set flags:
  --name N        lowercase letters, digits and dashes
  --tcp H:P       connect directly to a host and port; connection refused fails
  --url U         GET an HTTP(S) URL without redirects; a 2xx or 3xx answer passes
  --every D       how often, e.g. 5m, 1h (at least 1m; default 5m)
  --fire-on F     fail (default) | match | change
  --pattern RE    the regular expression a match watcher looks for
  --wake W        heartbeat (default: wait for the next heartbeat) | now (urgent, at once)
  --note T        what NusaBoss reads when it fires: what it means, what it may do
  --enabled=B     false adds or keeps it off
`

// Watcher is the `nusashell watcher` handler.
func Watcher(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, watcherUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, watcherUsage)
		return 0
	}
	op, rest := args[0], args[1:]
	var ref string
	switch op {
	case "list", "add":
	case "get", "set", "enable", "disable", "remove", "run":
		if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
			fmt.Fprintf(stderr, "%s: watcher %s needs a name\n", CLIName, op)
			fmt.Fprint(stderr, watcherUsage)
			return 2
		}
		ref, rest = rest[0], rest[1:]
	default:
		fmt.Fprintf(stderr, "%s: unknown watcher command %q\n", CLIName, op)
		fmt.Fprint(stderr, watcherUsage)
		return 2
	}
	fs := flag.NewFlagSet("watcher "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, watcherUsage) }
	addr := fs.String("addr", "", "the server's HOST:PORT")
	rawOut := fs.Bool("json", false, "print the raw response")
	var name, tcpTarget, urlTarget, every, fireOn, pattern, wake, note string
	var enabled bool
	if op == "add" || op == "set" {
		fs.StringVar(&name, "name", "", "")
		fs.StringVar(&tcpTarget, "tcp", "", "")
		fs.StringVar(&urlTarget, "url", "", "")
		fs.StringVar(&every, "every", "", "")
		fs.StringVar(&fireOn, "fire-on", "", "")
		fs.StringVar(&pattern, "pattern", "", "")
		fs.StringVar(&wake, "wake", "", "")
		fs.StringVar(&note, "note", "", "")
		fs.BoolVar(&enabled, "enabled", false, "")
	}
	pos, err := parseInterleaved(fs, rest)
	if err != nil {
		return 2
	}
	if len(pos) > 0 {
		fmt.Fprintf(stderr, "%s: unexpected arguments: %s\n", CLIName, strings.Join(pos, " "))
		return 2
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "%s: %s\n", CLIName, fmt.Sprintf(format, a...))
		return 2
	}

	// The body: only the flags given, so an edit keeps the rest.
	doc := map[string]any{}
	if op == "add" || op == "set" {
		switch {
		case given["tcp"] && given["url"]:
			return fail("a watcher checks --tcp or --url, not both")
		case op == "add" && (name == "" || given["tcp"] == given["url"]):
			return fail("add needs --name and exactly one of --tcp or --url")
		case given["tcp"] && tcpTarget == "":
			return fail("--tcp needs a host:port")
		case given["url"] && urlTarget == "":
			return fail("--url needs an HTTP(S) URL")
		}
		if given["every"] {
			if _, err := time.ParseDuration(every); err != nil {
				return fail("--every is a duration such as 5m or 1h")
			}
		}
		set := func(flagName, key, value string) {
			if given[flagName] {
				doc[key] = value
			}
		}
		set("name", "name", name)
		set("every", "every", every)
		set("fire-on", "fireOn", fireOn)
		set("pattern", "pattern", pattern)
		set("wake", "wake", wake)
		set("note", "note", note)
		if given["tcp"] {
			doc["check"], doc["target"] = "tcp", tcpTarget
		}
		if given["url"] {
			doc["check"], doc["target"] = "url", urlTarget
		}
		if given["enabled"] {
			doc["enabled"] = enabled
		}
		if op == "set" && len(doc) == 0 {
			return fail("set needs at least one flag to change")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	srv, err := dialServer(ctx, *addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer srv.close()

	base := "/api/boss/watchers"
	one := base + "/" + url.PathEscape(ref)
	var out []byte
	switch op {
	case "list":
		err = srv.call(ctx, http.MethodGet, base, nil, nil, &out)
	case "get":
		err = srv.call(ctx, http.MethodGet, one, nil, nil, &out)
	case "add":
		body, _ := json.Marshal(doc)
		err = srv.call(ctx, http.MethodPost, base, nil, body, &out)
	case "set":
		body, _ := json.Marshal(doc)
		err = srv.call(ctx, http.MethodPatch, one, nil, body, &out)
	case "enable", "disable":
		body, _ := json.Marshal(map[string]any{"enabled": op == "enable"})
		err = srv.call(ctx, http.MethodPatch, one, nil, body, &out)
	case "remove":
		err = srv.call(ctx, http.MethodDelete, one, nil, nil, nil)
	case "run":
		err = srv.call(ctx, http.MethodPost, one+"/run", nil, nil, &out)
	}
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	if op == "remove" {
		fmt.Fprintf(stdout, "removed watcher %s\n", ref)
		return 0
	}
	if *rawOut || op == "get" {
		printJSON(stdout, out, *rawOut)
		return 0
	}
	type view struct {
		Name    string    `json:"name"`
		Check   string    `json:"check"`
		Target  string    `json:"target"`
		Every   string    `json:"every"`
		FireOn  string    `json:"fireOn"`
		Pattern string    `json:"pattern"`
		Wake    string    `json:"wake"`
		Status  string    `json:"status"`
		Detail  string    `json:"detail"`
		LastRun time.Time `json:"lastRunAt"`
	}
	if op == "list" {
		var list struct {
			Data []view `json:"data"`
		}
		if err := json.Unmarshal(out, &list); err != nil {
			printErr(stderr, err)
			return 1
		}
		if len(list.Data) == 0 {
			fmt.Fprintln(stdout, "no watchers — try: "+CLIName+" watcher add --name site --url https://example.com --wake now")
			return 0
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSTATUS\tEVERY\tFIRES ON\tWAKES\tCHECK")
		for _, v := range list.Data {
			fire := v.FireOn
			if v.Pattern != "" {
				fire += " /" + v.Pattern + "/"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s %s\n", v.Name, v.Status, v.Every, cliterm.Sanitize(fire), v.Wake, v.Check, cliterm.Sanitize(v.Target))
		}
		tw.Flush()
		return 0
	}
	var v view
	if err := json.Unmarshal(out, &v); err != nil {
		printJSON(stdout, out, false)
		return 0
	}
	switch op {
	case "add":
		fmt.Fprintf(stdout, "added watcher %s (%s %s, every %s, fires on %s, wakes %s)\n", v.Name, v.Check, cliterm.Sanitize(v.Target), v.Every, v.FireOn, v.Wake)
	case "run":
		fmt.Fprintf(stdout, "%s: %s\n", v.Name, v.Status)
		if v.Detail != "" {
			fmt.Fprintln(stdout, cliterm.Sanitize(v.Detail))
		}
	default:
		fmt.Fprintf(stdout, "%s watcher %s (%s)\n", map[string]string{"set": "updated", "enable": "enabled", "disable": "disabled"}[op], v.Name, v.Status)
	}
	return 0
}
