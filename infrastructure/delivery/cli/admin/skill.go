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

const skillUsage = `usage: ` + CLIName + ` skill <command> [flags]

Learned and authored skills, through the running server. Every command takes
--addr HOST:PORT (default $` + EnvAddr + `, else the configured port) and
--workspace PATH to select the workspace skill root.

  list                                  every catalog skill: name, level, pending
  show <name>                           one skill's detail and digest (JSON)
  read <name>                           the expanded skill or plugin command body
  level <name> <user|agent> --digest D  move who may change the skill
  delete <name> --digest D              delete a learned skill
  proposal list                         pending proposals
  proposal show <id>                    the whole file accept would write
  proposal accept <id> --digest D [--level agent|user]
  proposal dismiss <id> --reason TEXT

A digest is the one list/show returned. A 409 means the file or proposal moved
since that read; read it again before retrying.
`

type skillRowWire struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	Source       string `json:"source"`
	Path         string `json:"path"`
	Digest       string `json:"digest"`
	Level        string `json:"level"`
	Tracked      bool   `json:"tracked"`
	Changed      bool   `json:"changed"`
	ChangedCause string `json:"changedCause"`
	Pending      int    `json:"pending"`
	PendingStale int    `json:"pendingStale"`
}

type proposalRowWire struct {
	ID          string    `json:"id"`
	Op          string    `json:"op"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"createdAt"`
	Open        bool      `json:"open"`
	StaleCause  string    `json:"staleCause"`
}

type proposalReadWire struct {
	ID              string `json:"id"`
	Op              string `json:"op"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	File            string `json:"file"`
	Digest          string `json:"digest"`
	Open            bool   `json:"open"`
	StaleCause      string `json:"staleCause"`
	Unreadable      bool   `json:"unreadable"`
	UnreadableCause string `json:"unreadableCause"`
}

// Skill is the `nusashell skill` handler.
func Skill(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, skillUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, skillUsage)
		return 0
	case "proposal":
		return skillProposal(args[1:], stdout, stderr)
	}
	op, rest := args[0], args[1:]
	switch op {
	case "list", "show", "read", "level", "delete":
	default:
		fmt.Fprintf(stderr, "%s: unknown skill command %q\n", CLIName, op)
		fmt.Fprint(stderr, skillUsage)
		return 2
	}
	fs := flag.NewFlagSet("skill "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, skillUsage) }
	addr := fs.String("addr", "", "the server's HOST:PORT")
	workspace := fs.String("workspace", "", "the workspace skill root")
	digest := fs.String("digest", "", "the digest show returned")
	pos, err := parseInterleaved(fs, rest)
	if err != nil {
		return 2
	}
	need := map[string]int{"list": 0, "show": 1, "read": 1, "level": 2, "delete": 1}[op]
	if len(pos) != need {
		fmt.Fprintf(stderr, "%s: skill %s takes %d positional argument(s)\n", CLIName, op, need)
		fmt.Fprint(stderr, skillUsage)
		return 2
	}
	if (op == "level" || op == "delete") && *digest == "" {
		fmt.Fprintf(stderr, "%s: skill %s needs --digest\n", CLIName, op)
		return 2
	}
	if op == "level" && pos[1] != "user" && pos[1] != "agent" {
		fmt.Fprintf(stderr, "%s: skill level is user or agent, not %q\n", CLIName, pos[1])
		return 2
	}

	ctx := context.Background()
	srv, err := dialServer(ctx, *addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer srv.close()
	q := url.Values{}
	if *workspace != "" {
		q.Set("workspace", *workspace)
	}
	switch op {
	case "list":
		var list struct {
			Data []skillRowWire `json:"data"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/skills", q, nil, &list); err != nil {
			printErr(stderr, err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tLEVEL\tPENDING")
		for _, row := range list.Data {
			level := row.Level
			if level == "" {
				level = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\n", row.Name, level, row.Pending)
		}
		_ = tw.Flush()
		return 0
	case "show":
		var list struct {
			Data []skillRowWire `json:"data"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/skills", q, nil, &list); err != nil {
			printErr(stderr, err)
			return 1
		}
		for _, row := range list.Data {
			if row.Name != pos[0] {
				continue
			}
			raw, err := json.MarshalIndent(row, "", "  ")
			if err != nil {
				printErr(stderr, err)
				return 1
			}
			fmt.Fprintln(stdout, string(raw))
			return 0
		}
		fmt.Fprintf(stderr, "%s: no such skill %q\n", CLIName, pos[0])
		return 1
	case "read":
		var out struct {
			Data struct {
				Name string `json:"name"`
				Body string `json:"body"`
			} `json:"data"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/skills/"+url.PathEscape(pos[0]), q, nil, &out); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprint(stdout, out.Data.Body)
		if !strings.HasSuffix(out.Data.Body, "\n") {
			fmt.Fprintln(stdout)
		}
		return 0
	case "level":
		body, _ := json.Marshal(map[string]string{"level": pos[1], "digest": *digest})
		if err := srv.call(ctx, http.MethodPost, "/api/skills/"+url.PathEscape(pos[0])+"/level", q, body, nil); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "skill %s level set to %s\n", pos[0], pos[1])
		return 0
	case "delete":
		body, _ := json.Marshal(map[string]string{"digest": *digest})
		if err := srv.call(ctx, http.MethodDelete, "/api/skills/"+url.PathEscape(pos[0]), q, body, nil); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "skill %s deleted\n", pos[0])
		return 0
	}
	return 2
}

