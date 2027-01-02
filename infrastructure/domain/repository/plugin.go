package repository

import (
	"context"
	"errors"
	"io/fs"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrPluginMarketplaceNotFound reports a package root that holds no
// marketplace manifest — distinct from a manifest that fails to parse.
var ErrPluginMarketplaceNotFound = errors.New("plugin marketplace manifest not found")

// ErrPluginFormatMissing reports a package without the manifest its source
// names.
var ErrPluginFormatMissing = errors.New("the package has no manifest of the format its catalog names")

// PluginCatalogFile is where a marketplace directory holds a catalog NusaShell
// translated itself (valueobject.PluginCatalog).
const PluginCatalogFile = "nusashell-catalog.json"

// Plugin stores installed plugin identity, origin, and state.
type Plugin interface {
	List(ctx context.Context) ([]*aggregate.Plugin, error)
	Get(ctx context.Context, id valueobject.PluginID) (*aggregate.Plugin, error)
	Save(ctx context.Context, p *aggregate.Plugin) error
	Delete(ctx context.Context, id valueobject.PluginID) error
}

// PluginAccounts stores the named accounts of account-scoped plugins. Rows
// hold declared non-sensitive settings and an opaque vault key — never a
// plaintext password. List orders by account id; a positive limit pages and
// a limit of 0 answers every row for internal projections. A non-empty query
// matches the account id or its address setting, case-insensitively.
type PluginAccounts interface {
	ListAccounts(ctx context.Context, id valueobject.PluginID, query string, limit, offset int) ([]valueobject.PluginAccount, error)
	// ListReadyAccounts answers only rows that reference a vault key — the
	// runtime projection and readiness checks never need pending rows.
	ListReadyAccounts(ctx context.Context, id valueobject.PluginID) ([]valueobject.PluginAccount, error)
	GetAccount(ctx context.Context, id valueobject.PluginID, account string) (valueobject.PluginAccount, error)
	SaveAccount(ctx context.Context, id valueobject.PluginID, account valueobject.PluginAccount, create bool) error
	DeleteAccount(ctx context.Context, id valueobject.PluginID, account string) error
	// HasReadyAccount reports whether any row references a vault key — the
	// cheap existence check behind the plugin view's hasReadyAccount flag.
	HasReadyAccount(ctx context.Context, id valueobject.PluginID) (bool, error)
}

// PluginMarketplace is the stored marketplaces.
type PluginMarketplace interface {
	List(ctx context.Context) ([]*aggregate.PluginMarketplace, error)
	Get(ctx context.Context, name string) (*aggregate.PluginMarketplace, error)
	Save(ctx context.Context, marketplace *aggregate.PluginMarketplace) error
	Delete(ctx context.Context, name string) error
}

// PluginHooks is what one plugin's hook documents parsed to (ADR-0023 §9):
// the commands it declares, the parts kept but not used, and the problem
// that stops the whole plugin from running any hook.
type PluginHooks struct {
	Set     valueobject.HookSet
	Ignored []HookIgnored
	Problem *HookProblem
}

// PluginFiles is the installed packages on disk.
type PluginFiles interface {
	// Read normalizes the package at dir; fallbackName names a manifest-less one.
	// format picks one manifest and only what it covers; "" takes the first
	// found and everything NusaShell knows beside it.
	Read(ctx context.Context, dir, fallbackName string, format enum.PluginFormat) (valueobject.PluginManifest, error)
	// Store copies the package at src into the cache for id at version and answers its directory. Atomic: a failed copy leaves nothing.
	Store(ctx context.Context, src string, id valueobject.PluginID, version string) (string, error)
	// Remove deletes id's cached versions, and its data directory unless keepData.
	Remove(ctx context.Context, id valueobject.PluginID, keepData bool) error
	// DataDir is id's persistent data directory, created on demand.
	DataDir(id valueobject.PluginID) (string, error)
	// RenderFiles renders each entry of files — output name to template path
	// relative to pkgDir — with data into outDir. A file is rewritten only
	// when its content changed, atomically, at mode 0600.
	RenderFiles(ctx context.Context, pkgDir, outDir string, files map[string]string, data map[string]string) error
	// ScratchDir creates a temporary directory inside id's data dir — the
	// settings check renders into it — and answers a cleanup that removes
	// it and everything in it.
	ScratchDir(id valueobject.PluginID) (dir string, cleanup func(), err error)
	// Digest is the content digest of the package at dir (ADR-0023 §9): a
	// sha256 over sorted slash-relative paths and contents of the regular
	// files, length-prefixed, with a symlink contributing its target text.
	// Directories named .git and __pycache__ are skipped at any depth;
	// node_modules counts — it is code the package brings in, so an update
	// must not deliver new code through it while the owner's answer stays.
	// File modes do not count. The answer is cached until the tree's paths,
	// sizes, or modification times change.
	Digest(ctx context.Context, dir string) (string, error)
	// ReadHooks parses every hook file the package declares and every inline
	// hooks document, in that order (ADR-0023 §9). Ignored.Where and a
	// problem's message start with the document's relative path (inline: the
	// word "manifest"). A problem in any one document leaves the whole plugin
	// with no hooks.
	ReadHooks(ctx context.Context, dir string, c valueobject.PluginComponents) (PluginHooks, error)
	// ReadMarketplace normalizes the marketplace manifest at the root of fsys —
	// a fetched directory (os.DirFS) or the embedded catalog. hostDir is the
	// filesystem path behind fsys and is required only when source is a path
	// source, whose relative entries resolve to absolute paths under it; it is
	// empty for embedded and remote sources. suggested is populated only for
	// the builtin source kind.
	ReadMarketplace(ctx context.Context, fsys fs.FS, hostDir string, source valueobject.PluginSource) (name string, entries []valueobject.PluginMarketplaceEntry, suggested []valueobject.SuggestedMarketplace, diags []string, err error)
	StoreMarketplace(ctx context.Context, src, name string) (dir string, err error)
	// StoreCatalog stores a catalog in NusaShell's own form as the marketplace it names.
	StoreCatalog(ctx context.Context, catalog valueobject.PluginCatalog) (dir string, err error)
	RemoveMarketplace(ctx context.Context, name string) error
}
