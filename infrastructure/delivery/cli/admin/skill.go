package admin

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	cliterm "github.com/jahrulnr/nusashell/infrastructure/delivery/cli/term"
)

const skillUsage = `usage: ` + CLIName + ` skill <command> [flags]

Learned and authored skills, through the running server. Every command takes
--addr HOST:PORT (default $` + EnvAddr + `, else the configured port) and
--workspace PATH to select the workspace skill root.

  list                                  every catalog skill: name, level, the learned-skill byte budget, and the owner's skill count
  show <name>                           one skill's detail and digest (JSON)
  read <name>                           the expanded skill or plugin command body
  level <name> <user|agent> --digest D  move who may change the skill
  delete <name> --digest D              delete a learned skill
  change list [--limit N]               changes the loop applied, newest first
  change show <id>                      one change with the file it wrote
  change revert <id> [--reason TEXT]    undo an applied change

A digest is the one show returned. A 409 means the file moved since that
read, or the change can no longer be reverted; read it again before retrying.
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
}

type skillBudgetWire struct {
	Limit     int `json:"limit"`
	Used      int `json:"used"`
	Remaining int `json:"remaining"`
}

type changeRowWire struct {
	ID           string     `json:"id"`
	Op           string     `json:"op"`
	Skill        string     `json:"skill"`
	Status       string     `json:"status"`
	AppliedAt    time.Time  `json:"appliedAt"`
	RevertedAt   *time.Time `json:"revertedAt"`
	RevertReason string     `json:"revertReason"`
	Revertable   bool       `json:"revertable"`
	RevertBlock  string     `json:"revertBlock"`
	Reason       string     `json:"reason"`
}

type changeReadWire struct {
	changeRowWire
	File            string `json:"file"`
	PreviousFile    string `json:"previousFile"`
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
	case "change":
		return skillChange(args[1:], stdout, stderr)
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
			Data       []skillRowWire  `json:"data"`
			Budget     skillBudgetWire `json:"budget"`
			UserSkills int             `json:"userSkills"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/skills", q, nil, &list); err != nil {
			printErr(stderr, err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tLEVEL")
		for _, row := range list.Data {
			level := row.Level
			if level == "" {
				level = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\n", row.Name, level)
		}
		_ = tw.Flush()
		if list.Budget.Limit <= 0 {
			fmt.Fprintln(stdout, "learned-skill budget: none set (skills.catalog_max_bytes), so the loop cannot learn a skill")
		} else {
			fmt.Fprintf(stdout, "learned skills: %d of %d bytes used, %d left\n", list.Budget.Used, list.Budget.Limit, list.Budget.Remaining)
		}
		fmt.Fprintf(stdout, "your skills: %d, not counted against the budget\n", list.UserSkills)
		return 0
	case "show":
		// The list row no longer carries the digest: the detail read owns
		// it. The row's own fields still come from the list — queried by
		// name so a catalog past one page still finds it, paging until the
		// exact name turns up or the matching rows run out.
		lq := url.Values{}
		for k, vs := range q {
			lq[k] = vs
		}
		lq.Set("q", pos[0])
		lq.Set("limit", "200")
		var row *skillRowWire
		for read := 0; ; {
			lq.Set("offset", strconv.Itoa(read))
			var page struct {
				Data  []skillRowWire `json:"data"`
				Total int            `json:"total"`
			}
			if err := srv.call(ctx, http.MethodGet, "/api/skills", lq, nil, &page); err != nil {
				printErr(stderr, err)
				return 1
			}
			for i := range page.Data {
				if page.Data[i].Name == pos[0] {
					row = &page.Data[i]
					break
				}
			}
			read += len(page.Data)
			if row != nil || len(page.Data) == 0 || read >= page.Total {
				break
			}
		}
		if row == nil {
			fmt.Fprintf(stderr, "%s: no such skill %q\n", CLIName, pos[0])
			return 1
		}
		var detail struct {
			Data struct {
				Digest string `json:"digest"`
			} `json:"data"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/skills/"+url.PathEscape(pos[0]), q, nil, &detail); err != nil {
			printErr(stderr, err)
			return 1
		}
		row.Digest = detail.Data.Digest
		raw, err := json.MarshalIndent(row, "", "  ")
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

func skillChange(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, skillUsage)
		return 2
	}
	op, rest := args[0], args[1:]
	switch op {
	case "list", "show", "revert":
	default:
		fmt.Fprintf(stderr, "%s: unknown skill change command %q\n", CLIName, op)
		fmt.Fprint(stderr, skillUsage)
		return 2
	}
	fs := flag.NewFlagSet("skill change "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, skillUsage) }
	addr := fs.String("addr", "", "the server's HOST:PORT")
	workspace := fs.String("workspace", "", "the workspace skill root")
	limit := fs.Int("limit", 0, "how many changes to list, 1 to 200")
	reason := fs.String("reason", "", "why the change is reverted")
	pos, err := parseInterleaved(fs, rest)
	if err != nil {
		return 2
	}
	need := map[string]int{"list": 0, "show": 1, "revert": 1}[op]
	if len(pos) != need {
		fmt.Fprintf(stderr, "%s: skill change %s takes %d positional argument(s)\n", CLIName, op, need)
		fmt.Fprint(stderr, skillUsage)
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
		if *limit != 0 {
			q.Set("limit", fmt.Sprint(*limit))
		}
		var list struct {
			Data []changeRowWire `json:"data"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/skill-changes", q, nil, &list); err != nil {
			printErr(stderr, err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tOP\tSKILL\tSTATUS\tAPPLIED\tREVERT")
		for _, row := range list.Data {
			revert := "yes"
			if !row.Revertable {
				revert = cliterm.Sanitize(row.RevertBlock)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", row.ID, row.Op, cliterm.Sanitize(row.Skill), row.Status,
				row.AppliedAt.Local().Format("2006-01-02 15:04"), revert)
		}
		_ = tw.Flush()
		return 0
	case "show":
		var got changeReadWire
		if err := srv.call(ctx, http.MethodGet, "/api/skill-changes/"+url.PathEscape(pos[0]), q, nil, &got); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "id: %s\nop: %s\nskill: %s\nstatus: %s\nreason: %s\n", got.ID, got.Op, cliterm.Sanitize(got.Skill), got.Status, cliterm.Sanitize(got.Reason))
		if got.Status == "reverted" && got.RevertReason != "" {
			fmt.Fprintf(stdout, "revert reason: %s\n", cliterm.Sanitize(got.RevertReason))
		}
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
	case "revert":
		raw, _ := json.Marshal(map[string]string{"reason": strings.TrimSpace(*reason)})
		if err := srv.call(ctx, http.MethodPost, "/api/skill-changes/"+url.PathEscape(pos[0])+"/revert", q, raw, nil); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "change %s reverted\n", pos[0])
		return 0
	}
	return 2
}
