package admin

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	appmemory "github.com/jahrulnr/nusashell/application/memory"
	appsshtarget "github.com/jahrulnr/nusashell/application/sshtarget"
	cliterm "github.com/jahrulnr/nusashell/infrastructure/delivery/cli/term"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	reposshkeys "github.com/jahrulnr/nusashell/infrastructure/repository/sshkeys"
	reposshtarget "github.com/jahrulnr/nusashell/infrastructure/repository/sshtarget"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	servicessh "github.com/jahrulnr/nusashell/infrastructure/service/ssh"
	"github.com/jahrulnr/nusashell/infrastructure/system/patharg"
	"github.com/jahrulnr/nusashell/migration"
)

const sshUsage = `usage: ` + CLIName + ` ssh <command> [flags]

The machines threads can run on over SSH, in local storage. No server needs
to run.

  list [--json]                       every machine: id, name, address, folder
  add --name N --host H --user U      a new machine, then check it
  edit <id|name> [flags]              change fields; only the flags given move
  delete <id|name> --yes              remove a machine and the memories that hold
                                      only on it; its threads stay
  check <id|name>                     connect now and report what was found
  trust <id|name> --fingerprint F     accept the host key check showed

Fields (add/edit):
  --name N
  --host H --port P --user U          fixed once added: another address is
                                      another machine

Signing in (one way per machine; the default is this computer's keys):
  --key PATH                          a key file on this computer; empty uses
                                      ssh-agent and the default keys in ~/.ssh
  --store-key PATH                    keep a copy of this private key in the
                                      encrypted vault
  --passphrase-stdin                  that key's passphrase, from stdin
  --password-stdin                    a password, from stdin, kept in the vault

  --known-hosts PATH                  instead of ~/.ssh/known_hosts
  --folder PATH                       where threads work; empty is the home

<id|name> resolves by exact id, then case-insensitive name.
`

