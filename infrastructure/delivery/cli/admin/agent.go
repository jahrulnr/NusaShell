package admin

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	serviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
)

const agentCommandUsage = `Usage: nusashell agent <subcommand> [flags]

External agents are CLIs that speak the Agent Client Protocol over stdio.
A running server picks up changes on the agent's next turn.

Subcommands:
  list                         configured agents
  show <id>                    one agent (environment values stay hidden)
  detect [--add]               known agent CLIs found on PATH; --add registers the new ones
  add <id> --command C [flags] register an agent
  set <id> [flags]             change an agent; unspecified fields keep their value
  remove <id>                  delete an agent
  probe <id>                   prove a stored agent: start it once, list its models, stop it
  probe --command C [flags]    prove a candidate before adding it (--arg A, --env NAME=VALUE; repeat)
  status <id> [--json]         the agent's process: state, pid, sign-in, last error
  models <id> [--json]         the stored model list (does not start the agent)
  options <id> [--json]        the session options the agent offers
  catalog [--json]             the agent CLIs NusaShell knows how to install here
  restart <id>                 stop the agent's process; the next turn starts it again
  authenticate <id> --method M sign the agent in with one of its sign-in methods
  logout <id>                  sign the agent out and stop it

Runtime subcommands (probe through logout) call the running server: --addr HOST:PORT,
else $NUSASHELL_ADDR, else the configured port.

Flags for add/set:
  --name N          display name
  --command C       executable to launch
  --arg A           launch argument (repeat; replaces all arguments on set)
  --clear-args      set only: drop every argument
  --env NAME=VALUE  launch variable stored as a secret (repeat); VALUE may be env:VAR
  --env-rm NAME     set only: remove a launch variable (repeat)
  --policy P        ask | auto_safe | auto_all (default ask)
  --auto-start      keep the agent's process running from the server's start
  --no-auto-start   set only: let the idle reaper stop it again
  --default ID=V    default value of a session option, for rooms that pick none (repeat;
                    replaces all defaults on set)
  --clear-defaults  set only: drop every default
`

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// Agent is the `nusashell agent <sub>` handler.
func Agent(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, agentCommandUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, agentCommandUsage)
		return 0
	}
	// The runtime verbs answer through the running server — it owns the
	// agent processes — so they dispatch before LoadBoot and never open
	// local storage.
	switch args[0] {
	case "probe", "status", "models", "options", "catalog", "restart", "authenticate", "logout":
		return agentRuntime(args[0], args[1:], stdout, stderr)
	}
	b, err := LoadBoot(false)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = b.Close() }()
	app := appagent.New(repoagent.New(filepath.Join(b.cfg.Storage.Dir, "agents"), b.secrets), nil, serviceagent.Detector{}, slog.Default())
	ctx := context.Background()

	switch args[0] {
	case "list":
		views, err := app.List(ctx)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if len(views) == 0 {
			fmt.Fprintln(stdout, "no agents configured — try: "+CLIName+" agent detect --add")
			return 0
		}
		for _, v := range views {
			fmt.Fprintf(stdout, "%-14s %-18s %-9s %s\n", v.ID, v.Name, v.Policy, strings.Join(append([]string{v.Command}, v.Args...), " "))
		}
	case "show":
		if len(args) != 2 {
			fmt.Fprint(stderr, agentCommandUsage)
			return 2
		}
		v, err := app.Get(ctx, args[1])
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		printAgent(stdout, v)
	case "detect":
		fs := flag.NewFlagSet("agent detect", flag.ContinueOnError)
		fs.SetOutput(stderr)
		add := fs.Bool("add", false, "register detected agents that are not configured yet")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return 2
		}
		if *add {
			added, err := app.ImportDetected(ctx)
			for _, v := range added {
				fmt.Fprintf(stdout, "added agent %s (%s)\n", v.ID, v.Command)
			}
			if err != nil {
				printErr(stderr, err)
				return 1
			}
			if len(added) == 0 {
				fmt.Fprintln(stdout, "no new agents to add")
			}
			return 0
		}
		found, err := app.Detect(ctx)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if len(found) == 0 {
			fmt.Fprintln(stdout, "no known agent CLIs found on PATH")
		}
		for _, c := range found {
			state := "new"
			if c.Registered {
				state = "configured"
			}
			fmt.Fprintf(stdout, "%-10s %-11s %s\n", c.ID, state, strings.Join(append([]string{c.Command}, c.Args...), " "))
		}
	case "add", "set":
		return agentWrite(ctx, app, args[0] == "set", args[1:], stdout, stderr)
	case "remove":
		if len(args) != 2 {
			fmt.Fprint(stderr, agentCommandUsage)
			return 2
		}
		if err := app.Delete(ctx, args[1]); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "removed agent %s\n", args[1])
	default:
		fmt.Fprintf(stderr, "%s: unknown agent subcommand %q\n", CLIName, args[0])
		fmt.Fprint(stderr, agentCommandUsage)
		return 2
	}
	return 0
}

