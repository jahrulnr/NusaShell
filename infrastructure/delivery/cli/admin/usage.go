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
	"sync"
	"time"

	cliterm "github.com/jahrulnr/nusashell/infrastructure/delivery/cli/term"
	dtransport "github.com/jahrulnr/nusashell/infrastructure/delivery/transport"
)

const usageCommandUsage = `usage: ` + CLIName + ` usage [agent:<id> | provider:<id>] [--refresh] [--json] [--addr HOST:PORT]

How much of each agent's and provider's plan allowance is spent, as the
running server last read it from the provider: each window's percent used
and when it resets. Nothing is sent to a model, and no agent is started.

Without a subject it lists every agent and provider the server has read.
One that reports no usage prints "no usage meter". A failed read prints
the error, with the last good reading marked stale.

  --refresh  read from the provider again first (the named subject, or all)
  --json     print {"readings": [...]} in the PlanUsage shape of GET /api/usage
`

// Usage prints the server's plan-usage readings.
func Usage(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "-h", "--help", "help":
			fmt.Fprint(stdout, usageCommandUsage)
			return 0
		}
	}
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usageCommandUsage) }
	addr := fs.String("addr", "", "the server's HOST:PORT")
	refresh := fs.Bool("refresh", false, "read from the provider again first")
	rawOut := fs.Bool("json", false, "print the readings as JSON")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) > 1 {
		fmt.Fprint(stderr, usageCommandUsage)
		return 2
	}
	var kind, id string
	if len(pos) == 1 {
		var ok bool
		kind, id, ok = strings.Cut(pos[0], ":")
		if !ok || id == "" || (kind != "agent" && kind != "provider") {
			fmt.Fprintf(stderr, "%s: subject %q: want agent:<id> or provider:<id>\n", CLIName, pos[0])
			return 2
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	srv, err := dialServer(ctx, *addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer srv.close()

	// A refresh that fails still leaves its error in the server's reading,
	// so only a named subject's refresh failure is reported on its own —
	// that is where an unknown id surfaces — and its last reading, if any,
	// still prints below it.
	code := 0
	if *refresh && id != "" {
		if err := srv.call(ctx, http.MethodPost, "/api/usage/"+kind+"/"+url.PathEscape(id)+"/refresh", nil, []byte("{}"), nil); err != nil {
			printErr(stderr, err)
			code = 1
		}
	}
	if *refresh && id == "" {
		var agents struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := srv.call(ctx, http.MethodGet, "/api/agents", nil, nil, &agents); err != nil {
			printErr(stderr, err)
			return 1
		}
		subjects := make([]string, 0, len(agents.Data))
		for _, a := range agents.Data {
			subjects = append(subjects, "agent/"+url.PathEscape(a.ID))
		}
		for offset := 0; ; {
			var page struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
				Page struct {
					HasMore bool `json:"hasMore"`
				} `json:"page"`
			}
			query := url.Values{"offset": {strconv.Itoa(offset)}, "limit": {"100"}}
			if err := srv.call(ctx, http.MethodGet, "/api/providers", query, nil, &page); err != nil {
				printErr(stderr, err)
				return 1
			}
			for _, p := range page.Data {
				subjects = append(subjects, "provider/"+url.PathEscape(p.ID))
			}
			offset += len(page.Data)
			if !page.Page.HasMore || len(page.Data) == 0 {
				break
			}
		}
		// Each read waits on a different provider; asking them together
		// keeps the command as slow as the slowest one, not their sum.
		var wg sync.WaitGroup
		for _, subject := range subjects {
			wg.Go(func() {
				_ = srv.call(ctx, http.MethodPost, "/api/usage/"+subject+"/refresh", nil, []byte("{}"), nil)
			})
		}
		wg.Wait()
	}

	var doc struct {
		Readings []dtransport.PlanUsagePayload `json:"readings"`
	}
	if err := srv.call(ctx, http.MethodGet, "/api/usage", nil, nil, &doc); err != nil {
		printErr(stderr, err)
		return 1
	}
	if id != "" {
		kept := doc.Readings[:0]
		for _, r := range doc.Readings {
			if r.Kind == kind && r.ID == id {
				kept = append(kept, r)
			}
		}
		doc.Readings = kept
		if len(doc.Readings) == 0 {
			// A refresh that already failed said why; a hint to refresh
			// would only repeat what just went wrong.
			if code == 0 {
				fmt.Fprintf(stderr, "%s: no usage reading for %s:%s yet — try --refresh\n", CLIName, kind, id)
			}
			return 1
		}
	}
	if *rawOut {
		if doc.Readings == nil {
			doc.Readings = []dtransport.PlanUsagePayload{}
		}
		out, err := json.Marshal(doc)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintln(stdout, string(out))
		return code
	}
	if len(doc.Readings) == 0 {
		fmt.Fprintln(stdout, "no usage readings yet — try --refresh")
		return 0
	}

	now := time.Now()
	ago := func(d time.Duration) string {
		switch {
		case d < time.Minute:
			return "just now"
		case d < time.Hour:
			return fmt.Sprintf("%dm ago", int(d.Minutes()))
		case d < 48*time.Hour:
			return fmt.Sprintf("%dh ago", int(d.Hours()))
		default:
			return fmt.Sprintf("%dd ago", int(d.Hours()/24))
		}
	}
	for i, r := range doc.Readings {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		head := r.Kind + ":" + r.ID
		if r.Name != "" && r.Name != r.ID {
			head += "  " + r.Name
		}
		if r.Provider != "" || r.Plan != "" {
			head += "  (" + strings.TrimSpace(r.Provider+" "+r.Plan) + ")"
		}
		fmt.Fprintln(stdout, cliterm.Sanitize(head))
		windows := make([]dtransport.PlanUsageWindowPayload, 0, 2+len(r.Others))
		for _, w := range []*dtransport.PlanUsageWindowPayload{r.Primary, r.Secondary} {
			if w != nil {
				windows = append(windows, *w)
			}
		}
		windows = append(windows, r.Others...)
		if len(windows) == 0 && r.Error == "" && r.Balance == nil && r.Spend == nil {
			fmt.Fprintln(stdout, "  no usage meter")
			continue
		}
		for _, w := range windows {
			label := w.Label
			if label == "" && w.WindowMinutes != nil {
				switch m := *w.WindowMinutes; {
				case m%(24*60) == 0:
					label = fmt.Sprintf("%dd", m/(24*60))
				case m%60 == 0:
					label = fmt.Sprintf("%dh", m/60)
				default:
					label = fmt.Sprintf("%dm", m)
				}
			}
			if label == "" {
				label = "window"
			}
			line := fmt.Sprintf("  %-8s %5.1f%% used", label, w.UsedPercent)
			if w.ResetsAt != nil {
				in := w.ResetsAt.Sub(now).Round(time.Minute)
				at := w.ResetsAt.Local().Format("Mon 02 Jan 15:04")
				switch {
				case in <= 0:
					// The window rolled over after this reading; its percent
					// is from the previous window.
					line += "  reset " + at + " — already passed, --refresh to read the new window"
				case in >= 48*time.Hour:
					line += fmt.Sprintf("  resets %s (in %dd%dh)", at, int(in.Hours())/24, int(in.Hours())%24)
				default:
					line += fmt.Sprintf("  resets %s (in %dh%02dm)", at, int(in.Hours()), int(in.Minutes())%60)
				}
			}
			fmt.Fprintln(stdout, cliterm.Sanitize(line))
		}
		if r.Balance != nil {
			line := "  balance " + moneyText(r.Balance.Amount, r.Balance.Currency)
			if r.Balance.Tone == "warn" || r.Balance.Tone == "bad" {
				line += " (" + r.Balance.Tone + ")"
			}
			fmt.Fprintln(stdout, cliterm.Sanitize(line))
		}
		if r.Spend != nil {
			fmt.Fprintln(stdout, cliterm.Sanitize(
				"  spend today "+moneyText(r.Spend.Today, r.Spend.Currency)+
					" · this month "+moneyText(r.Spend.Month, r.Spend.Currency)))
		}
		if r.Error != "" {
			note := "  error: " + r.Error
			if r.Stale {
				note += " — the windows above are stale"
			}
			fmt.Fprintln(stdout, cliterm.Sanitize(note))
		}
		if r.ReadAt != nil {
			fmt.Fprintln(stdout, "  read "+ago(now.Sub(*r.ReadAt)))
		}
	}
	return code
}

// moneySymbol prints the currency's display symbol: "$" for USD, "¥" for
// CNY, the code plus a space for anything else, and nothing when the
// reading carries no currency.
func moneySymbol(currency string) string {
	switch currency {
	case "USD":
		return "$"
	case "CNY":
		return "¥"
	case "":
		return ""
	default:
		return currency + " "
	}
}

// moneyText prints the server's decimal string verbatim with the sign
// ahead of the symbol: "-$0.50", never "$-0.50".
func moneyText(amount, currency string) string {
	sign := ""
	if strings.HasPrefix(amount, "-") {
		sign, amount = "-", strings.TrimPrefix(amount, "-")
	}
	return sign + moneySymbol(currency) + amount
}
