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
)

const skillUsage = `usage: ` + CLIName + ` skill <command> [flags]

Learned and authored skills, through the running server. Every command takes
--addr HOST:PORT (default $` + EnvAddr + `, else the configured port) and
--workspace PATH to select the workspace skill root.

  list                                  every catalog skill: name, source, group, and path
  show <name>                           one skill's detail and digest (JSON)
  read <name>                           the expanded skill or plugin command body
  delete <name> --digest D              delete a learned skill

A digest is the one show returned. A 409 means the file moved since that
read; read it again before retrying. Delete removes a learned skill — the
ones the server learned — while skills of every other root stay.
`

type skillRowWire struct {
	Name        string `json:"name"`
	Command     bool   `json:"command,omitempty"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Group       string `json:"group"`
	Path        string `json:"path"`
	Digest      string `json:"digest"`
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
	}
	op, rest := args[0], args[1:]
	switch op {
	case "list", "show", "read", "delete":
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
	need := map[string]int{"list": 0, "show": 1, "read": 1, "delete": 1}[op]
	if len(pos) != need {
		fmt.Fprintf(stderr, "%s: skill %s takes %d positional argument(s)\n", CLIName, op, need)
		fmt.Fprint(stderr, skillUsage)
		return 2
	}
	if op == "delete" && *digest == "" {
		fmt.Fprintf(stderr, "%s: skill delete needs --digest\n", CLIName)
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
			Data    []skillRowWire `json:"data"`
			Total   int            `json:"total"`
			Catalog int            `json:"catalog"`
			Learned struct {
				Dir   string `json:"dir"`
				Count int    `json:"count"`
			} `json:"learned"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/skills", q, nil, &list); err != nil {
			printErr(stderr, err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSOURCE\tGROUP\tPATH")
		for _, row := range list.Data {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", row.Name, row.Source, row.Group, row.Path)
		}
		_ = tw.Flush()
		if list.Total < list.Catalog {
			fmt.Fprintf(stdout, "showing %d of %d catalog skills\n", list.Total, list.Catalog)
		}
		fmt.Fprintf(stdout, "learned skills: %d in %s\n", list.Learned.Count, list.Learned.Dir)
		return 0
	case "show":
		var detail struct {
			Data json.RawMessage `json:"data"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/skills/"+url.PathEscape(pos[0]), q, nil, &detail); err != nil {
			printErr(stderr, err)
			return 1
		}
		var pretty any
		if err := json.Unmarshal(detail.Data, &pretty); err != nil {
			printErr(stderr, err)
			return 1
		}
		raw, err := json.MarshalIndent(pretty, "", "  ")
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintln(stdout, string(raw))
		return 0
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