// SSH is the `nusashell ssh` handler: the SSH target use case over local
// storage, the way Persona reaches personas.
func SSH(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, sshUsage)
		return 2
	}
	op := args[0]
	need, known := map[string]int{"list": 0, "add": 0, "edit": 1, "delete": 1, "check": 1, "trust": 1}[op]
	switch {
	case op == "-h" || op == "--help" || op == "help":
		fmt.Fprint(stdout, sshUsage)
		return 0
	case !known:
		fmt.Fprintf(stderr, "%s: unknown ssh command %q\n%s", CLIName, op, sshUsage)
		return 2
	}
	fs := flag.NewFlagSet("ssh "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, sshUsage) }
	var in appsshtarget.Input
	var asJSON, yes, passwordStdin, passphraseStdin bool
	var fingerprint, storeKey string
	switch op {
	case "list":
		fs.BoolVar(&asJSON, "json", false, "print the machines as JSON")
	case "delete":
		fs.BoolVar(&yes, "yes", false, "confirm the deletion")
	case "trust":
		fs.StringVar(&fingerprint, "fingerprint", "", "the host key fingerprint to accept")
	case "add", "edit":
		fs.StringVar(&in.Name, "name", "", "display name")
		fs.StringVar(&in.Host, "host", "", "host name or IP")
		fs.IntVar(&in.Port, "port", 0, "port, 22 by default")
		fs.StringVar(&in.Username, "user", "", "user to sign in as")
		fs.StringVar(&in.IdentityFile, "key", "", "private key file on this computer")
		fs.StringVar(&storeKey, "store-key", "", "private key file to keep in the vault")
		fs.BoolVar(&passwordStdin, "password-stdin", false, "read a password from stdin")
		fs.BoolVar(&passphraseStdin, "passphrase-stdin", false, "read the key's passphrase from stdin")
		fs.StringVar(&in.KnownHostsFile, "known-hosts", "", "known_hosts file")
		fs.StringVar(&in.Workspace, "folder", "", "absolute folder on the machine")
	}
	pos, err := parseInterleaved(fs, args[1:])
	if err != nil {
		return 2
	}
	if len(pos) != need {
		fmt.Fprintf(stderr, "%s: ssh %s takes %d positional argument(s)\n%s", CLIName, op, need, sshUsage)
		return 2
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	ways := 0
	for _, name := range []string{"key", "store-key", "password-stdin"} {
		if given[name] {
			ways++
		}
	}
	if ways > 1 || (passwordStdin && passphraseStdin) || (passphraseStdin && given["key"]) {
		fmt.Fprintln(stderr, CLIName+": pick one way to sign in: --key, --store-key, or --password-stdin")
		return 2
	}
	if op == "delete" && !yes {
		fmt.Fprintln(stderr, CLIName+": ssh delete needs --yes")
		return 2
	}
	if op == "trust" && fingerprint == "" {
		fmt.Fprintln(stderr, CLIName+": ssh trust needs --fingerprint; `"+CLIName+" ssh check` shows it")
		return 2
	}

	cfg, _, err := LoadConfig(false)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	lease, err := AcquireStorageLease(&cfg, storagelease.RoleStorageCLI)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = lease.Close() }()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(cfg.Storage.Dir, "nusashell.db"), migration.Files)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = db.Close() }()
	secrets, err := reposecret.New(filepath.Join(cfg.Storage.Dir, "secrets.db"))
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = secrets.Close() }()
	pool := servicessh.NewPool(reposshkeys.New(filepath.Join(cfg.Storage.Dir, "ssh", "known_hosts")), secrets)
	defer pool.Close()
	memories := appmemory.New(appmemory.Deps{Memories: repomemory.New(db), Proposals: repomemory.NewProposals(db)})
	app := appsshtarget.New(reposshtarget.New(db), pool, secrets, func(ctx context.Context, id string) {
		if err := memories.ForgetMachine(ctx, id); err != nil {
			fmt.Fprintln(stderr, CLIName+": the machine is removed, but its memories could not be forgotten: "+err.Error())
		}
	})

	views, err := app.List(ctx)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	var target appsshtarget.View
	if need == 1 {
		if target, err = resolveSSHTarget(views, pos[0]); err != nil {
			printErr(stderr, err)
			return 1
		}
	}
	// What an add or edit submits to sign in. Secrets are read only now,
	// once the command is known to reach a machine.
	if storeKey != "" {
		path, err := patharg.Expand(storeKey)
		if err == nil {
			var raw []byte
			raw, err = os.ReadFile(path)
			in.Auth, in.PrivateKey = enum.SSHAuthPrivateKey.String(), string(raw)
		}
		if err != nil {
			printErr(stderr, err)
			return 1
		}
	}
	for _, secret := range []struct {
		wanted bool
		label  string
		into   *string
	}{{passwordStdin, "Password: ", &in.Password}, {passphraseStdin, "Passphrase: ", &in.Passphrase}} {
		if !secret.wanted {
			continue
		}
		value, err := readSecretLine(stdin, stderr, secret.label)
		if err == nil && value == "" {
			err = errors.New("nothing was read from stdin")
		}
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		*secret.into = value
	}
	if passwordStdin {
		in.Auth = enum.SSHAuthPassword.String()
	}
	switch op {
	case "list":
		if asJSON {
			raw, err := json.MarshalIndent(views, "", "  ")
			if err != nil {
				printErr(stderr, err)
				return 1
			}
			fmt.Fprintln(stdout, string(raw))
			return 0
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tADDRESS\tSIGN-IN\tFOLDER")
		for _, v := range views {
			folder := v.Workspace
			if folder == "" {
				folder = "~"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", v.ID, cliterm.Sanitize(v.Name),
				cliterm.Sanitize(fmt.Sprintf("%s@%s:%d", v.Username, v.Host, v.Port)), v.Auth, cliterm.Sanitize(folder))
		}
		_ = tw.Flush()
		return 0
	case "add":
		if target, err = app.Create(ctx, in); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "ssh machine %s added\n", target.ID)
	case "edit":
		next := appsshtarget.Input{Name: target.Name, Host: target.Host, Port: target.Port, Username: target.Username,
			Auth: target.Auth, IdentityFile: target.IdentityFile, KnownHostsFile: target.KnownHostsFile, Workspace: target.Workspace, UpdatedAt: target.UpdatedAt}
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "name":
				next.Name = in.Name
			case "host":
				next.Host = in.Host
			case "port":
				next.Port = in.Port
			case "user":
				next.Username = in.Username
			case "key":
				next.Auth, next.IdentityFile = enum.SSHAuthLocal.String(), in.IdentityFile
			case "store-key":
				next.Auth, next.PrivateKey = in.Auth, in.PrivateKey
			case "password-stdin":
				next.Auth, next.Password = in.Auth, in.Password
			case "passphrase-stdin":
				next.Passphrase = in.Passphrase
			case "known-hosts":
				next.KnownHostsFile = in.KnownHostsFile
			case "folder":
				next.Workspace = in.Workspace
			}
		})
		if _, err := app.Update(ctx, target.ID, next); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "ssh machine %s updated\n", target.ID)
		return 0
	case "delete":
		if err := app.Delete(ctx, target.ID); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "ssh machine %s deleted\n", target.ID)
		return 0
	}

	// add, check and trust end on what the machine answered.
	check := app.Check
	if op == "trust" {
		check = func(ctx context.Context, id string) (appsshtarget.Check, error) {
			return app.Trust(ctx, id, fingerprint)
		}
	}
	found, err := check(ctx, target.ID)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "state:    %s\n", found.State)
	if found.Message != "" {
		fmt.Fprintf(stdout, "message:  %s\n", cliterm.Sanitize(found.Message))
	}
	if found.HostKey != nil {
		fmt.Fprintf(stdout, "host key: %s %s\n", found.HostKey.Type, found.HostKey.Fingerprint)
	}
	if found.System != "" {
		fmt.Fprintf(stdout, "system:   %s\n", cliterm.Sanitize(found.System))
		fmt.Fprintf(stdout, "home:     %s\n", cliterm.Sanitize(found.Home))
	}
	if found.State == dservice.SSHUnknownHost {
		fmt.Fprintf(stdout, "\nIf that is the machine's key, accept it:\n  %s ssh trust %s --fingerprint %s\n", CLIName, target.ID, found.HostKey.Fingerprint)
	}
	if found.State != dservice.SSHReady && op != "add" {
		return 1
	}
	return 0
}

func resolveSSHTarget(views []appsshtarget.View, ref string) (appsshtarget.View, error) {
	var named []appsshtarget.View
	for _, v := range views {
		if v.ID == ref {
			return v, nil
		}
		if strings.EqualFold(v.Name, ref) {
			named = append(named, v)
		}
	}
	switch len(named) {
	case 0:
		return appsshtarget.View{}, fmt.Errorf("no ssh machine named %q", ref)
	case 1:
		return named[0], nil
	}
	return appsshtarget.View{}, fmt.Errorf("the name %q matches more than one ssh machine; use its id", ref)
}
