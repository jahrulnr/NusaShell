package admin

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"golang.org/x/term"
)

// Provider is the `nusashell provider <sub>` handler — list/show/add/set/delete
// over the provider application. Secret material always goes through the
// SecretStore; records keep references only.
func Provider(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, providerUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, providerUsage)
		return 0
	case "model":
		// `provider model` help is I/O-free — a help request must not
		// take the storage lease.
		rest := args[1:]
		if len(rest) > 0 && (rest[0] == "-h" || rest[0] == "--help" || rest[0] == "help") {
			fmt.Fprint(stdout, providerModelUsage)
			return 0
		}
		if len(rest) > 1 && rest[0] == "set" && (rest[1] == "-h" || rest[1] == "--help") {
			fmt.Fprint(stdout, providerModelSetUsage)
			return 0
		}
	}
	b, err := LoadBoot(false)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = b.Close() }()
	switch args[0] {
	case "list":
		if len(args) != 1 {
			fmt.Fprint(stderr, providerUsage)
			return 2
		}
		return providerList(b, stdout, stderr)
	case "show":
		if len(args) != 2 {
			fmt.Fprint(stderr, providerUsage)
			return 2
		}
		return providerShow(b, args[1], stdout, stderr)
	case "add":
		return providerWrite(b, false, args[1:], stdout, stderr, stdin)
	case "set":
		return providerWrite(b, true, args[1:], stdout, stderr, stdin)
	case "delete":
		if len(args) != 2 {
			fmt.Fprint(stderr, providerUsage)
			return 2
		}
		id := args[1]
		if err := b.providers.Delete(context.Background(), id); err != nil {
			printErr(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "deleted provider %s\n", id)
		// Deleting also removes the canonical vault key — warn when a
		// surviving provider references it, so the break is not silent.
		if refs, err := b.providers.List(context.Background()); err == nil {
			canonical := valueobject.SecretRef(drepo.ProviderSecretKey(id))
			for _, g := range refs {
				if g.KeyRef == canonical {
					fmt.Fprintf(stderr, "nusashell: warning: provider %s references %s — now unresolvable\n",
						g.ID, canonical)
				}
			}
		}
	case "model":
		return providerModel(b, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "nusashell: unknown provider subcommand %q\n", args[0])
		fmt.Fprint(stderr, providerUsage)
		return 2
	}
	return 0
}

const providerUsage = `Usage: nusashell provider <subcommand> [flags]

  list                          list providers — sanitized, never key material
  show <id>                     provider detail and its model catalog
  add <id> --style <s> [flags]  register a provider providerID
  set <id> [flags]              edit fields; key flags rotate the credential
  delete <id>                   remove the provider and its vaulted key
  model set <provider-id> <model-id> [flags]
      --type <type>              set what the model does: text, embedding, image, ...
      --usable-window <tokens>   set the model's usable context window
      --clear-usable-window      clear the override

add/set flags:
  --style <s>         completion | responses | messages | generatecontent
  --endpoint <url>    provider base URL
  --name <name>       display name (default: id)
  --models a,b,c      replace stored model ids; retained ids keep their settings
                      provider ids still merge on save
  --model <m>         same as --models with one entry
  --stream            enable streaming
  --no-stream         disable streaming
  --aggregator <a>    self-hosted aggregator software: omniroute | 9router | none
  --key-env <VAR>     store an env:VAR reference — resolved at send time
  --key <literal>     vault the literal into the SecretStore (leaks to ps/history)
  --key-stdin         read the key from one stdin line (no argv, no history)
  --clear-key         drop the credential entirely (set only)
  --cloud-adc         sign in with Google Application Default Credentials
  --cloud-sa-stdin    read a Google service-account JSON document from stdin
`

