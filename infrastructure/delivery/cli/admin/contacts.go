package admin

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const contactsUsage = `usage: ` + CLIName + ` contacts <command> [flags]

Who may talk to the assistant on a chat channel (ADR-0015), through the
running server. Every command takes --addr HOST:PORT (default
$` + EnvAddr + `, else the configured port) and prints JSON.

  list [--q TEXT] [--limit N] [--all]
                                one page of contacts (50 per page, --limit
                                changes it); --q searches names and channel
                                ids; --all prints every page
  show ID                       one contact
  add --name S --policy P [--notes S] [--brief S] [--model M] [--id CHANNEL:ID]... [--answer on|off] [--off-channels LIST]
                                a new contact; --id repeats (a WhatsApp JID
                                such as whatsapp:6281234567890@s.whatsapp.net,
                                or telegram:123456789)
  set ID [--name S] [--policy P] [--notes S] [--brief S] [--model M] [--id CHANNEL:ID]... [--answer on|off] [--off-channels LIST]
                                change a contact; --id replaces its identities
  remove ID                     delete a contact (never the owner)
  merge INTO FROM               move FROM's identities into INTO, delete FROM
  suggestions                   contacts that may be one person (never merged)
  groups                        groups the assistant may answer in
  group-set --channel C --chat ID [--name S] [--brief S] [--model M] --ceiling P --member-default R
  group-remove --channel C --chat ID
  rule CHANNEL [refuse|ask|guest]   what a stranger's direct chat gets
  requests                      senders recently turned away
  dismiss --channel C --id ID   forget a turned-away sender

Policies: owner, trusted, guest, blocked (a group ceiling: owner, trusted,
guest). Rules and member defaults: refuse, ask (also tells you), guest.

--brief is the owner's brief about the contact (or group): relation,
language, register. It shapes tone only; it grants nothing. --model names
what serves their chats: agent:ID or provider/model; an empty --model
clears it back to the Chat channels model. A model applies to rooms
opened after the change; /use switches an existing room.

--answer off stops the assistant answering a person and keeps everything
set for them. --off-channels does that for the channels it lists only
(whatsapp, telegram, separated by commas; empty clears it). Both work on
your own contact too.
`

// parseServingModel turns a --model value into its JSON shape: agent:ID,
// provider/model, or empty for unset.
func parseServingModel(spec string) (map[string]string, bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return map[string]string{}, true
	}
	if agent, ok := strings.CutPrefix(spec, "agent:"); ok {
		agent = strings.TrimSpace(agent)
		if agent == "" {
			return nil, false
		}
		return map[string]string{"agent": agent}, true
	}
	provider, model, ok := strings.Cut(spec, "/")
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	if !ok || provider == "" || model == "" {
		return nil, false
	}
	return map[string]string{"provider": provider, "model": model}, true
}

