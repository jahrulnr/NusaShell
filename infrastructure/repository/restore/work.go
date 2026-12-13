package reporestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
)

// ExtendWorkInput wires PrepareExtendWork to the live install and the
// staged archive tree. StorageDir is the live storage root — read only,
// every database or key it contributes is copied into the private work
// area first. StagingDir is the restore staging dir holding extend/.
// OpenAppDB opens and forward-migrates an application database at a
// path — composition passes store.Open(migration.Files); it is only
// invoked when the selection needs database work. Auth builds the auth
// port on an opened database — required only for the owner-password
// opt-in, never for an ordinary domain merge.
type ExtendWorkInput struct {
	StorageDir string
	StagingDir string
	Selection  ExtendSelection
	OpenAppDB  func(context.Context, string) (*sql.DB, error)
	Auth       func(*sql.DB) drepo.Auth
}

// ExtendWork is the preparation result: the private working files a
// later publication step may install, reported relative to
// <staging>/extend. An empty path means that output is unchanged and
// must not be published. Counts carries MergeDomains' per-domain
// totals; Login is "kept" or "restored" when the owner-password opt-in
// ran, and empty when no login decision was made — file-only selections
// and ordinary merges keep the target clone's own owner row untouched.
type ExtendWork struct {
	AppDB      string
	SecretsDB  string
	SecretsKey string
	Counts     map[string]int
	Login      string
}

