package admin

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const restoreUsage = `usage: ` + CLIName + ` restore <command> [flags]

Restore a NusaShell backup archive through the running server — the same
use case the WebUI's Settings → Backup & restore page drives. Every
command talks to the live server over its loopback API (` + EnvAddr + `
or --addr); nothing here opens or writes storage directly, and a
confirmed restore applies at the next boot the server requests.

  preview --file PATH [--password-stdin]
      upload an archive and print the restore state as JSON. A sealed
      .nsbak needs --password-stdin (one line, never argv); without it
      the state prints ` + "`locked`" + ` and nothing is confirmed.
  confirm --mode replace|extend [--categories a,b] [--restore-owner-password] --yes
      stage the restore and request the restart; prints the job's opening
      progress JSON and exits — the server applies it at next boot.
  status    print the current restore state as JSON.
  discard   drop the staged intake.

--addr HOST:PORT selects the server (default $` + EnvAddr + `, else the
configured port). Exit codes: 0 success, 1 server/runtime failure,
2 usage error.
`

// Restore is the `nusashell restore` handler — a thin boundary over the
// running server's restore API. It never opens storage itself: the
// archive streams to POST /api/restore/upload, unlock and confirm post
// their JSON bodies, and status/discard are plain GET/DELETE.
func Restore(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, restoreUsage)
		return 2
	}
	op, rest := args[0], args[1:]
	if op == "-h" || op == "--help" || op == "help" {
		fmt.Fprint(stdout, restoreUsage)
		return 0
	}
	switch op {
	case "preview":
		return restorePreview(rest, stdin, stdout, stderr)
	case "confirm":
		return restoreConfirm(rest, stdout, stderr)
	case "status":
		return restoreStatus(rest, stdout, stderr)
	case "discard":
		return restoreDiscard(rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "%s: unknown restore command %q\n", CLIName, op)
		fmt.Fprint(stderr, restoreUsage)
		return 2
	}
}

// restoreIntake mirrors the server's intake DTO — only the fields the
// CLI branches on.
type restoreIntake struct {
	State  string `json:"state"`
	Sealed bool   `json:"sealed"`
	Reason *struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	} `json:"reason"`
}

// restoreFlagSet is the shared flag scaffold: every subcommand takes
// --addr and rejects positional arguments.
type restoreFlagSet struct {
	*flag.FlagSet
	addr *string
}

func newRestoreFlagSet(name string, stderr io.Writer) *restoreFlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, restoreUsage) }
	return &restoreFlagSet{FlagSet: fs, addr: fs.String("addr", "", "server host:port (default $"+EnvAddr+" or the configured port)")}
}

