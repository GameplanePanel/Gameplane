package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/GameplanePanel/gameplane/api/internal/controlplane"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

func runAccessReset(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected dry-run, activate, checkpoint or verify-recovery")
	}
	fs := flag.NewFlagSet("access-reset", flag.ContinueOnError)
	var cfg config
	cfg.bindFlags(fs)
	fencePath := fs.String("fence-file", "", "maintenance and independent audit record")
	backupPath := fs.String("backup-file", "", "consistent SQL backup to verify")
	checkpointPath := fs.String("checkpoint-file", "", "independently retained decision checkpoint")
	localAdmin := fs.String("local-admin", "", "existing primary administrator username; read its local password from stdin")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("parse access reset flags: %w", err)
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments after access reset operation")
	}
	switch args[0] {
	case "dry-run", "activate", "checkpoint", "verify-recovery":
	default:
		return fmt.Errorf("unknown reset operation %q", args[0])
	}
	raw, err := io.ReadAll(io.LimitReader(in, 8193))
	if err != nil {
		return fmt.Errorf("read administrator credential: %w", err)
	}
	if len(raw) > 8192 {
		return errors.New("invalid administrator credential input")
	}
	credential := reset.BrowserSession(strings.TrimSpace(string(raw)))
	if *localAdmin != "" {
		credential = reset.LocalPassword(*localAdmin, strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r"))
	}
	store, err := db.OpenInspection(ctx, cfg.dbDriver, cfg.dbDSN)
	if err != nil {
		return fmt.Errorf("open database for access reset inspection: %w", err)
	}
	defer func() { _ = store.Close() }()
	_, migrated, err := store.ResetSchema(ctx, store.DB)
	if err != nil {
		return fmt.Errorf("inspect access schema: %w", err)
	}
	if _, err := credential.Admin(ctx, store.DB, migrated); err != nil {
		return fmt.Errorf("authenticate access reset administrator: %w", err)
	}
	var reg *kube.Registry
	if cfg.standalone {
		home, err := controlplane.OpenInspection(store, cfg.panelKeyFile)
		if err != nil {
			return fmt.Errorf("inspect standalone control plane: %w", err)
		}
		var cidrs []string
		if cfg.remoteAllowedCIDRs != "" {
			cidrs = strings.Split(cfg.remoteAllowedCIDRs, ",")
		}
		home.RemoteAccess, err = kube.NewRemoteAccessPolicy(cidrs)
		if err != nil {
			return fmt.Errorf("configure remote access for inspection: %w", err)
		}
		reg = kube.NewRegistryWithContext(ctx, scope.DefaultCluster)
		reg.SetManagement(home)
	} else {
		_, reg, err = managementClients(ctx, cfg, store)
		if err != nil {
			return fmt.Errorf("connect to control plane for access reset: %w", err)
		}
	}
	ns, _ := cfg.managementNamespaces()
	scopes, err := reset.Observe(ctx, reg, ns, cfg.remoteClusters)
	if err != nil {
		return fmt.Errorf("collect access reset inventory: %w", err)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	var result any
	switch args[0] {
	case "dry-run":
		report, err := reset.Inspect(ctx, store, credential, scopes)
		if err != nil {
			return fmt.Errorf("inspect access policy: %w", err)
		}
		result = report
	case "checkpoint", "verify-recovery":
		checkpoint, err := reset.Checkpoint(ctx, store, credential, scopes)
		if err != nil {
			return fmt.Errorf("create recovery checkpoint: %w", err)
		}
		if args[0] == "verify-recovery" {
			var expected reset.RecoveryCheckpoint
			if err := loadResetInput(*checkpointPath, &expected); err != nil {
				return fmt.Errorf("load recovery checkpoint: %w", err)
			}
			if err := checkpoint.Verify(expected); err != nil {
				return fmt.Errorf("verify recovery checkpoint: %w", err)
			}
		}
		result = checkpoint
	default:
		var f reset.Fence
		if err := loadResetInput(*fencePath, &f); err != nil {
			return fmt.Errorf("load maintenance fence: %w", err)
		}
		hash, err := verifyResetBackup(ctx, *backupPath, cfg.dbDSN, store, f, scopes)
		if err != nil {
			return fmt.Errorf("verify SQL backup: %w", err)
		}
		// A large backup can take long enough for inventory to drift. Use the
		// new observation for the final snapshot under the database lock.
		scopes, err = reset.Observe(ctx, reg, ns, cfg.remoteClusters)
		if err != nil {
			return fmt.Errorf("refresh fenced access reset inventory: %w", err)
		}
		if !cfg.standalone {
			if err := reset.VerifyDeploymentDrained(ctx, reg.Management().Typed, cfg.namespace); err != nil {
				return fmt.Errorf("verify API maintenance fence: %w", err)
			}
		}
		// Release the inspection reader before acquiring exclusive database access.
		if err := store.Close(); err != nil {
			return fmt.Errorf("close access reset inspection: %w", err)
		}
		writer, err := db.Open(ctx, cfg.dbDriver, cfg.dbDSN)
		if err != nil {
			return fmt.Errorf("open database for access reset: %w", err)
		}
		defer func() { _ = writer.Close() }()
		if err := verifyDatabaseDrained(ctx, writer); err != nil {
			return fmt.Errorf("verify database maintenance fence: %w", err)
		}
		activated, err := reset.Activate(ctx, writer, credential, scopes, f, hash)
		if err != nil {
			return fmt.Errorf("activate access reset: %w", err)
		}
		result = map[string]bool{"activated": activated, "active": true}
	}
	if err := enc.Encode(result); err != nil {
		return fmt.Errorf("write access reset result: %w", err)
	}
	return nil
}

func verifyResetBackup(ctx context.Context, path, dsn string, live *db.Store, fence reset.Fence, scopes []reset.Scope) (string, error) {
	if err := fence.ValidateAuditHead(); err != nil {
		return "", fmt.Errorf("verify independent audit evidence: %w", err)
	}
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", fmt.Errorf("open backup directory: %w", err)
	}
	defer func() { _ = dir.Close() }()
	info, err := dir.Stat(filepath.Base(path))
	if err != nil {
		return "", fmt.Errorf("stat backup: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return "", errors.New("a non-empty regular backup file is required")
	}
	file, err := dir.Open(filepath.Base(path))
	if err != nil {
		return "", fmt.Errorf("open backup: %w", err)
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("inspect open backup: %w", err)
	}
	if !os.SameFile(info, opened) {
		return "", errors.New("backup file changed during verification")
	}
	// Inspect only the bytes that supplied the digest. A private directory
	// also keeps SQLite from picking up WAL or journal files beside the input.
	scratch, err := os.MkdirTemp("", "gameplane-reset-*")
	if err != nil {
		return "", fmt.Errorf("create private backup inspection directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	copyFile, err := os.CreateTemp(scratch, "backup-*")
	if err != nil {
		return "", fmt.Errorf("create backup inspection copy: %w", err)
	}
	defer func() { _ = copyFile.Close() }()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(hash, copyFile), io.LimitReader(file, info.Size()+1))
	if err != nil {
		return "", fmt.Errorf("copy and hash backup: %w", err)
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if n != info.Size() || digest != fence.BackupSHA256 {
		return "", errors.New("backup does not match the fenced SHA-256")
	}
	switch live.Driver {
	case "sqlite":
		dbPath, _, _ := strings.Cut(strings.TrimPrefix(dsn, "file:"), "?")
		current, err := os.Stat(dbPath)
		if err != nil {
			return "", fmt.Errorf("identify live database: %w", err)
		}
		if os.SameFile(info, current) || strings.ContainsAny(path, "?#") || strings.HasPrefix(path, "file:") {
			return "", errors.New("expected a separate SQLite backup file path")
		}
		if err := reset.VerifySQLiteBackup(ctx, live, copyFile.Name(), fence, scopes); err != nil {
			return "", fmt.Errorf("inspect SQLite backup: %w", err)
		}
	case "postgres":
		if _, err := copyFile.Seek(0, io.SeekStart); err != nil {
			return "", fmt.Errorf("rewind PostgreSQL backup: %w", err)
		}
		if err := verifyPostgresBackup(ctx, copyFile, live, fence, scopes); err != nil {
			return "", fmt.Errorf("inspect PostgreSQL backup: %w", err)
		}
	default:
		return "", errors.New("unsupported backup driver")
	}
	return digest, nil
}

func loadResetInput(path string, target any) error {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("open reset input directory: %w", err)
	}
	defer func() { _ = dir.Close() }()
	f, err := dir.Open(filepath.Base(path))
	if err != nil {
		return fmt.Errorf("open reset input file: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("inspect reset input file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return errors.New("expected a regular reset input file of at most 1 MiB")
	}
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return fmt.Errorf("read reset input: %w", err)
	}
	if len(raw) > 1<<20 || !utf8.Valid(raw) || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) || !strictjson.Decode(raw, target) {
		return errors.New("expected one reset JSON object with unique, known fields and at most 1 MiB")
	}
	return nil
}