// PrepareExtendWork builds the offline working copies an extend restore
// publishes from: a private clone of the target application database
// with the selected domain content merged in, and — only when the
// selection can carry credentials — a private clone of the target vault
// with the archive's vault merged in. Nothing outside <staging>/extend/
// work/ is written; the live storage tree is only ever read.
//
// The target app database is cloned — live file plus its WAL sidecar,
// never the shm — so an unclean prior shutdown loses nothing, and only
// the clone is opened and migrated. The archive's own nusashell.db,
// staged as input when the selection needs it, is opened the same way
// and read through the owning repositories; its sessions, proposals,
// embeddings, links, auth and run history never leave it.
func PrepareExtendWork(ctx context.Context, in ExtendWorkInput) (ExtendWork, error) {
	out := ExtendWork{Counts: map[string]int{}}
	sel := in.Selection
	cats := sel.Categories
	settings := cats[valueobject.BackupSettings]
	memory := cats[valueobject.BackupMemory]
	credentials := cats[valueobject.BackupCredentials]
	needAppDB := settings || memory || sel.RestoreOwnerPassword
	needMerge := settings || memory

	if needAppDB && in.OpenAppDB == nil {
		return out, errors.New("extend work requires an app database opener")
	}
	if sel.RestoreOwnerPassword && in.Auth == nil {
		return out, errors.New("extend work: owner password restore requires the auth port")
	}

	extendDir := filepath.Join(in.StagingDir, ExtendName)
	inputDir := filepath.Join(extendDir, "input")
	inputStorage := filepath.Join(inputDir, "storage")
	workDir := filepath.Join(extendDir, "work")

	// The target application database: a private clone of the live file
	// (plus WAL when present), opened and migrated. No live database
	// means an empty working database — a fresh install merges into
	// nothing.
	var targetDB, srcDB *sql.DB
	appDBWork := filepath.Join(workDir, "nusashell.db")
	if needAppDB {
		if err := cloneDBPair(filepath.Join(in.StorageDir, "nusashell.db"), appDBWork); err != nil {
			return out, err
		}
		var err error
		targetDB, err = in.OpenAppDB(ctx, appDBWork)
		if err != nil {
			return out, fmt.Errorf("cannot open working app database: %w", err)
		}
		defer func() {
			if targetDB != nil {
				_ = targetDB.Close()
			}
		}()
		if ok, err := usableFile(filepath.Join(inputStorage, "nusashell.db")); err != nil {
			return out, err
		} else if ok {
			srcDB, err = in.OpenAppDB(ctx, filepath.Join(inputStorage, "nusashell.db"))
			if err != nil {
				return out, fmt.Errorf("cannot open archived nusashell.db: %w", err)
			}
			defer func() {
				if srcDB != nil {
					_ = srcDB.Close()
				}
			}()
		}
	}

	// The vault: needed only when credentials are selected and the
	// archive actually carries secret material — a paired vault, or a
	// scoped MCP document with env/header values.
	vaultWorkDB := filepath.Join(workDir, "vault", "secrets.db")
	vaultWorkKey := filepath.Join(workDir, "vault", "secrets.key")
	srcVaultDB := filepath.Join(inputStorage, "secrets.db")
	srcVaultKey := filepath.Join(inputStorage, "secrets.key")
	srcDBPresent, err := usableFile(srcVaultDB)
	if err != nil {
		return out, err
	}
	srcKeyPresent, err := usableFile(srcVaultKey)
	if err != nil {
		return out, err
	}
	if srcDBPresent != srcKeyPresent {
		return out, errors.New("archive credential inputs are incomplete: secrets.db and secrets.key must arrive together")
	}
	srcPair := srcDBPresent && srcKeyPresent
	docValues := false
	if credentials && settings && srcDB == nil {
		docValues, err = stagedMCPHasValues(filepath.Join(inputDir, "domains", domainDocMCPServers))
		if err != nil {
			return out, err
		}
	}
	needVault := credentials && (srcPair || docValues)

	var vaultStore *reposecret.Store
	vaultWrites := 0
	targetHadKey := false
	if needVault {
		liveKey := filepath.Join(in.StorageDir, "secrets.key")
		liveDB := filepath.Join(in.StorageDir, "secrets.db")
		keyPresent, err := usableFile(liveKey)
		if err != nil {
			return out, err
		}
		dbPresent, err := usableFile(liveDB)
		if err != nil {
			return out, err
		}
		switch {
		case dbPresent && !keyPresent:
			return out, errors.New("the live secret store has a database but no secrets.key; refusing to merge credentials into unreadable values")
		case keyPresent:
			targetHadKey = true
			if err := copyFile(liveKey, vaultWorkKey); err != nil {
				return out, err
			}
		}
		if dbPresent {
			if err := cloneDBPair(liveDB, vaultWorkDB); err != nil {
				return out, err
			}
		}
		// The working store finds the copied key beside its database, or
		// generates a fresh one inside work/ when the target had none —
		// the live key is never created or overwritten here.
		vaultStore, err = reposecret.New(vaultWorkDB)
		if err != nil {
			return out, fmt.Errorf("cannot open working secret store: %w", err)
		}
		defer func() {
			if vaultStore != nil {
				_ = vaultStore.Close()
			}
		}()
		if srcPair {
			srcVault, err := reposecret.New(srcVaultDB)
			if err != nil {
				return out, fmt.Errorf("cannot open archived secret store: %w", err)
			}
			n, err := vaultStore.MergeFrom(ctx, srcVault)
			cerr := srcVault.Close()
			if err != nil {
				return out, fmt.Errorf("cannot merge archived secrets: %w", err)
			}
			if cerr != nil {
				return out, cerr
			}
			vaultWrites += n
		}
	}

	// The domain merge reads the staged source database when the archive
	// carried one, the staged documents otherwise, and writes only the
	// selected content into the target clone.
	if needMerge {
		var secrets drepo.SecretStore
		var probe *secretWriteProbe
		if vaultStore != nil {
			probe = &secretWriteProbe{SecretStore: vaultStore}
			secrets = probe
		}
		counts, err := MergeDomains(ctx, ExtendDomainInput{
			DocumentsDir:  filepath.Join(inputDir, "domains"),
			SourceDB:      srcDB,
			TargetDB:      targetDB,
			TargetSecrets: secrets,
			Settings:      settings,
			Memory:        memory,
			Credentials:   credentials,
		})
		if err != nil {
			return out, err
		}
		out.Counts = counts
		if probe != nil {
			vaultWrites += probe.sets
		}
	}

	// D9: only the explicit opt-in consults the owner state. The target
	// clone's own password always wins; the archive's hash and provenance
	// are copied through the auth port only when the target has none —
	// sessions are never part of this.
	if sel.RestoreOwnerPassword {
		login, err := carryOwnerPassword(ctx, in.Auth, targetDB, srcDB)
		if err != nil {
			return out, err
		}
		out.Login = login
	}

	// Finalize the app database into a single self-contained file and
	// publish its path; the vault publishes only when the merge actually
	// wrote something.
	if targetDB != nil {
		if err := store.Finalize(ctx, targetDB); err != nil {
			return out, fmt.Errorf("cannot finalize working app database: %w", err)
		}
		if err := targetDB.Close(); err != nil {
			return out, fmt.Errorf("cannot close working app database: %w", err)
		}
		targetDB = nil
		if err := settleDBFiles(appDBWork); err != nil {
			return out, err
		}
		out.AppDB = filepath.Join("work", "nusashell.db")
	}
	if vaultStore != nil {
		if err := vaultStore.Finalize(ctx); err != nil {
			return out, fmt.Errorf("cannot finalize working secret store: %w", err)
		}
		if err := vaultStore.Close(); err != nil {
			return out, fmt.Errorf("cannot close working secret store: %w", err)
		}
		vaultStore = nil
		if err := settleDBFiles(vaultWorkDB); err != nil {
			return out, err
		}
		if vaultWrites > 0 {
			out.SecretsDB = filepath.Join("work", "vault", "secrets.db")
			if !targetHadKey {
				out.SecretsKey = filepath.Join("work", "vault", "secrets.key")
			}
		}
	}
	return out, nil
}

