package admin

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const modelListUsage = `usage: ` + CLIName + ` model list (--agent <id> | --provider <id>) [--addr HOST:PORT] [--json]

The catalog a runtime can use, through the running server. Exactly one of
--agent and --provider. Neither, or both, is a usage error and does not
call the server. The command does not start an agent. A provider catalog
lists the models a thread can use. "current" marks the one new threads
start on; a default outside the list marks no row.

--json prints one ModelCatalog object. known lists each model. A known
empty catalog prints "no models". "credential: broken", "broken" in the
JSON, means the provider's key or sign-in does not resolve. unknown prints
unknown, the default that applies, and the reason — it does not print a
list.
`

type catalogModel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Current bool   `json:"current"`
}

type catalogDefault struct {
	ID string `json:"id"`
	By string `json:"by"`
}

// catalogDoc is one ModelCatalog. Data is omitted when the catalog is
// unknown; a pointer distinguishes that from a known empty list.
type catalogDoc struct {
	Status  string          `json:"status"`
	Source  string          `json:"source"`
	Data    *[]catalogModel `json:"data,omitempty"`
	Default *catalogDefault `json:"default,omitempty"`
	Broken  bool            `json:"broken,omitempty"`
	Reason  string          `json:"reason,omitempty"`
}

func modelList(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "-h", "--help", "help":
			fmt.Fprint(stdout, modelListUsage)
			return 0
		}
	}
	fs := flag.NewFlagSet("model list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, modelListUsage) }
	addr := fs.String("addr", "", "the server's HOST:PORT")
	agent := fs.String("agent", "", "list this agent's catalog")
	provider := fs.String("provider", "", "list this provider's catalog")
	rawOut := fs.Bool("json", false, "print one ModelCatalog object")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 0 || (*agent == "") == (*provider == "") {
		fmt.Fprint(stderr, modelListUsage)
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv, err := dialServer(ctx, *addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer srv.close()

	path := "/api/providers/" + url.PathEscape(*provider) + "/models"
	if *agent != "" {
		path = "/api/agents/" + url.PathEscape(*agent) + "/models"
	}
	var raw []byte
	if err := srv.call(ctx, http.MethodGet, path, nil, nil, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	doc, err := decodeCatalog(raw)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	return writeCatalog(stdout, stderr, doc, *rawOut)
}

// decodeCatalog reads a catalog route's body. A missing status is not a
// catalog. Unknown drops any data the body carried, so a list is never
// how unknown is spelled.
func decodeCatalog(raw []byte) (catalogDoc, error) {
	var in struct {
		Status  string          `json:"status"`
		Source  string          `json:"source"`
		Data    json.RawMessage `json:"data"`
		Default *catalogDefault `json:"default"`
		Broken  bool            `json:"broken"`
		Reason  string          `json:"reason"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return catalogDoc{}, err
	}
	if in.Status != "known" && in.Status != "unknown" {
		return catalogDoc{}, fmt.Errorf("catalog has no status")
	}
	if in.Status == "unknown" {
		return catalogDoc{Status: in.Status, Source: in.Source, Default: in.Default, Reason: in.Reason}, nil
	}
	if len(in.Data) == 0 || string(in.Data) == "null" {
		return catalogDoc{}, fmt.Errorf("known catalog has no data")
	}
	rows := []catalogModel{}
	if err := json.Unmarshal(in.Data, &rows); err != nil {
		return catalogDoc{}, err
	}
	return catalogDoc{Status: "known", Source: in.Source, Data: &rows, Broken: in.Broken}, nil
}

func writeCatalog(stdout, stderr io.Writer, doc catalogDoc, jsonOut bool) int {
	if doc.Status != "known" && doc.Status != "unknown" {
		fmt.Fprintln(stderr, CLIName+": catalog has no status")
		return 1
	}
	if doc.Status == "unknown" {
		doc.Data = nil
	}
	if jsonOut {
		raw, err := json.Marshal(doc)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintln(stdout, string(raw))
		return 0
	}
	if doc.Status == "unknown" {
		fmt.Fprintln(stdout, "unknown")
		fmt.Fprintln(stdout, defaultLine(doc.Default))
		if doc.Reason != "" {
			fmt.Fprintln(stdout, doc.Reason)
		}
		return 0
	}
	if doc.Broken {
		fmt.Fprintln(stdout, "credential: broken")
	}
	if doc.Data == nil || len(*doc.Data) == 0 {
		fmt.Fprintln(stdout, "no models")
		return 0
	}
	for _, m := range *doc.Data {
		line := m.ID + "  " + m.Name
		if m.Current {
			line += "  current"
		}
		fmt.Fprintln(stdout, line)
	}
	return 0
}

func defaultLine(d *catalogDefault) string {
	if d == nil || d.By == "" || d.By == "unset" {
		return "default: unset"
	}
	if d.ID == "" {
		return "default: (" + d.By + ")"
	}
	return "default: " + d.ID + " (" + d.By + ")"
}