// Contacts is the `nusashell contacts` handler.
func Contacts(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, contactsUsage)
		return 2
	}
	op, rest := args[0], args[1:]
	if op == "-h" || op == "--help" || op == "help" {
		fmt.Fprint(stdout, contactsUsage)
		return 0
	}
	fs := flag.NewFlagSet("contacts "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, contactsUsage) }
	addr := fs.String("addr", "", "the server's HOST:PORT")
	var (
		name, policy, notes, brief, modelSpec, channel, chat, ceiling, memberDefault, externalID string
		answer, offList                                                                          string
		ids                                                                                      repeated
		query                                                                                    string
		limit                                                                                    int
		all                                                                                      bool
	)
	switch op {
	case "add", "set":
		fs.StringVar(&name, "name", "", "")
		fs.StringVar(&policy, "policy", "", "")
		fs.StringVar(&notes, "notes", "", "")
		fs.StringVar(&brief, "brief", "", "")
		fs.StringVar(&modelSpec, "model", "", "")
		fs.Var(&ids, "id", "")
		fs.StringVar(&answer, "answer", "", "")
		fs.StringVar(&offList, "off-channels", "", "")
	case "group-set", "group-remove":
		fs.StringVar(&channel, "channel", "", "")
		fs.StringVar(&chat, "chat", "", "")
		if op == "group-set" {
			fs.StringVar(&name, "name", "", "")
			fs.StringVar(&brief, "brief", "", "")
			fs.StringVar(&modelSpec, "model", "", "")
			fs.StringVar(&ceiling, "ceiling", "", "")
			fs.StringVar(&memberDefault, "member-default", "", "")
		}
	case "dismiss":
		fs.StringVar(&channel, "channel", "", "")
		fs.StringVar(&externalID, "id", "", "")
	case "list":
		fs.StringVar(&query, "q", "", "")
		fs.IntVar(&limit, "limit", 50, "")
		fs.BoolVar(&all, "all", false, "")
	case "show", "remove", "merge", "suggestions", "groups", "rule", "requests":
	default:
		fmt.Fprintf(stderr, "%s: unknown contacts command %q\n", CLIName, op)
		fmt.Fprint(stderr, contactsUsage)
		return 2
	}
	pos, err := parseInterleaved(fs, rest)
	if err != nil {
		return 2
	}
	wantPos := map[string][2]int{"show": {1, 1}, "set": {1, 1}, "remove": {1, 1}, "merge": {2, 2}, "rule": {1, 2}}[op]
	if len(pos) < wantPos[0] || len(pos) > wantPos[1] {
		fmt.Fprintf(stderr, "%s: contacts %s takes %d-%d arguments, got %d\n", CLIName, op, wantPos[0], wantPos[1], len(pos))
		return 2
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	// Build the request before calling the server, so a usage mistake
	// fails without one.
	var identities []map[string]string
	for _, raw := range ids {
		ch, id, ok := strings.Cut(raw, ":")
		if !ok || ch == "" || id == "" {
			fmt.Fprintf(stderr, "%s: --id %q: expected CHANNEL:ID\n", CLIName, raw)
			return 2
		}
		identities = append(identities, map[string]string{"channel": ch, "externalId": id})
	}
	var method, path string
	var body any
	model, modelOK := parseServingModel(modelSpec)
	if (op == "add" || op == "set" || op == "group-set") && !modelOK {
		fmt.Fprintf(stderr, "%s: --model %q: expected agent:ID, provider/model, or empty to clear\n", CLIName, modelSpec)
		return 2
	}
	// Who the assistant answers: each field is sent only when its flag is.
	answering := map[string]any{}
	if given["answer"] {
		if answer != "on" && answer != "off" {
			fmt.Fprintf(stderr, "%s: --answer %q: expected on or off\n", CLIName, answer)
			return 2
		}
		answering["enabled"] = answer == "on"
	}
	if given["off-channels"] {
		off := []string{}
		if strings.TrimSpace(offList) != "" {
			for name := range strings.SplitSeq(offList, ",") {
				off = append(off, strings.TrimSpace(name))
			}
		}
		answering["offChannels"] = off
	}
	q := url.Values{}
	switch op {
	case "list":
		method, path = http.MethodGet, "/api/contacts"
	case "show":
		method, path = http.MethodGet, "/api/contacts/"+url.PathEscape(pos[0])
	case "add":
		if name == "" || policy == "" {
			fmt.Fprintf(stderr, "%s: contacts add needs --name and --policy\n", CLIName)
			return 2
		}
		if identities == nil {
			identities = []map[string]string{}
		}
		method, path = http.MethodPost, "/api/contacts"
		add := map[string]any{"name": name, "policy": policy, "notes": notes, "brief": brief, "model": model, "identities": identities}
		maps.Copy(add, answering)
		body = add
	case "set":
		patch := answering
		for flagName, v := range map[string]string{"name": name, "policy": policy, "notes": notes, "brief": brief} {
			if given[flagName] {
				patch[flagName] = v
			}
		}
		if given["model"] {
			patch["model"] = model
		}
		if given["id"] {
			patch["identities"] = identities
		}
		if len(patch) == 0 {
			fmt.Fprintf(stderr, "%s: contacts set needs at least one flag\n", CLIName)
			return 2
		}
		method, path, body = http.MethodPatch, "/api/contacts/"+url.PathEscape(pos[0]), patch
	case "remove":
		method, path = http.MethodDelete, "/api/contacts/"+url.PathEscape(pos[0])
	case "merge":
		method, path = http.MethodPost, "/api/contacts/"+url.PathEscape(pos[0])+"/merge"
		body = map[string]string{"from": pos[1]}
	case "suggestions":
		method, path = http.MethodGet, "/api/contact-suggestions"
	case "groups":
		method, path = http.MethodGet, "/api/contact-groups"
	case "group-set":
		if channel == "" || chat == "" || ceiling == "" || memberDefault == "" {
			fmt.Fprintf(stderr, "%s: contacts group-set needs --channel, --chat, --ceiling, and --member-default\n", CLIName)
			return 2
		}
		method, path = http.MethodPut, "/api/contact-groups"
		body = map[string]any{"channel": channel, "chatId": chat, "name": name, "brief": brief, "model": model, "ceiling": ceiling, "memberDefault": memberDefault}
	case "group-remove":
		if channel == "" || chat == "" {
			fmt.Fprintf(stderr, "%s: contacts group-remove needs --channel and --chat\n", CLIName)
			return 2
		}
		method, path = http.MethodDelete, "/api/contact-groups"
		q.Set("channel", channel)
		q.Set("chatId", chat)
	case "rule":
		path = "/api/contact-rules/" + url.PathEscape(pos[0])
		method = http.MethodGet
		if len(pos) == 2 {
			method, body = http.MethodPut, map[string]string{"unknownSender": pos[1]}
		}
	case "requests":
		method, path = http.MethodGet, "/api/contact-requests"
	case "dismiss":
		if channel == "" || externalID == "" {
			fmt.Fprintf(stderr, "%s: contacts dismiss needs --channel and --id\n", CLIName)
			return 2
		}
		method, path = http.MethodDelete, "/api/contact-requests"
		q.Set("channel", channel)
		q.Set("externalId", externalID)
	}
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv, err := dialServer(ctx, *addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer srv.close()
	if op == "list" {
		return contactsList(ctx, srv, stdout, stderr, query, limit, all)
	}
	var out []byte
	if err := srv.call(ctx, method, path, q, raw, &out); err != nil {
		printErr(stderr, err)
		return 1
	}
	if len(strings.TrimSpace(string(out))) == 0 {
		fmt.Fprintln(stdout, `{"ok": true}`)
		return 0
	}
	printJSON(stdout, out, false)
	return 0
}

// contactsList prints the paged contacts read: one page by default — the
// server's JSON verbatim, with a stderr note when more pages exist — or
// every page merged into one items array under --all.
func contactsList(ctx context.Context, srv *serverClient, stdout, stderr io.Writer, query string, limit int, all bool) int {
	pageSize := limit
	if all {
		pageSize = 200
	}
	var items []json.RawMessage
	var hasMore bool
	offset := 0
	for {
		q := url.Values{}
		q.Set("offset", strconv.Itoa(offset))
		q.Set("limit", strconv.Itoa(pageSize))
		if query != "" {
			q.Set("q", query)
		}
		var out []byte
		if err := srv.call(ctx, http.MethodGet, "/api/contacts", q, nil, &out); err != nil {
			printErr(stderr, err)
			return 1
		}
		var page struct {
			Items []json.RawMessage `json:"items"`
			Page  struct {
				Total   int  `json:"total"`
				HasMore bool `json:"hasMore"`
			} `json:"page"`
		}
		if err := json.Unmarshal(out, &page); err != nil {
			printErr(stderr, err)
			return 1
		}
		if !all {
			if page.Page.HasMore {
				fmt.Fprintf(stderr, "showing %d of %d contacts; pass --all for every page\n", len(page.Items), page.Page.Total)
			}
			printJSON(stdout, out, false)
			return 0
		}
		items = append(items, page.Items...)
		hasMore = page.Page.HasMore
		offset += len(page.Items)
		if !hasMore || len(page.Items) == 0 {
			break
		}
	}
	if items == nil {
		items = []json.RawMessage{}
	}
	raw, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	printJSON(stdout, raw, false)
	return 0
}