func printAgent(w io.Writer, v appagent.View) {
	fmt.Fprintf(w, "id:      %s\nname:    %s\ncommand: %s\n", v.ID, v.Name, v.Command)
	if len(v.Args) > 0 {
		fmt.Fprintf(w, "args:    %s\n", strings.Join(v.Args, " "))
	}
	fmt.Fprintf(w, "policy:  %s\n", v.Policy)
	if v.AutoStart {
		fmt.Fprintf(w, "start:   with the server\n")
	}
	for _, d := range v.Defaults {
		fmt.Fprintf(w, "default: %s=%s\n", d.ID, d.Value)
	}
	for _, e := range v.Env {
		fmt.Fprintf(w, "env:     %s (%s)\n", e.Name, e.Ref)
	}
}

func agentWrite(ctx context.Context, app *appagent.AgentApp, update bool, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprint(stderr, agentCommandUsage)
		return 2
	}
	id := args[0]
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "")
	command := fs.String("command", "", "")
	policy := fs.String("policy", "", "")
	clearArgs := fs.Bool("clear-args", false, "")
	autoStart := fs.Bool("auto-start", false, "")
	noAutoStart := fs.Bool("no-auto-start", false, "")
	clearDefaults := fs.Bool("clear-defaults", false, "")
	var argList, envSet, envRm, defaultSet multiFlag
	fs.Var(&defaultSet, "default", "")
	fs.Var(&argList, "arg", "")
	fs.Var(&envSet, "env", "")
	fs.Var(&envRm, "env-rm", "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return 2
	}
	in := appagent.Input{ID: id, Name: *name, Command: *command, Args: argList, Policy: *policy, Env: map[string]string{},
		AutoStart: *autoStart, Defaults: valueobject.ConfigSelections{}}
	if *autoStart && *noAutoStart {
		fmt.Fprintln(stderr, CLIName+": --auto-start and --no-auto-start contradict each other")
		return 2
	}
	for _, kv := range defaultSet {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" || v == "" {
			fmt.Fprintf(stderr, "%s: --default wants ID=VALUE, got %q\n", CLIName, kv)
			return 2
		}
		in.Defaults = append(in.Defaults, valueobject.ConfigSelection{ID: k, Value: v})
	}
	if update {
		cur, err := app.Get(ctx, id)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if in.Name == "" {
			in.Name = cur.Name
		}
		if in.Command == "" {
			in.Command = cur.Command
		}
		if len(argList) == 0 && !*clearArgs {
			in.Args = cur.Args
		}
		if in.Policy == "" {
			in.Policy = cur.Policy
		}
		in.AutoStart = (cur.AutoStart || *autoStart) && !*noAutoStart
		if len(defaultSet) == 0 && !*clearDefaults {
			in.Defaults = cur.Defaults
		}
		// Stored refs ride back unchanged; the repository keeps them.
		for _, e := range cur.Env {
			if e.Ref != "" {
				in.Env[e.Name] = e.Ref
			}
		}
	} else if *clearArgs || len(envRm) > 0 || *noAutoStart || *clearDefaults {
		fmt.Fprintln(stderr, CLIName+": --clear-args, --env-rm, --no-auto-start and --clear-defaults are set-only flags")
		return 2
	}
	for _, kv := range envSet {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			fmt.Fprintf(stderr, "%s: --env wants NAME=VALUE, got %q\n", CLIName, kv)
			return 2
		}
		in.Env[k] = v
	}
	for _, k := range envRm {
		delete(in.Env, k)
	}
	v, err := app.Upsert(ctx, in)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	printAgent(stdout, v)
	return 0
}