// providerWrite implements add and set — same flag surface; set
// read-modify-writes the existing record through InputFromInfo so unset
// flags keep their stored values. add refuses an existing healthy id —
// a silent full replace would erase models and stream settings the
// operator never typed — but permits it on a broken record, where add is
// the repair path.
func providerWrite(b *Boot, edit bool, args []string, stdout, stderr io.Writer, stdin io.Reader) int {
	// The id is positional and precedes the flags — flag.Parse stops at
	// the first non-flag, so split it off before parsing.
	if len(args) == 0 {
		fmt.Fprint(stderr, providerUsage)
		return 2
	}
	id := args[0]
	// Path safety is the domain's identity rule; the transport adds two
	// argv-boundary constraints on top: a leading "-" means a flag landed
	// in the positional id slot, and whitespace would leave the provider
	// unaddressable — argv splits on spaces.
	if strings.HasPrefix(id, "-") || strings.ContainsAny(id, " \t\n") {
		fmt.Fprintf(stderr, "nusashell: invalid provider id %q — no flags or whitespace\n", id)
		return 2
	}
	if err := valueobject.ValidID(id); err != nil {
		fmt.Fprintf(stderr, "nusashell: invalid provider id %q — %s\n", id, err)
		return 2
	}
	fs := flag.NewFlagSet("provider", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, providerUsage) }
	style := fs.String("style", "", "completion | responses | messages | generatecontent")
	endpoint := fs.String("endpoint", "", "provider base URL")
	name := fs.String("name", "", "display name (default: id)")
	models := fs.String("models", "", "comma-separated model ids")
	fs.StringVar(models, "model", "", "alias for --models")
	streamOn := fs.Bool("stream", false, "enable streaming")
	noStream := fs.Bool("no-stream", false, "disable streaming")
	aggregator := fs.String("aggregator", "", "omniroute | 9router | none")
	keyEnv := fs.String("key-env", "", "store an env:VAR key reference")
	keyLiteral := fs.String("key", "", "vault a literal key (leaks to ps/history)")
	keyStdin := fs.Bool("key-stdin", false, "read the key from stdin")
	clearKey := fs.Bool("clear-key", false, "drop the credential (set only)")
	cloudADC := fs.Bool("cloud-adc", false, "sign in with Google Application Default Credentials")
	cloudSAStdin := fs.Bool("cloud-sa-stdin", false, "read a service-account JSON document from stdin")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprint(stderr, providerUsage)
		return 2
	}
	// Contradictory key flags are a usage error, not silent last-wins.
	var keyFlags []string
	var cloudFlags []string
	modelsSet := false
	modelsFlagSet := false
	modelFlagSet := false
	aggregatorSet := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "aggregator":
			aggregatorSet = true
		case "key-env", "key", "key-stdin", "clear-key":
			keyFlags = append(keyFlags, "--"+f.Name)
		case "cloud-adc", "cloud-sa-stdin":
			cloudFlags = append(cloudFlags, "--"+f.Name)
		case "models":
			modelsSet = true
			modelsFlagSet = true
		case "model":
			modelsSet = true
			modelFlagSet = true
		}
	})
	if modelsFlagSet && modelFlagSet {
		fmt.Fprintln(stderr, "nusashell: --models and --model conflict — pass exactly one")
		return 2
	}
	if len(keyFlags)+len(cloudFlags) > 1 {
		all := append(append([]string{}, keyFlags...), cloudFlags...)
		fmt.Fprintf(stderr, "nusashell: %s conflict — pass exactly one credential flag\n",
			strings.Join(all, " and "))
		return 2
	}
	if *streamOn && *noStream {
		fmt.Fprintln(stderr, "nusashell: --stream and --no-stream conflict — pick one")
		return 2
	}
	if !edit && *clearKey {
		fmt.Fprintln(stderr, "nusashell: --clear-key is a `provider set` flag — a new provider has no key to clear")
		return 2
	}

	in := appprovider.ProviderInput{ID: id}
	var info appprovider.ProviderInfo
	if edit {
		var err error
		info, err = b.providers.Get(context.Background(), id)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if info.Unreadable {
			fmt.Fprintf(stderr, "nusashell: provider %s is corrupt — repair it with a full `provider add %s ...` or delete it\n", id, id)
			return 1
		}
		in = appprovider.InputFromInfo(info)
	} else if existing, err := b.providers.Get(context.Background(), id); err == nil && !existing.Broken {
		fmt.Fprintf(stderr, "nusashell: provider %s already exists — edit it with `provider set %s [flags]`\n", id, id)
		return 1
	}
	if *style != "" {
		s, ok := enum.ParseStyle(*style)
		if !ok {
			fmt.Fprintf(stderr, "nusashell: unknown style %q — completion | responses | messages | generatecontent\n", *style)
			return 2
		}
		in.Style = s
	}
	if *endpoint != "" {
		in.Endpoint = *endpoint
	}
	if *name != "" {
		in.Name = *name
	}
	if in.Name == "" {
		in.Name = id
	}
	if modelsSet {
		// --models replaces the id set, not the settings of ids that
		// stay: a retained id keeps the whole write projection
		// InputFromInfo built; only a new id starts bare.
		retained := make(map[string]appprovider.ModelInput, len(in.Models))
		for _, m := range in.Models {
			retained[m.ID] = m
		}
		in.Models = nil
		for mid := range strings.SplitSeq(*models, ",") {
			mid = strings.TrimSpace(mid)
			if mid == "" {
				continue
			}
			if m, ok := retained[mid]; ok {
				in.Models = append(in.Models, m)
			} else {
				in.Models = append(in.Models, appprovider.ModelInput{ID: mid})
			}
		}
	}
	if aggregatorSet {
		a := *aggregator
		if a == "none" {
			a = ""
		}
		parsed, ok := enum.ParseAggregator(a)
		if !ok || *aggregator == "" {
			fmt.Fprintf(stderr, "nusashell: unknown aggregator %q — omniroute | 9router | none\n", *aggregator)
			return 2
		}
		in.Aggregator = parsed
	}
	if *streamOn {
		stream := true
		in.Stream = &stream
	}
	if *noStream {
		stream := false
		in.Stream = &stream
	}
	// Required-field validation precedes any credential read — a failure
	// must not have already consumed stdin.
	if !edit && in.Style == "" {
		if !isTTY(stdin) {
			fmt.Fprintln(stderr, "nusashell: --style is required — completion | responses | messages | generatecontent (or run: nusashell onboard)")
			return 2
		}
	}
	if !edit && in.Endpoint == "" && !isTTY(stdin) {
		fmt.Fprintln(stderr, "nusashell: --endpoint is required — e.g. https://api.openai.com/v1 (or run: nusashell onboard)")
		return 2
	}
	if *clearKey {
		empty := ""
		in.ApiKey = &empty
	}
	if *keyEnv != "" {
		if strings.HasPrefix(*keyEnv, valueobject.KeyRefEnv) ||
			strings.HasPrefix(*keyEnv, valueobject.KeyRefSecret) {
			fmt.Fprintf(stderr, "nusashell: --key-env wants a bare variable name, not %q\n", *keyEnv)
			return 2
		}
		ref := valueobject.KeyRefEnv + *keyEnv
		in.ApiKey = &ref
	}
	if *keyLiteral != "" {
		fmt.Fprintln(stderr, "nusashell: note: a literal --key is visible in shell history and ps; prefer --key-stdin or --key-env")
		in.ApiKey = keyLiteral
	}
	if *keyStdin {
		k, err := readSecretLine(stdin, stderr, "API key: ")
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		if k == "" {
			fmt.Fprintln(stderr, "nusashell: empty key on stdin")
			return 1
		}
		in.ApiKey = &k
	}
	if *cloudADC {
		in.Credential = &appprovider.CloudIdentityInput{Source: valueobject.CloudSourceADC}
	}
	if *cloudSAStdin {
		if isTTY(stdin) {
			fmt.Fprintln(stderr, "nusashell: --cloud-sa-stdin needs the document piped or redirected — e.g. --cloud-sa-stdin < sa.json")
			return 2
		}
		// The document is multi-line JSON — read stdin whole, never a
		// single line.
		raw, err := io.ReadAll(stdin)
		if err != nil {
			printErr(stderr, err)
			return 1
		}
		sa := strings.TrimSpace(string(raw))
		if sa == "" {
			fmt.Fprintln(stderr, "nusashell: empty service-account document on stdin")
			return 1
		}
		in.Credential = &appprovider.CloudIdentityInput{
			Source:         valueobject.CloudSourceServiceAccount,
			ServiceAccount: sa,
		}
	}
	// On a TTY, a bare `add <id>` drops into the same prompts onboard
	// uses — flags are the non-interactive path, not a wall.
	if f, tty := stdin.(*os.File); !edit && tty && term.IsTerminal(int(f.Fd())) {
		prompt := bufio.NewReader(f)
		if in.Style == "" {
			fmt.Fprintln(stderr, "  style  1) completion  2) responses  3) messages  4) generatecontent")
			pick, err := promptField(prompt, bufio.NewWriter(stderr), "  style", "1")
			if err != nil {
				fmt.Fprintln(stderr, "cancelled.")
				return 1
			}
			switch strings.TrimSpace(pick) {
			case "1", "completion":
				in.Style = enum.StyleCompletion
			case "2", "responses":
				in.Style = enum.StyleResponses
			case "3", "messages":
				in.Style = enum.StyleMessages
			case "4", "generatecontent":
				in.Style = enum.StyleGenerateContent
			default:
				fmt.Fprintf(stderr, "nusashell: unknown style %q\n", pick)
				return 2
			}
		}
		if in.Endpoint == "" {
			v, err := promptField(prompt, bufio.NewWriter(stderr), "  endpoint", defaultEndpoint(in.Style))
			if err != nil {
				fmt.Fprintln(stderr, "cancelled.")
				return 1
			}
			in.Endpoint = v
		}
		if !modelsSet {
			v, err := promptField(prompt, bufio.NewWriter(stderr), "  models (comma-separated, empty to import the provider catalog)", "")
			if err != nil {
				fmt.Fprintln(stderr, "cancelled.")
				return 1
			}
			for mid := range strings.SplitSeq(v, ",") {
				if mid = strings.TrimSpace(mid); mid != "" {
					in.Models = append(in.Models, appprovider.ModelInput{ID: mid})
				}
			}
		}
		// Interactive add with no key flag asks once, hidden — the key
		// never lands in argv, history, or scrollback. Bytes the field
		// reader already buffered (a multi-line paste) are the key line.
		if in.ApiKey == nil && !*clearKey {
			if k, err := readSecretLine(stdin, stderr, "API key (input hidden, empty to skip): ", prompt); err == nil && k != "" {
				in.ApiKey = &k
			}
		}
	}
	if in.Endpoint == "" {
		fmt.Fprintln(stderr, "nusashell: --endpoint is required — e.g. https://api.openai.com/v1 (or run: nusashell onboard)")
		return 2
	}
	// The save-time catalog import Loads the record, resolving the stored
	// credential in THIS process — a ref that cannot resolve here (an
	// unset env var, a vault entry this boot cannot read) can only fail
	// the refresh. The edit itself never needs the key, so the record
	// commits either way; only the refresh is skipped.
	skipRef := unresolvedCatalogRef(in, info)
	upsert := b.providers.Upsert
	if skipRef != "" {
		upsert = b.providers.UpsertRecord
	}
	out, err := upsert(context.Background(), in)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	verb := "added"
	if edit {
		verb = "updated"
	}
	fmt.Fprintf(stdout, "%s provider %s\n", verb, id)
	printCatalogOutcome(stdout, stderr, out)
	if skipRef != "" {
		fmt.Fprintf(stderr, "catalog not refreshed: the key %s does not resolve in this shell — run it where it is set, or refresh from the WebUI\n", skipRef)
	}
	return 0
}