// carryOwnerPassword resolves the D9 owner decision on the working
// copies: "kept" when the target already has a password, "restored"
// after copying the archive's hash and generated marker through the
// auth port. A requested restore with no usable archive owner row fails
// — the opt-in was explicit, so silence is not an option.
func carryOwnerPassword(ctx context.Context, authFor func(*sql.DB) drepo.Auth, target, source *sql.DB) (string, error) {
	targetAuth := authFor(target)
	if _, err := targetAuth.OwnerPasswordHash(ctx); err == nil {
		return "kept", nil
	} else if apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return "", fmt.Errorf("cannot read target owner state: %w", err)
	}
	if source == nil {
		return "", errors.New("restore owner password: the archive carries no application database")
	}
	sourceAuth := authFor(source)
	hash, err := sourceAuth.OwnerPasswordHash(ctx)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return "", errors.New("restore owner password: the archive holds no owner password")
		}
		return "", fmt.Errorf("cannot read archive owner state: %w", err)
	}
	generated := false
	if g, err := sourceAuth.OwnerPasswordGenerated(ctx); err == nil {
		generated = g
	}
	if err := targetAuth.SetOwnerPassword(ctx, hash, generated); err != nil {
		return "", fmt.Errorf("cannot restore owner password: %w", err)
	}
	return "restored", nil
}

// secretWriteProbe counts the vault writes a domain merge performs, so
// a vault opened for a credential selection that turned out to carry no
// values is never published.
type secretWriteProbe struct {
	drepo.SecretStore
	sets int
}

func (p *secretWriteProbe) Set(ctx context.Context, key, value string) error {
	if err := p.SecretStore.Set(ctx, key, value); err != nil {
		return err
	}
	p.sets++
	return nil
}

// stagedMCPHasValues reports whether the staged mcp_servers document
// carries env or header values — the only case a scoped
// settings+credentials merge writes to the vault. An unreadable or
// malformed document answers true: the merge reports the precise
// failure, and opening the vault unnecessarily is harmless.
func stagedMCPHasValues(path string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	var doc struct {
		MCPServers []struct {
			Env     map[string]string `json:"env"`
			Headers map[string]string `json:"headers"`
		} `json:"mcp_servers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return true, nil
	}
	for _, s := range doc.MCPServers {
		if len(s.Env) > 0 || len(s.Headers) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// usableFile reports whether path exists as a regular file. A symlink,
// directory, or device node is an error — restore inputs are never
// followed.
func usableFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", path)
	}
	return true, nil
}

// cloneDBPair copies a live SQLite database and its WAL sidecar, when
// present, into a private working path. The shm file is never copied —
// SQLite rebuilds it. A missing live database is not an error: the
// caller's opener creates the empty working file. Leftover sidecars
// without their database, and symlinked or non-regular files, are
// refused as mismatched states.
func cloneDBPair(livePath, workPath string) error {
	info, err := os.Lstat(livePath)
	if os.IsNotExist(err) {
		for _, suffix := range []string{"-wal", "-shm"} {
			if _, err := os.Lstat(livePath + suffix); err == nil {
				return fmt.Errorf("%s: orphaned %s sidecar without its database", filepath.Base(livePath), suffix)
			} else if !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", livePath)
	}
	walInfo, err := os.Lstat(livePath + "-wal")
	walRegular := false
	switch {
	case err == nil:
		if !walInfo.Mode().IsRegular() {
			return fmt.Errorf("%s-wal is not a regular file", livePath)
		}
		walRegular = true
	case !os.IsNotExist(err):
		return err
	}
	if err := copyFile(livePath, workPath); err != nil {
		return err
	}
	if walRegular {
		return copyFile(livePath+"-wal", workPath+"-wal")
	}
	return nil
}

// copyFile streams one regular file to dst with private permissions and
// a synced close — the working copies must survive the process that
// made them.
func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// settleDBFiles removes the journal sidecars a finalized working
// database leaves behind. After Finalize the main file is
// self-contained, so the sidecars are derived state, never content.
func settleDBFiles(dbPath string) error {
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(dbPath + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