// agentAuthPollInterval is how often `agent authenticate` re-reads status
// while the sign-in request is in flight. A var so tests can shrink it.
var agentAuthPollInterval = 2 * time.Second

// agentRuntime runs the verbs that act on the live server: probe, status,
// models, options, catalog, restart, authenticate, and logout. Each takes
// --addr HOST:PORT (else $NUSASHELL_ADDR, else the configured port) and
// reaches the server through dialServer, so a command run on another host
// or port still talks to the server that owns the agents.
func agentRuntime(verb string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "", "the server's HOST:PORT")
	var (
		asJSON  bool
		command string
		method  string
		argList multiFlag
		envSet  multiFlag
	)
	switch verb {
	case "probe":
		fs.BoolVar(&asJSON, "json", false, "")
		fs.StringVar(&command, "command", "", "")
		fs.Var(&argList, "arg", "")
		fs.Var(&envSet, "env", "")
	case "status", "models", "options", "catalog":
		fs.BoolVar(&asJSON, "json", false, "")
	case "authenticate":
		fs.StringVar(&method, "method", "", "")
	case "restart", "logout":
	}
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 2
	}

	var id string
	var body []byte
	if verb == "probe" {
		// Exactly one form: a stored id, or the candidate flags. An id
		// mixed with candidate flags — or neither form — is a usage error
		// answered before any request leaves.
		candidate := command != "" || len(argList) > 0 || len(envSet) > 0
		switch {
		case len(pos) > 1:
			fmt.Fprint(stderr, agentCommandUsage)
			return 2
		case len(pos) == 1 && candidate:
			fmt.Fprintln(stderr, CLIName+": probe takes either an id or --command/--arg/--env, not both")
			fmt.Fprint(stderr, agentCommandUsage)
			return 2
		case len(pos) == 1:
			id = pos[0]
			body, _ = json.Marshal(struct {
				ID string `json:"id"`
			}{ID: id})
		case command != "":
			env := map[string]string{}
			for _, kv := range envSet {
				k, v, ok := strings.Cut(kv, "=")
				if !ok || k == "" {
					fmt.Fprintf(stderr, "%s: --env wants NAME=VALUE, got %q\n", CLIName, kv)
					return 2
				}
				env[k] = v
			}
			args := []string(argList)
			if args == nil {
				args = []string{}
			}
			body, _ = json.Marshal(struct {
				Command string            `json:"command"`
				Args    []string          `json:"args"`
				Env     map[string]string `json:"env"`
			}{Command: command, Args: args, Env: env})
		default:
			fmt.Fprint(stderr, agentCommandUsage)
			return 2
		}
	} else {
		want := 1
		if verb == "catalog" {
			want = 0
		}
		if len(pos) != want {
			fmt.Fprint(stderr, agentCommandUsage)
			return 2
		}
		if want == 1 {
			id = pos[0]
		}
	}

	// The probe's own deadline is 90 s and authenticate's is 10 min; the
	// client waits a little past each so the server's verdict, not a
	// transport timeout, is what the owner reads.
	timeout := 2 * time.Minute
	if verb == "authenticate" {
		timeout = 11 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	srv, err := dialServer(ctx, *addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer srv.close()
	base := "/api/agents/" + url.PathEscape(id)

	var out []byte
	switch verb {
	case "probe":
		if err := srv.call(ctx, http.MethodPost, "/api/agents/probe", nil, body, &out); err != nil {
			printErr(stderr, err)
			return 1
		}
		var res appagent.ProbeResult
		if err := json.Unmarshal(out, &res); err != nil {
			printErr(stderr, err)
			return 1
		}
		if asJSON {
			printAgentBody(stdout, out)
		} else {
			printProbe(stdout, res)
		}
		if res.OK {
			return 0
		}
		return 1
	case "status", "models", "options":
		if err := srv.call(ctx, http.MethodGet, base+"/"+verb, nil, nil, &out); err != nil {
			printErr(stderr, err)
			return 1
		}
		if asJSON {
			printAgentBody(stdout, out)
			return 0
		}
		switch verb {
		case "status":
			var st appagent.Status
			if err := json.Unmarshal(out, &st); err != nil {
				printErr(stderr, err)
				return 1
			}
			printAgentStatus(stdout, st)
		case "models":
			var res struct {
				Data []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"data"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(out, &res); err != nil {
				printErr(stderr, err)
				return 1
			}
			for _, m := range res.Data {
				fmt.Fprintf(stdout, "%s\t%s\n", m.ID, m.Name)
			}
			if len(res.Data) == 0 && res.Reason != "" {
				fmt.Fprintln(stdout, res.Reason)
			}
		case "options":
			var res struct {
				Data []struct {
					ID      string `json:"id"`
					Current string `json:"current"`
					Choices []struct {
						Value string `json:"value"`
					} `json:"choices"`
				} `json:"data"`
			}
			if err := json.Unmarshal(out, &res); err != nil {
				printErr(stderr, err)
				return 1
			}
			for _, o := range res.Data {
				vals := make([]string, 0, len(o.Choices))
				for _, c := range o.Choices {
					vals = append(vals, c.Value)
				}
				fmt.Fprintf(stdout, "%s\t%s\t%s\n", o.ID, o.Current, strings.Join(vals, ","))
			}
		}
		return 0
	case "catalog":
		if err := srv.call(ctx, http.MethodGet, "/api/agents/catalog", nil, nil, &out); err != nil {
			printErr(stderr, err)
			return 1
		}
		if asJSON {
			printAgentBody(stdout, out)
			return 0
		}
		var res struct {
			Data []struct {
				ID    string `json:"id"`
				Label string `json:"label"`
			} `json:"data"`
		}
		if err := json.Unmarshal(out, &res); err != nil {
			printErr(stderr, err)
			return 1
		}
		for _, e := range res.Data {
			fmt.Fprintf(stdout, "%s\t%s\n", e.ID, e.Label)
		}
		return 0
	case "restart", "logout":
		var st appagent.Status
		if err := srv.call(ctx, http.MethodGet, base+"/status", nil, nil, &st); err != nil {
			printErr(stderr, err)
			return 1
		}
		printAgentState(stdout, "before", st)
		if err := srv.call(ctx, http.MethodPost, base+"/"+verb, nil, nil, nil); err != nil {
			printErr(stderr, err)
			return 1
		}
		// The after read decodes into a fresh value: pid, uptimeMs,
		// authNeeded, lastError, and canLogout are omitempty, so reusing
		// st would keep the before snapshot's fields the new body omits.
		var after appagent.Status
		if err := srv.call(ctx, http.MethodGet, base+"/status", nil, nil, &after); err != nil {
			printErr(stderr, err)
			return 1
		}
		printAgentState(stdout, "after", after)
		if verb == "restart" && after.State != "running" {
			fmt.Fprintln(stdout, "the next turn starts it again")
		}
		return 0
	case "authenticate":
		var st appagent.Status
		if err := srv.call(ctx, http.MethodGet, base+"/status", nil, nil, &st); err != nil {
			printErr(stderr, err)
			return 1
		}
		if method == "" {
			if len(st.AuthMethods) == 0 {
				fmt.Fprintf(stderr, "%s reports no sign-in methods right now; it may need none, or it has not started — try `%s agent probe %s`\n", id, CLIName, id)
				return 2
			}
			fmt.Fprintf(stderr, "%s offers these sign-in methods:\n", id)
			printAgentAuthMethods(stderr, st.AuthMethods)
			fmt.Fprintln(stderr, "pass one with --method")
			return 2
		}
		for _, m := range st.AuthMethods {
			if m.ID == method && m.Type == "terminal" {
				fmt.Fprintf(stderr, "sign-in method %q runs in a terminal; sign in with it from Settings → Agents in the web app\n", method)
				return 1
			}
		}
		body, _ := json.Marshal(struct {
			MethodID string `json:"methodId"`
		}{MethodID: method})
		// The sign-in can park a URL for the owner to open (a device-code
		// flow): while authenticate is in flight, poll status and print the
		// prompt the first time one appears.
		done := make(chan error, 1)
		go func() {
			done <- srv.call(ctx, http.MethodPost, base+"/authenticate", nil, body, nil)
		}()
		printed := false
		ticker := time.NewTicker(agentAuthPollInterval)
		defer ticker.Stop()
		for {
			select {
			case err := <-done:
				if err != nil {
					printErr(stderr, err)
					return 1
				}
				goto authenticated
			case <-ticker.C:
				var poll appagent.Status
				if err := srv.call(ctx, http.MethodGet, base+"/status", nil, nil, &poll); err == nil &&
					poll.SignInPrompt != nil && !printed {
					fmt.Fprintf(stdout, "open: %s\n%s\n", poll.SignInPrompt.URL, poll.SignInPrompt.Message)
					printed = true
				}
			case <-ctx.Done():
				printErr(stderr, ctx.Err())
				return 1
			}
		}
	authenticated:
		fmt.Fprintf(stdout, "signed in: %s with %s\n", id, method)
		var after appagent.Status
		if err := srv.call(ctx, http.MethodGet, base+"/status", nil, nil, &after); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "state: %s\n", after.State)
		if after.AuthNeeded {
			fmt.Fprintln(stdout, "auth needed: yes")
		} else {
			fmt.Fprintln(stdout, "auth needed: no")
		}
		return 0
	}
	return 2
}

// printAgentBody writes the server's answer verbatim, one trailing newline.
func printAgentBody(w io.Writer, raw []byte) {
	fmt.Fprint(w, string(raw))
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		fmt.Fprintln(w)
	}
}