// unresolvedCatalogRef names the credential ref the post-write record
// will carry that cannot resolve in this process, or "" when the catalog
// import may run. info is the pre-write projection: a nil ApiKey keeps
// the stored ref, which is unresolved exactly when the read marked the
// provider Broken-but-readable. A freshly passed literal, a cloud
// identity, and --clear-key all resolve (or need no key) on write.
func unresolvedCatalogRef(in appprovider.ProviderInput, info appprovider.ProviderInfo) string {
	if in.Credential != nil {
		return ""
	}
	if in.ApiKey != nil {
		if name, ok := strings.CutPrefix(*in.ApiKey, valueobject.KeyRefEnv); ok && os.Getenv(name) == "" {
			return *in.ApiKey
		}
		return ""
	}
	if info.Broken && !info.Unreadable && info.KeyRef != "" {
		return info.KeyRef
	}
	return ""
}

// printCatalogOutcome renders the save-time catalog merge's diagnostics —
// the same lines every provider write reports: ids the import merged in,
// api-provenance ids it pruned, and a fetch/merge failure that stayed a
// warning because the record itself committed.
func printCatalogOutcome(stdout, stderr io.Writer, out appprovider.UpsertOutcome) {
	if len(out.Added) > 0 {
		fmt.Fprintf(stdout, "imported %d model(s) from the provider catalog\n", len(out.Added))
	}
	if len(out.Removed) > 0 {
		fmt.Fprintf(stdout, "removed %d model(s) no longer in the provider catalog: %s\n",
			len(out.Removed), strings.Join(out.Removed, ", "))
	}
	if out.CatalogError != "" {
		// The record saved — the import failure is a warning, not a
		// failure of the command itself.
		fmt.Fprintf(stderr, "nusashell: warning: model catalog import failed — %s\n", out.CatalogError)
	}
}

