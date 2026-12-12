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

	"github.com/GameplanePanel/gameplane/api/internal/controlplane"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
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
		return err
	}
	switch args[0] {
	case "dry-run", "activate", "checkpoint", "verify-recovery":
	default:
		return fmt.Errorf("unknown reset operation %q", args[0])
	}
	raw, err := io.ReadAll(io.LimitReader(in, 8193))
	if err != nil || len(raw) > 8192 {
		return errors.New("invalid administrator credential input")
	}
	credential := reset.BrowserSession(strings.TrimSpace(string(raw)))
	if *localAdmin != "" {
		credential = reset.LocalPassword(*localAdmin, strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r"))
	}
	store, err := db.OpenInspection(ctx, cfg.dbDriver, cfg.dbDSN)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	_, migrated, err := store.ResetSchema(ctx, store.DB)
	if err != nil {
		return err
	}
	if _, err := credential.Admin(ctx, store.DB, migrated); err != nil {
		return err
	}
	var reg *kube.Registry
	if cfg.standalone {
		home, err := controlplane.OpenInspection(store, cfg.panelKeyFile)
		if err != nil {
			return err
		}
		var cidrs []string
		if cfg.remoteAllowedCIDRs != "" {
			cidrs = strings.Split(cfg.remoteAllowedCIDRs, ",")
		}
		home.RemoteAccess, err = kube.NewRemoteAccessPolicy(cidrs)
		if err != nil {
			return err
		}
		reg = kube.NewRegistry(scope.DefaultCluster)
		reg.SetManagement(home)
	} else {
		_, reg, err = managementClients(ctx, cfg, store)
		if err != nil {
			return err
		}
	}
	ns, _ := cfg.managementNamespaces()
	scopes, err := reset.Observe(ctx, reg, ns)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	switch args[0] {
	case "dry-run":
		report, err := reset.Inspect(ctx, store, credential, scopes)
		if err != nil {
			return err
		}
		return enc.Encode(report)
	case "checkpoint", "verify-recovery":
		checkpoint, err := reset.Checkpoint(ctx, store, credential, scopes)
		if err != nil {
			return err
		}
		if args[0] == "verify-recovery" {
			var expected reset.RecoveryCheckpoint
			if err := loadResetInput(*checkpointPath, &expected); err != nil {
				return err
			}
			if err := checkpoint.Verify(expected); err != nil {
				return err
			}
		}
		return enc.Encode(checkpoint)
	default:
		var f reset.Fence
		if err := loadResetInput(*fencePath, &f); err != nil {
			return err
		}
		hash, err := verifyResetBackup(ctx, *backupPath, cfg.dbDSN, store, f, scopes)
		if err != nil {
			return fmt.Errorf("verify SQL backup: %w", err)
		}
		writer, err := db.Open(ctx, cfg.dbDriver, cfg.dbDSN)
		if err != nil {
			return err
		}
		defer func() { _ = writer.Close() }()
		activated, err := reset.Activate(ctx, writer, credential, scopes, f, hash)
		if err != nil {
			return err
		}
		return enc.Encode(map[string]bool{"activated": activated, "active": true})
	}
}

func verifyResetBackup(ctx context.Context, path, dsn string, live *db.Store, fence reset.Fence, scopes []reset.Scope) (string, error) {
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
	hash := sha256.New()
	n, err := io.Copy(hash, file)
	if err != nil {
		return "", fmt.Errorf("hash backup: %w", err)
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
		if err := reset.VerifySQLiteBackup(ctx, live, path, fence, scopes); err != nil {
			return "", fmt.Errorf("inspect SQLite backup: %w", err)
		}
	case "postgres":
		// Custom archives have an uncompressed header and table of contents,
		// even when their data blocks are compressed. The operator must also
		// verify a restore and compare the audit head under the fence.
		toc, err := io.ReadAll(io.NewSectionReader(file, 0, 16<<20))
		if err != nil {
			return "", fmt.Errorf("read pg_dump archive: %w", err)
		}
		if len(toc) < 512 || string(toc[:5]) != "PGDMP" || toc[5] != 1 || toc[10] != 1 ||
			!bytes.Contains(toc, []byte("TABLE DATA")) || !bytes.Contains(toc, []byte("schema_migrations")) || !bytes.Contains(toc, []byte("audit_events")) {
			return "", errors.New("expected a custom-format pg_dump with panel migrations and audit data")
		}
	default:
		return "", errors.New("unsupported backup driver")
	}
	return digest, nil
}

func loadResetInput(path string, target any) error {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	f, err := dir.Open(filepath.Base(path))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return errors.New("expected a regular reset input file of at most 1 MiB")
	}
	d := json.NewDecoder(io.LimitReader(f, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return err
	}
	if !errors.Is(d.Decode(new(any)), io.EOF) {
		return errors.New("trailing reset input")
	}
	return nil
}
