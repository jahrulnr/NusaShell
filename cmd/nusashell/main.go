// Command nusashell loads configuration, wires repositories, service adapters,
// tools, and applications, then serves the local WebUI.
// Admin subcommands are routes on the CLI delivery boundary — this file
// is the mux, not the handler.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repofiletree "github.com/jahrulnr/nusashell/infrastructure/repository/filetree"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/infrastructure/system/sandbox"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"

	// Automation schedules name IANA zones; embed the database so hosts
	// without one (Windows, slim containers) still resolve them.
	_ "time/tzdata"
)

// version is the release version, set when the binary is linked
// (-ldflags "-X main.version=..."). A source build without it keeps "dev",
// and "dev" switches the update check off.
var version = "dev"

// serverLogRing retains the server's own log records for the Telemetry
// page's server-log view. It is built at package init (process start)
// and handed to the telemetry app by the composition root in wire.go.
var serverLogRing = serverlog.New(serverlog.DefaultCapacity)

// configureServerLog installs the default slog handler: the Telemetry
// ring over a text sink. main starts with stderr; serve rebuilds it with
// stderr and the daily server log file once the storage directory is
// known.
func configureServerLog(sink io.Writer) {
	slog.SetDefault(slog.New(apperror.LogHandler(serverLogRing.Handler(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelInfo})))))
}

// fanoutWriter writes each record to every sink even when one fails: on
// Windows the launcher's child may hold no usable stderr, and a failed
// file write must not silence the terminal either.
type fanoutWriter []io.Writer

