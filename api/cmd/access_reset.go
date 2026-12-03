package main

import (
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
		backup, err := os.Open(*backupPath)
		if err != nil {
			return err
		}
		defer func() { _ = backup.Close() }()
		hash := sha256.New()
		size, err := io.Copy(hash, backup)
		if err != nil || size == 0 {
			return errors.New("could not verify SQL backup")
		}
		writer, err := db.Open(ctx, cfg.dbDriver, cfg.dbDSN)
		if err != nil {
			return err
		}
		defer func() { _ = writer.Close() }()
		activated, err := reset.Activate(ctx, writer, credential, scopes, f, hex.EncodeToString(hash.Sum(nil)))
		if err != nil {
			return err
		}
		return enc.Encode(map[string]bool{"activated": activated, "active": true})
	}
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