const providerModelUsage = `Usage: nusashell provider model <subcommand> [flags]

  set <provider-id> <model-id> [flags]   set the model's type, and set or
                                         clear its usable context window

set flags:
  --type <type>                  set what the model does: text, text-speech,
                                 embedding, image, video, speech,
                                 transcription, audio, music, rerank,
                                 decision, or realtime
  --usable-window <tokens>    set the model's usable context window
  --clear-usable-window       clear the override
`

const providerModelSetUsage = `Usage: nusashell provider model set <provider-id> <model-id> [flags]

  --type <type>               set what the model does: text, text-speech,
                              embedding, image, video, speech,
                              transcription, audio, music, rerank, decision,
                              or realtime
  --usable-window <tokens>    set the model's usable context window — the
                              total compaction may budget, below contextWindow
  --clear-usable-window       clear the override

At least one flag is required; --type combines with either window flag.
The window must be positive and no larger than the model's declared
context window.
`

// providerModel is the `provider model <sub>` handler — per-model edits
// the provider-level flags cannot express.
func providerModel(b *Boot, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, providerModelUsage)
		return 2
	}
	switch args[0] {
	case "set":
		return providerModelSet(b, args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "nusashell: unknown provider model subcommand %q\n", args[0])
		fmt.Fprint(stderr, providerModelUsage)
		return 2
	}
}