func (w fanoutWriter) Write(p []byte) (int, error) {
	var firstErr error
	for _, sink := range w {
		if _, err := sink.Write(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return 0, firstErr
	}
	return len(p), nil
}

// commandArgs is the command line without what people repeat in front of it via
// habit: the binary name, or a `go run` source path typed at the built binary.
// `go run ./cmd/nusashell` itself substitutes a temp binary for argv[0], so the
// invoked name is matched rather than assumed. Only an existing .go file counts
// as a source path: a folder may hold a file called like a command, such as
// "config", or "VERSION" where names ignore case, and the command must win
// there too. "core" is still stripped for old scripts.
func commandArgs(argv []string) []string {
	fileTree := repofiletree.NewLocal()
	args := argv[1:]
	for len(args) > 0 {
		tok := args[0]
		if tok != admin.CLIName && tok != "core" && tok != filepath.Base(argv[0]) {
			if filepath.Ext(tok) != ".go" {
				break
			}
			if fi, err := fileTree.Stat(tok); err != nil || fi.IsDir() {
				break
			}
		}
		args = args[1:]
	}
	return args
}

func main() {
	configureServerLog(os.Stderr)
	admin.UseBuildVersion(version)
	wire.UseVersion(version)
	if command, args, ok := managedInvocation(os.Args[1:]); ok {
		os.Exit(runManaged(command, args))
	}
	args := commandArgs(os.Args)
	if len(args) > 0 {
		switch args[0] {
		case "-h", "--help", "help":
			fmt.Print(usage)
			return
		case "onboard":
			os.Exit(admin.Onboard(os.Stdin, os.Stdout, os.Stderr))
		case "provider":
			os.Exit(admin.Provider(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "agent":
			os.Exit(admin.Agent(args[1:], os.Stdout, os.Stderr))
		case "browser":
			os.Exit(admin.Browser(args[1:], os.Stdout, os.Stderr))
		case "channel":
			os.Exit(admin.Channel(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "contacts":
			os.Exit(admin.Contacts(args[1:], os.Stdout, os.Stderr))
		case "skill":
			os.Exit(admin.Skill(args[1:], os.Stdout, os.Stderr))
		case "automation":
			os.Exit(admin.Automation(args[1:], os.Stdout, os.Stderr))
		case "watcher":
			os.Exit(admin.Watcher(args[1:], os.Stdout, os.Stderr))
		case "git":
			os.Exit(admin.Git(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "migrate":
			os.Exit(admin.Migrate(args[1:], os.Stdout, os.Stderr))
		case "backup":
			os.Exit(admin.Backup(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "restore":
			os.Exit(admin.Restore(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "chat-import":
			os.Exit(admin.ChatImport(args[1:], os.Stdout, os.Stderr))
		case "model":
			os.Exit(admin.Model(args[1:], os.Stdout, os.Stderr))
		case "conversations":
			os.Exit(admin.Conversations(args[1:], os.Stdout, os.Stderr))
		case "usage":
			os.Exit(admin.Usage(args[1:], os.Stdout, os.Stderr))
		case "describe":
			os.Exit(admin.Describe(args[1:], os.Stdout, os.Stderr))
		case "embedding":
			os.Exit(admin.Embedding(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "rerank":
			os.Exit(admin.Rerank(args[1:], os.Stdout, os.Stderr))
		case "create":
			os.Exit(admin.Create(args[1:], os.Stdout, os.Stderr))
		case "password":
			os.Exit(admin.Password(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "ssh":
			os.Exit(admin.SSH(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "persona":
			os.Exit(admin.Persona(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "combo":
			os.Exit(admin.Combo(args[1:], os.Stdout, os.Stderr))
		case "fusion":
			os.Exit(admin.Fusion(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "config":
			os.Exit(admin.Config(args[1:], os.Stdout, os.Stderr))
		case "conversation":
			if len(args) > 1 && args[1] == "repair" {
				os.Exit(admin.ConversationRepair(args[2:], os.Stdout, os.Stderr))
			}
			fmt.Fprintln(os.Stderr, "usage: nusashell conversation repair <id> --discard-duplicate|--commit|--finish-rewrite")
			os.Exit(2)
		case "plugin":
			os.Exit(admin.Plugin(args[1:], os.Stdin, os.Stdout, os.Stderr))
		case "mcp":
			// `mcp run` is what an agent starts to reach the server's
			// built-in tool servers; it speaks MCP on stdio.
			if len(args) < 2 || args[1] != "run" {
				os.Exit(admin.MCP(args[1:], os.Stdout, os.Stderr))
			}
			if len(args) != 3 {
				fmt.Fprintln(os.Stderr, "usage: nusashell mcp run <server> (started by NusaShell for its agents)")
				os.Exit(2)
			}
			if err := deliverymcp.Relay(context.Background(), os.Stdin, os.Stdout, os.Getenv(deliverymcp.EnvURL), os.Getenv(deliverymcp.EnvToken), args[2]); err != nil {
				fmt.Fprintln(os.Stderr, admin.CLIName+":", err)
				os.Exit(1)
			}
			return
		case "sandbox-exec":
			rest := args[1:]
			if len(rest) > 0 && rest[0] == "--" {
				rest = rest[1:]
			}
			if err := sandbox.Main(rest); err != nil {
				fmt.Fprintf(os.Stderr, "nusashell sandbox-exec: %v\n", err)
				os.Exit(126)
			}
			return
		// workload-exec is the own-cgroup boundary's helper (linux, #503):
		// it joins the lease's cgroup and execs the workload argv. Hidden
		// like sandbox-exec — it is a launch detail, not a command.
		case "workload-exec":
			if err := system.RunWorkloadExec(args[1:]); err != nil {
				fmt.Fprintf(os.Stderr, "nusashell workload-exec: %v\n", err)
				os.Exit(126)
			}
			return
		case "serve":
			if len(args) > 1 && admin.IsServeAdmin(args[1]) {
				os.Exit(admin.ServeAdmin(args[1:], os.Stdin, os.Stdout, os.Stderr, system.New()))
			}
			if err := serve(args[1:], system.New()); err != nil {
				fmt.Fprintln(os.Stderr, admin.CLIName+":", err)
				os.Exit(1)
			}
			return
		case "version":
			os.Exit(admin.Version(args[1:], os.Stdout, os.Stderr, version))
		case "uninstall":
			os.Exit(admin.Uninstall(args[1:], os.Stdout, os.Stderr, system.New()))
		default:
			fmt.Fprintf(os.Stderr, "%s: unknown argument %q — try --help\n", admin.CLIName, args[0])
			os.Exit(2)
		}
	}
	if err := serve(nil, system.New()); err != nil {
		fmt.Fprintln(os.Stderr, admin.CLIName+":", err)
		os.Exit(1)
	}
}

var usage = admin.ProductName + ` — local agent workspace

Usage:
  ` + admin.CLIName + `                  local WebUI (same as serve)
  ` + admin.CLIName + ` onboard          guided provider setup wizard
  ` + admin.CLIName + ` provider <...>   manage API providers — list/show/add/set/delete
  ` + admin.CLIName + ` agent <...>      manage external ACP agents — list/show/detect/add/set/remove
  ` + admin.CLIName + ` password         set the owner password for WebUI logins
  ` + admin.CLIName + ` ssh <...>        machines threads run on over SSH — list/add/edit/delete/check/trust
  ` + admin.CLIName + ` persona <...>    personas in local storage — list/show/create/edit/delete/reset
  ` + admin.CLIName + ` combo <...>      model combos in local storage — list/show/create/edit/delete
  ` + admin.CLIName + ` fusion <...>     fusion definitions in local storage — list/show/create/edit/delete
  ` + admin.CLIName + ` config <...>     inspect and patch the config file — show/path/set/unset/validate
  ` + admin.CLIName + ` python [args...] run Python; reuse a suitable host interpreter or download a private standalone runtime
  ` + admin.CLIName + ` skill-python [args...] run the Python skills use: a pinned private one with document packages, prepared on first use
  ` + admin.CLIName + ` office2pdf [args...] convert Word, PowerPoint, and Excel files to PDF; downloaded on first use
  ` + admin.CLIName + ` conversation repair <id> --discard-duplicate|--commit|--finish-rewrite (offline recovery)
  ` + admin.CLIName + ` serve [--port N] WebUI on server.bind:server.port; login per server.auth
  ` + admin.CLIName + ` serve install|start|stop|status|shortcut
                               install the WebUI for the current user; manage the host service and launcher entry
  ` + admin.CLIName + ` mcp <...>        manage MCP servers — list/show/add/set/remove
  ` + admin.CLIName + ` plugin <...>     install plugins packaged for other agent harnesses
  ` + admin.CLIName + ` browser <...>    find or install the Chrome the threads' browser runs — status/install
  ` + admin.CLIName + ` channel <...>    WhatsApp/Telegram through the running server — list/show/set/send/search/contacts/groups/user
  ` + admin.CLIName + ` contacts <...>   who may talk on WhatsApp/Telegram — contacts, groups, stranger rules, requests
  ` + admin.CLIName + ` automation <...> scheduled prompts through the running server — list/get/add/set/pause/resume/remove/history/run
  ` + admin.CLIName + ` watcher <...>    NusaBoss's checks that run without a model — list/get/add/set/enable/disable/remove/run
  ` + admin.CLIName + ` git <...>        a place's source control through the running server — repos/status/diff/stage/unstage/discard/commit/pull/push/message
  ` + admin.CLIName + ` migrate <...>    migrate an offline source through read-only preflight (nusamation)
  ` + admin.CLIName + ` backup <...>     a live storage snapshot for agents — preflight/create, .zip or sealed .nsbak
  ` + admin.CLIName + ` restore <...>    restore a backup through the running server — preview/confirm/status/discard
  ` + admin.CLIName + ` chat-import <...>
                               import a conversation export through the running server — preview/confirm
  ` + admin.CLIName + ` skill <...>       skills through the running server — list/show/read/delete
  ` + admin.CLIName + ` model <thread> [sel]  a thread's runtime binding — agent:<id>[/<model>] or <provider>/<model>
  ` + admin.CLIName + ` conversations <...>
                               work threads through the MCP endpoint — list/projects/search/export/read/wait/send/stop/spawn/report
  ` + admin.CLIName + ` usage [agent:<id>|provider:<id>] [--refresh]
                               plan usage of agents and providers through the running server — percent used and reset per window
  ` + admin.CLIName + ` describe <...>  read an image, audio, or video file with a model through the running server — --image|--audio|--video PATH
  ` + admin.CLIName + ` embedding [TEXT...]
                               embedding vectors through the running server, as JSON; no TEXT reads one text per stdin line
  ` + admin.CLIName + ` rerank <...>    rank documents against a query through the running server — --query T --document T...
  ` + admin.CLIName + ` create <...>    generate one image, video, speech, or music file through the running server — --image|--video|--tts|--music --prompt T
  ` + admin.CLIName + ` uninstall        remove the binary, its PATH entry, and the WebUI service; config and data stay
  ` + admin.CLIName + ` version          print the build version
  ` + admin.CLIName + ` --help           this text

Environment:
  CONFIG_PATH   JSON config path. The installed binary defaults to
                ~/.config/nusashell/config.json. A source build still takes
                CONFIG_PATH from a .env file in the working directory.
                An exported CONFIG_PATH always wins. A missing file is
                generated once at startup

Provider setup (once per provider):
  ` + admin.CLIName + ` provider add openai --style completion \
      --endpoint https://api.openai.com/v1 --models gpt-5 --key-stdin
`
