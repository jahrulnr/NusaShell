package admin

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const chatImportUsage = `usage: ` + CLIName + ` chat-import <preview|confirm> [flags]

Import a conversation export through the running server — the same use
case the import API serves. The file's bytes go to the server unchanged:
this command never parses, plans, or rewrites the document, and it never
opens conversation storage itself.

  preview --file PATH [--addr HOST:PORT]
      POST the export document and print the plan JSON, including the
      opaque ` + "`state`" + ` token a confirm needs.
  confirm --file PATH --state STATE --yes [--addr HOST:PORT]
      apply the import the preview described. --state is the preview
      response's ` + "`state`" + ` value, sent back as If-Match; the same
      file must go up again — the server refuses changed bytes as stale.
      --yes is required: an import can overwrite a room.

--addr HOST:PORT selects the server (default $` + EnvAddr + `, else the
configured port). Exit codes: 0 success, 1 server/runtime failure,
2 usage error.
`

// ChatImport is the `nusashell chat-import` handler — a thin boundary
// over the running server's import API. preview and confirm each stream
// the export file to their endpoint verbatim; confirm adds the preview's
// state token as a strong If-Match entity-tag. There is no local
// planning, no re-preview, and no retry: a stale or busy answer is the
// server's verdict, printed as-is.
func ChatImport(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, chatImportUsage)
		return 2
	}
	op, rest := args[0], args[1:]
	if op == "-h" || op == "--help" || op == "help" {
		fmt.Fprint(stdout, chatImportUsage)
		return 0
	}
	switch op {
	case "preview":
		return chatImportPreview(rest, stdout, stderr)
	case "confirm":
		return chatImportConfirm(rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "%s: unknown chat-import command %q\n", CLIName, op)
		fmt.Fprint(stderr, chatImportUsage)
		return 2
	}
}

// chatImportFlagSet is the shared flag scaffold: every subcommand takes
// --addr and rejects positional arguments.
type chatImportFlagSet struct {
	*flag.FlagSet
	addr *string
}

func newChatImportFlagSet(name string, stderr io.Writer) *chatImportFlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, chatImportUsage) }
	return &chatImportFlagSet{FlagSet: fs, addr: fs.String("addr", "", "server host:port (default $"+EnvAddr+" or the configured port)")}
}

// openImportFile opens the export once and proves it is a regular file;
// the caller owns the close. Stat runs on the opened handle so the
// checked file is the sent file.
func openImportFile(path string, stderr io.Writer) (*os.File, int64, int) {
	f, err := os.Open(path)
	if err != nil {
		printErr(stderr, err)
		return nil, 0, 1
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		printErr(stderr, err)
		return nil, 0, 1
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		fmt.Fprintf(stderr, "%s: --file %s is not a regular file\n", CLIName, path)
		return nil, 0, 1
	}
	return f, fi.Size(), 0
}

func chatImportPreview(args []string, stdout, stderr io.Writer) int {
	cf := newChatImportFlagSet("chat-import preview", stderr)
	file := cf.String("file", "", "export document to send (.json from GET /api/conversations/{id}/export)")
	if err := cf.Parse(args); err != nil || cf.NArg() != 0 || *file == "" {
		if err == nil {
			fmt.Fprintln(stderr, CLIName+": chat-import preview needs --file PATH")
		}
		return 2
	}
	f, size, code := openImportFile(*file, stderr)
	if code != 0 {
		return code
	}
	defer f.Close()

	s, err := dialServer(context.Background(), *cf.addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer s.close()

	req, err := s.requestStream(context.Background(), "POST", "/api/conversations/import/preview", nil, f, size, "application/json")
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	var raw []byte
	if err := s.send(req, "POST", "/api/conversations/import/preview", &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}

func chatImportConfirm(args []string, stdout, stderr io.Writer) int {
	cf := newChatImportFlagSet("chat-import confirm", stderr)
	file := cf.String("file", "", "the same export document the preview sent")
	state := cf.String("state", "", "the preview response's state token")
	yes := cf.Bool("yes", false, "confirm the import — required")
	if err := cf.Parse(args); err != nil || cf.NArg() != 0 {
		return 2
	}
	if *file == "" {
		fmt.Fprintln(stderr, CLIName+": chat-import confirm needs --file PATH")
		return 2
	}
	if *state == "" {
		fmt.Fprintln(stderr, CLIName+": chat-import confirm needs --state STATE (the preview response's state)")
		return 2
	}
	if !validImportStateToken(*state) {
		fmt.Fprintln(stderr, CLIName+": --state is not a preview state token")
		return 2
	}
	if !*yes {
		fmt.Fprintln(stderr, CLIName+": chat-import confirm requires --yes")
		return 2
	}
	f, size, code := openImportFile(*file, stderr)
	if code != 0 {
		return code
	}
	defer f.Close()

	s, err := dialServer(context.Background(), *cf.addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer s.close()

	req, err := s.requestStream(context.Background(), "POST", "/api/conversations/import", nil, f, size, "application/json")
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	// One strong quoted entity-tag — the shape the server demands; the
	// token's own characters are already proven header-safe.
	req.Header.Set("If-Match", `"`+*state+`"`)
	var raw []byte
	if err := s.send(req, "POST", "/api/conversations/import", &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}

// validImportStateToken proves the --state value can ride an If-Match
// header as one strong entity-tag: hex digits and dots only, bounded
// length, both halves of <app>.<digest> present. The CLI checks shape
// only — the server owns the digest's meaning.
func validImportStateToken(s string) bool {
	if len(s) == 0 || len(s) > 512 {
		return false
	}
	dot := strings.LastIndexByte(s, '.')
	if dot <= 0 || dot == len(s)-1 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' || ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F') {
			continue
		}
		return false
	}
	return true
}