// providerModelSet implements `provider model set` — the per-model edit:
// read the provider, change one model's usable window, and save through
// the same Upsert the HTTP PUT uses, so validation and the save-time
// catalog merge are shared. args excludes "model set":
// <provider-id> <model-id> [flags], positionals before flags like
// providerWrite.
func providerModelSet(b *Boot, args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		fmt.Fprint(stderr, providerModelSetUsage)
		return 2
	}
	id := args[0]
	// The same argv-boundary rule as providerWrite: a leading "-" means a
	// flag landed in the id slot; whitespace leaves it unaddressable.
	if strings.HasPrefix(id, "-") || strings.ContainsAny(id, " \t\n") {
		fmt.Fprintf(stderr, "nusashell: invalid provider id %q — no flags or whitespace\n", id)
		return 2
	}
	if err := valueobject.ValidID(id); err != nil {
		fmt.Fprintf(stderr, "nusashell: invalid provider id %q — %s\n", id, err)
		return 2
	}
	modelID := args[1]
	if strings.HasPrefix(modelID, "-") || strings.ContainsAny(modelID, " \t\n") {
		fmt.Fprintf(stderr, "nusashell: invalid model id %q — no flags or whitespace\n", modelID)
		return 2
	}
	fs := flag.NewFlagSet("provider model set", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, providerModelSetUsage) }
	window := fs.Int("usable-window", 0, "set the model's usable context window")
	clearWindow := fs.Bool("clear-usable-window", false, "clear the override")
	typeFlag := fs.String("type", "", "set what the model does")
	if err := fs.Parse(args[2:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprint(stderr, providerModelSetUsage)
		return 2
	}
	// Which requests the flags declare: --clear-usable-window=false
	// declares no clear, so it counts as passing nothing.
	windowSet, typeSet := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "usable-window":
			windowSet = true
		case "type":
			typeSet = true
		}
	})
	var modelType enum.ModelType
	if typeSet {
		var ok bool
		modelType, ok = enum.ParseModelType(*typeFlag)
		if !ok {
			fmt.Fprintf(stderr, "nusashell: unknown model type %q — use text, text-speech, embedding, image, video, speech, transcription, audio, music, rerank, decision, or realtime\n", *typeFlag)
			return 2
		}
	}
	if windowSet && *clearWindow {
		fmt.Fprintln(stderr, "nusashell: pass only one of --usable-window and --clear-usable-window")
		return 2
	}
	if !typeSet && !windowSet && !*clearWindow {
		fmt.Fprintln(stderr, "nusashell: pass --type, --usable-window, or --clear-usable-window")
		return 2
	}
	info, err := b.providers.Get(context.Background(), id)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	if info.Unreadable {
		fmt.Fprintf(stderr, "nusashell: provider %s is corrupt — repair it with a full `provider add %s ...` or delete it\n", id, id)
		return 1
	}
	found := false
	for _, m := range info.Models {
		if m.ID() == modelID {
			found = true
			break
		}
	}
	if !found {
		fmt.Fprintf(stderr, "nusashell: provider %q has no model %q\n", id, modelID)
		return 1
	}
	in := appprovider.InputFromInfo(info)
	for i := range in.Models {
		if in.Models[i].ID == modelID {
			if typeSet {
				in.Models[i].ModelType = modelType
			}
			switch {
			case *clearWindow:
				in.Models[i].UsableContextWindow = nil
			case windowSet:
				in.Models[i].UsableContextWindow = window
			}
			break
		}
	}
	skipRef := unresolvedCatalogRef(in, info)
	upsert := b.providers.Upsert
	if skipRef != "" {
		upsert = b.providers.UpsertRecord
	}
	out, err := upsert(context.Background(), in)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	printCatalogOutcome(stdout, stderr, out)
	if skipRef != "" {
		fmt.Fprintf(stderr, "catalog not refreshed: the key %s does not resolve in this shell — run it where it is set, or refresh from the WebUI\n", skipRef)
	}
	// The merge can fill context metadata the pre-write snapshot lacked —
	// and can prune an api-provenance target the catalog stopped listing.
	// Print the saved row, never the obsolete one.
	after, err := b.providers.Get(context.Background(), id)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	for _, m := range after.Models {
		if m.ID() == modelID {
			printModelRow(stdout, m)
			return 0
		}
	}
	fmt.Fprintf(stderr, "nusashell: provider %q has no model %q\n", id, modelID)
	return 1
}

