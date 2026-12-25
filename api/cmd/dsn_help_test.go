package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"strings"
	"testing"
)

// secretEnvironment sets every environment variable that is the default of a
// flag and can hold a credential, each to a value that holds marker.
func secretEnvironment(t *testing.T, marker string) {
	t.Helper()
	t.Setenv("GAMEPLANE_DB_DSN", "postgres://panel:"+marker+"@database/panel")
	t.Setenv("GAMEPLANE_OIDC_CLIENT_SECRET", marker)
	t.Setenv("GAMEPLANE_CURSEFORGE_API_KEY", marker)
	t.Setenv("GAMEPLANE_AUDIT_WEBHOOK_URL", "https://collector.example/hook?token="+marker)
}

func TestServeHelpDoesNotPrintCredentialsFromEnvironment(t *testing.T) {
	const marker = "private-serve-help-value"
	secretEnvironment(t, marker)
	var cfg config
	var out bytes.Buffer
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(&out)
	cfg.bindFlags(fs)
	if err := fs.Parse([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("Parse(--help) = %v", err)
	}
	for _, name := range []string{"-db-dsn", "-oidc-client-secret", "-curseforge-api-key", "-audit-webhook-url"} {
		if !strings.Contains(out.String(), name) {
			t.Errorf("help does not list %s", name)
		}
	}
	if strings.Contains(out.String(), marker) {
		t.Fatalf("help prints a credential from the environment:\n%s", &out)
	}
}

func TestBootstrapAdminHelpDoesNotPrintDatabaseCredentials(t *testing.T) {
	const marker = "private-bootstrap-help-value"
	secretEnvironment(t, marker)
	var out bytes.Buffer
	err := bootstrapAdmin(t.Context(), []string{"--help"}, strings.NewReader(""), &out)
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(out.String(), "-db-dsn") {
		t.Fatalf("missing help: %v\n%s", err, &out)
	}
	if strings.Contains(out.String(), marker) {
		t.Fatalf("help prints the database password:\n%s", &out)
	}
}

func TestCredentialFlagsReadEnvironmentAndArgument(t *testing.T) {
	parseServe := func(t *testing.T, args ...string) config {
		t.Helper()
		var cfg config
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		cfg.bindFlags(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	parseBootstrap := func(t *testing.T, args ...string) bootstrapFlags {
		t.Helper()
		var bf bootstrapFlags
		fs := flag.NewFlagSet("bootstrap-admin", flag.ContinueOnError)
		bf.bind(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return bf
	}

	t.Run("environment is the default", func(t *testing.T) {
		secretEnvironment(t, "from-environment")
		cfg := parseServe(t)
		if cfg.dbDSN != "postgres://panel:from-environment@database/panel" ||
			cfg.oidcClientSecret != "from-environment" ||
			cfg.curseforgeAPIKey != "from-environment" ||
			cfg.auditWebhookURL != "https://collector.example/hook?token=from-environment" {
			t.Fatalf("serve ignored the environment: %q %q %q %q", cfg.dbDSN, cfg.oidcClientSecret, cfg.curseforgeAPIKey, cfg.auditWebhookURL)
		}
		if bf := parseBootstrap(t); bf.dbDSN != "postgres://panel:from-environment@database/panel" {
			t.Fatalf("bootstrap-admin ignored the environment: %q", bf.dbDSN)
		}
	})

	t.Run("argument wins over the environment", func(t *testing.T) {
		secretEnvironment(t, "from-environment")
		cfg := parseServe(t, "--db-dsn=file:/tmp/a.db", "--oidc-client-secret=a", "--curseforge-api-key=b", "--audit-webhook-url=https://c.example")
		if cfg.dbDSN != "file:/tmp/a.db" || cfg.oidcClientSecret != "a" || cfg.curseforgeAPIKey != "b" || cfg.auditWebhookURL != "https://c.example" {
			t.Fatalf("serve ignored an argument: %q %q %q %q", cfg.dbDSN, cfg.oidcClientSecret, cfg.curseforgeAPIKey, cfg.auditWebhookURL)
		}
		if bf := parseBootstrap(t, "--db-dsn", "file:/tmp/b.db"); bf.dbDSN != "file:/tmp/b.db" {
			t.Fatalf("bootstrap-admin ignored --db-dsn: %q", bf.dbDSN)
		}
	})

	t.Run("SQLite file without environment or argument", func(t *testing.T) {
		// Setenv registers the restore; the variable must be absent, not empty.
		t.Setenv("GAMEPLANE_DB_DSN", "")
		if err := os.Unsetenv("GAMEPLANE_DB_DSN"); err != nil {
			t.Fatal(err)
		}
		if cfg := parseServe(t); cfg.dbDSN != defaultSQLiteDSN {
			t.Fatalf("serve default = %q", cfg.dbDSN)
		}
		if bf := parseBootstrap(t); bf.dbDSN != defaultSQLiteDSN {
			t.Fatalf("bootstrap-admin default = %q", bf.dbDSN)
		}
	})
}