func skillProposal(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, skillUsage)
		return 2
	}
	op, rest := args[0], args[1:]
	switch op {
	case "list", "show", "accept", "dismiss":
	default:
		fmt.Fprintf(stderr, "%s: unknown skill proposal command %q\n", CLIName, op)
		fmt.Fprint(stderr, skillUsage)
		return 2
	}
	fs := flag.NewFlagSet("skill proposal "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, skillUsage) }
	addr := fs.String("addr", "", "the server's HOST:PORT")
	workspace := fs.String("workspace", "", "the workspace skill root")
	digest := fs.String("digest", "", "the digest proposal show returned")
	level := fs.String("level", "", "agent or user")
	reason := fs.String("reason", "", "why the proposal is dismissed")
	pos, err := parseInterleaved(fs, rest)
	if err != nil {
		return 2
	}
	need := map[string]int{"list": 0, "show": 1, "accept": 1, "dismiss": 1}[op]
	if len(pos) != need {
		fmt.Fprintf(stderr, "%s: skill proposal %s takes %d positional argument(s)\n", CLIName, op, need)
		fmt.Fprint(stderr, skillUsage)
		return 2
	}
	if op == "accept" && *digest == "" {
		fmt.Fprintf(stderr, "%s: skill proposal accept needs --digest\n", CLIName)
		return 2
	}
	if op == "accept" && *level != "" && *level != "agent" && *level != "user" {
		fmt.Fprintf(stderr, "%s: skill proposal level is agent or user, not %q\n", CLIName, *level)
		return 2
	}
	if op == "dismiss" && strings.TrimSpace(*reason) == "" {
		fmt.Fprintf(stderr, "%s: skill proposal dismiss needs --reason\n", CLIName)
		return 2
	}

	ctx := context.Background()
	srv, err := dialServer(ctx, *addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer srv.close()
	q := url.Values{}
	if *workspace != "" {
		q.Set("workspace", *workspace)
	}
	switch op {
	case "list":
		var list struct {
			Data []proposalRowWire `json:"data"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/skill-proposals", q, nil, &list); err != nil {
			printErr(stderr, err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tOP\tNAME\tOPEN\tSTALE")
		for _, row := range list.Data {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%s\n", row.ID, row.Op, row.Name, row.Open, cliterm.Sanitize(row.StaleCause))
		}
		_ = tw.Flush()
		return 0
	case "show":
		var got proposalReadWire
		if err := srv.call(ctx, http.MethodGet, "/api/skill-proposals/"+url.PathEscape(pos[0]), q, nil, &got); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "id: %s\nop: %s\nname: %s\ndigest: %s\nopen: %v\n", got.ID, got.Op, cliterm.Sanitize(got.Name), got.Digest, got.Open)
		if got.Unreadable {
			fmt.Fprintf(stdout, "unreadable: %s\n", cliterm.Sanitize(got.UnreadableCause))
			return 0
		}
		fmt.Fprintln(stdout)
		fmt.Fprint(stdout, got.File)
		if !strings.HasSuffix(got.File, "\n") {
			fmt.Fprintln(stdout)
		}
		return 0
	case "accept", "dismiss":
		body := map[string]string{"action": op}
		if op == "accept" {
			body["digest"] = *digest
			if *level != "" {
				body["level"] = *level
			}
		} else {
			body["reason"] = *reason
		}
		raw, _ := json.Marshal(body)
		if err := srv.call(ctx, http.MethodPost, "/api/skill-proposals/"+url.PathEscape(pos[0])+"/decide", q, raw, nil); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "proposal %s %sed\n", pos[0], op)
		return 0
	}
	return 2
}