func providerList(b *Boot, stdout, stderr io.Writer) int {
	list, err := b.providers.List(context.Background())
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "no providers configured — see nusashell provider add --help")
		return 0
	}
	for _, g := range list {
		printProviderRow(stdout, g)
	}
	return 0
}

func providerShow(b *Boot, id string, stdout, stderr io.Writer) int {
	g, err := b.providers.Get(context.Background(), id)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	printProviderRow(stdout, g)
	fmt.Fprintf(stdout, "  endpoint  %s\n  stream    %v\n", g.Endpoint, g.Stream)
	if g.Aggregator != "" {
		fmt.Fprintf(stdout, "  aggregator %s\n", g.Aggregator)
	}
	if len(g.Models) == 0 {
		fmt.Fprintln(stdout, "  models    (none)")
		return 0
	}
	fmt.Fprintln(stdout, "  models:")
	for _, m := range g.Models {
		printModelRow(stdout, m)
	}
	return 0
}

func printProviderRow(w io.Writer, g appprovider.ProviderInfo) {
	key := "no-key"
	if g.KeySet {
		key = "key-set"
	}
	if g.KeyRef != "" {
		key = g.KeyRef
	}
	broken := ""
	if g.Broken {
		broken = " broken"
	}
	fmt.Fprintf(w, "%s  %-10s style=%-10s models=%d key=%s%s\n",
		g.ID, g.Name, g.Style, len(g.Models), key, broken)
}

func printModelRow(w io.Writer, m entity.Model) {
	var extra []string
	if m.ContextWindow() > 0 {
		extra = append(extra, fmt.Sprintf("ctx=%d", m.ContextWindow()))
	}
	if v, ok := m.UsableContextWindow(); ok {
		extra = append(extra, fmt.Sprintf("usable=%d", v))
	}
	if m.OutputLimit() > 0 {
		extra = append(extra, fmt.Sprintf("out=%d", m.OutputLimit()))
	}
	if m.MaxImages() > 0 {
		extra = append(extra, fmt.Sprintf("img=%d", m.MaxImages()))
	}
	if t := m.ModelType(); t != "" {
		extra = append(extra, "type="+t.String())
	}
	if s := m.Style(); s != "" {
		extra = append(extra, "style="+s.String())
	}
	if mods := m.InputModalities(); len(mods) > 0 {
		var s []string
		for _, mod := range mods {
			s = append(s, mod.String())
		}
		extra = append(extra, "in="+strings.Join(s, ","))
	}
	if effs := m.SupportedEfforts(); len(effs) > 0 {
		var s []string
		for _, e := range effs {
			s = append(s, e.String())
		}
		extra = append(extra, "efforts="+strings.Join(s, ","))
	}
	fmt.Fprintf(w, "    %s", m.ID())
	if len(extra) > 0 {
		fmt.Fprintf(w, "  %s", strings.Join(extra, " "))
	}
	fmt.Fprintln(w)
}