func restorePreview(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	rf := newRestoreFlagSet("restore preview", stderr)
	file := rf.String("file", "", "archive to upload (.zip or sealed .nsbak)")
	pwStdin := rf.Bool("password-stdin", false, "read the archive password from one stdin line")
	if err := rf.Parse(args); err != nil || rf.NArg() != 0 || *file == "" {
		if err == nil {
			fmt.Fprintln(stderr, CLIName+": restore preview needs --file PATH")
		}
		return 2
	}
	fi, err := os.Stat(*file)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	if !fi.Mode().IsRegular() {
		fmt.Fprintf(stderr, "%s: --file %s is not a regular file\n", CLIName, *file)
		return 1
	}
	f, err := os.Open(*file)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer f.Close()

	s, err := dialServer(context.Background(), *rf.addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer s.close()

	// The archive streams to the upload endpoint — never buffered,
	// never through the JSON path.
	query := url.Values{"name": {filepath.Base(*file)}}
	req, err := s.requestStream(context.Background(), "POST", "/api/restore/upload", query, f, fi.Size(), "application/octet-stream")
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	var intake restoreIntake
	if err := s.send(req, "POST", "/api/restore/upload", &intake); err != nil {
		printErr(stderr, err)
		return 1
	}

	if intake.State == "locked" {
		if !*pwStdin {
			// Nothing to unlock with — print the state so the owner sees
			// the intake is waiting on a password.
			return printRestoreState(s, stdout, stderr)
		}
		password, err := readSecretLine(stdin, io.Discard, "")
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		body, _ := json.Marshal(map[string]string{"password": password})
		if err := s.call(context.Background(), "POST", "/api/restore/unlock", nil, body, &intake); err != nil {
			// The server's detail is already sanitized — a wrong
			// password or damaged file, never the password itself.
			printErr(stderr, err)
			return 1
		}
	}
	if intake.State == "invalid" {
		if intake.Reason != nil {
			fmt.Fprintf(stderr, "%s: archive invalid: %s\n", CLIName, intake.Reason.Detail)
		} else {
			fmt.Fprintf(stderr, "%s: archive invalid\n", CLIName)
		}
		return 1
	}
	return printRestoreState(s, stdout, stderr)
}

// printRestoreState GETs /api/restore and writes the JSON answer to
// stdout verbatim — intake, preview, lastResult, and confirm progress.
func printRestoreState(s *serverClient, stdout, stderr io.Writer) int {
	var raw []byte
	if err := s.call(context.Background(), "GET", "/api/restore", nil, nil, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}

func restoreConfirm(args []string, stdout, stderr io.Writer) int {
	rf := newRestoreFlagSet("restore confirm", stderr)
	mode := rf.String("mode", "", "restore mode: replace or extend")
	catsRaw := rf.String("categories", "", "comma-separated categories for extend (required there)")
	restoreOwner := rf.Bool("restore-owner-password", false, "keep the archive's owner password (only when the preview offers it)")
	yes := rf.Bool("yes", false, "confirm the restore — required")
	if err := rf.Parse(args); err != nil || rf.NArg() != 0 {
		return 2
	}
	if *mode != "replace" && *mode != "extend" {
		fmt.Fprintf(stderr, "%s: --mode must be replace or extend\n", CLIName)
		return 2
	}
	if !*yes {
		fmt.Fprintln(stderr, CLIName+": restore confirm requires --yes")
		return 2
	}
	var cats []string
	for _, c := range strings.Split(*catsRaw, ",") {
		if c = strings.TrimSpace(c); c != "" {
			cats = append(cats, c)
		}
	}
	body, _ := json.Marshal(struct {
		Mode                 string   `json:"mode"`
		Categories           []string `json:"categories,omitempty"`
		RestoreOwnerPassword bool     `json:"restoreOwnerPassword"`
	}{Mode: *mode, Categories: cats, RestoreOwnerPassword: *restoreOwner})

	s, err := dialServer(context.Background(), *rf.addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	// The deferred close releases this client's shared storage lease
	// when the command exits — before the server's restart can take
	// the boot's exclusive lease. Never poll through the restart.
	defer s.close()

	// 202 carries the job's opening progress; the command prints it and
	// exits — polling through the restart is the caller's choice, not
	// this command's.
	var raw []byte
	if err := s.call(context.Background(), "POST", "/api/restore/confirm", nil, body, &raw); err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, string(raw))
	return 0
}

func restoreStatus(args []string, stdout, stderr io.Writer) int {
	rf := newRestoreFlagSet("restore status", stderr)
	if err := rf.Parse(args); err != nil || rf.NArg() != 0 {
		return 2
	}
	s, err := dialServer(context.Background(), *rf.addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer s.close()
	return printRestoreState(s, stdout, stderr)
}

func restoreDiscard(args []string, stdout, stderr io.Writer) int {
	rf := newRestoreFlagSet("restore discard", stderr)
	if err := rf.Parse(args); err != nil || rf.NArg() != 0 {
		return 2
	}
	s, err := dialServer(context.Background(), *rf.addr)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer s.close()
	if err := s.call(context.Background(), "DELETE", "/api/restore", nil, nil, nil); err != nil {
		printErr(stderr, err)
		return 1
	}
	return printRestoreState(s, stdout, stderr)
}