// printProbe renders the probe verdict the wizard would show: usable or
// not, the models it listed, the sign-in it wants, and the failure.
func printProbe(w io.Writer, res appagent.ProbeResult) {
	if res.OK {
		fmt.Fprintln(w, "ok: yes")
	} else {
		fmt.Fprintln(w, "ok: no")
	}
	if len(res.Models) > 0 {
		fmt.Fprintf(w, "models: %s\n", strings.Join(res.Models, ", "))
	}
	if res.AuthNeeded {
		fmt.Fprintln(w, "auth needed: yes")
		printAgentAuthMethods(w, res.AuthMethods)
	}
	if res.TimedOut {
		fmt.Fprintf(w, "timed out: %s\n", res.Error)
	} else if res.Error != "" {
		fmt.Fprintf(w, "error: %s\n", res.Error)
	}
}

// printAgentAuthMethods lists sign-in methods, marking the ones that run
// in a terminal — those the CLI refuses to fake.
func printAgentAuthMethods(w io.Writer, methods []appagent.AuthMethod) {
	for _, m := range methods {
		line := fmt.Sprintf("  %s  %s", m.ID, m.Name)
		if m.Type == "terminal" {
			line += "  (terminal)"
		}
		fmt.Fprintln(w, line)
	}
}

// printAgentStatus renders the process state a status read carries.
func printAgentStatus(w io.Writer, st appagent.Status) {
	fmt.Fprintf(w, "state: %s\n", st.State)
	if st.PID > 0 {
		fmt.Fprintf(w, "pid: %d\n", st.PID)
	}
	if st.UptimeMs > 0 {
		fmt.Fprintf(w, "uptime: %s\n", (time.Duration(st.UptimeMs) * time.Millisecond).Round(time.Second))
	}
	if st.AuthNeeded {
		fmt.Fprintln(w, "auth needed: yes")
		printAgentAuthMethods(w, st.AuthMethods)
	}
	if st.CanLogout {
		fmt.Fprintln(w, "can log out: yes")
	}
	if st.LastError != "" {
		fmt.Fprintf(w, "last error: %s\n", st.LastError)
	}
}

// printAgentState renders one side of a restart/logout: the state, and the
// pid when a process is up.
func printAgentState(w io.Writer, label string, st appagent.Status) {
	fmt.Fprintf(w, "%s: %s", label, st.State)
	if st.PID > 0 {
		fmt.Fprintf(w, " (pid %d)", st.PID)
	}
	fmt.Fprintln(w)
}
