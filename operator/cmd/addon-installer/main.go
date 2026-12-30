// Command addon-installer runs Helm for the add-ons the main admin installs or
// upgrades from the panel (spec 058, User Story 6). It listens on no port: it
// reads requests from a ConfigMap and writes the results to another. With
// -migrate it installs the add-ons of an upgraded main release once instead
// (contracts/migration.md).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"

	"github.com/GameplanePanel/gameplane/operator/internal/addoninstall"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("addon-installer stopped", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	chartsDir := flag.String("charts-dir", "/charts", "folder with the packaged add-on charts and their VERSION file")
	migrateDir := flag.String("migrate", "", "folder with the mounted old settings: install their add-ons once and exit")
	check := flag.Bool("check", false, "with -migrate, only check the old settings and exit")
	roleBinding := flag.String("role-binding", "", "with -migrate, the ClusterRoleBinding to remove at the end")
	flag.Parse()

	namespace := os.Getenv("GAMEPLANE_NAMESPACE")
	if namespace == "" {
		return errors.New("GAMEPLANE_NAMESPACE is not set")
	}
	version, err := os.ReadFile(*chartsDir + "/VERSION")
	if err != nil {
		return fmt.Errorf("read the version of the charts: %w", err)
	}
	if err := addoninstall.CheckCharts(*chartsDir); err != nil {
		return err
	}
	var migration *addoninstall.Migration
	if *migrateDir != "" {
		old, pending, err := addoninstall.LoadMigration(*migrateDir)
		if err != nil {
			return err
		}
		if *check {
			logger.Info("old settings checked", "addons", pending)
			return nil
		}
		migration = &addoninstall.Migration{
			Old: old, Pending: pending, RoleBinding: *roleBinding,
			ServiceAccount: os.Getenv("MIGRATION_SERVICE_ACCOUNT"),
			JobName:        os.Getenv("MIGRATION_JOB_NAME"), JobUID: types.UID(os.Getenv("MIGRATION_JOB_UID")),
		}
	}
	config, err := rest.InClusterConfig()
	if err != nil {
		return fmt.Errorf("find the cluster: %w", err)
	}
	// Every look at the seven add-ons takes 14 calls.
	config.QPS, config.Burst = 20, 40
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("connect to the cluster: %w", err)
	}
	meta, err := metadata.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("connect to the cluster: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	installer := &addoninstall.Installer{
		Client:    client,
		Metadata:  meta,
		Helm:      addoninstall.CLI{ChartsDir: *chartsDir, Namespace: namespace, NoWait: migration != nil},
		Namespace: namespace,
		Version:   strings.TrimSpace(string(version)),
		Logger:    logger,
	}
	if migration != nil {
		ctx, cancel := context.WithTimeout(ctx, addoninstall.MigrationBudget)
		defer cancel()
		migration.Installer = installer
		migration.Run(ctx)
		return nil
	}
	logger.Info("addon-installer started", "version", installer.Version, "namespace", namespace)
	installer.Run(ctx)
	return nil
}
