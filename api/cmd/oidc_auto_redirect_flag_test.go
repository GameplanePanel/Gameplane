package main

import (
	"flag"
	"os"
	"testing"
)

func TestBindFlags_OIDCAutoRedirect(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  string
		args []string
		want bool
	}{
		{name: "env true", env: "true", want: true},
		{name: "an empty env value keeps the default", env: "", want: true},
		{name: "env turns it off", env: "false", want: false},
		{name: "flag turns it off", env: "true", args: []string{"--oidc-auto-redirect=false"}, want: false},
		{name: "flag wins over env", env: "false", args: []string{"--oidc-auto-redirect=true"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GAMEPLANE_OIDC_AUTO_REDIRECT", tc.env)
			var cfg config
			fs := flag.NewFlagSet("serve", flag.ContinueOnError)
			cfg.bindFlags(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if cfg.oidcAutoRedirect != tc.want {
				t.Fatalf("oidcAutoRedirect = %v, want %v", cfg.oidcAutoRedirect, tc.want)
			}
		})
	}
}

func TestBindFlags_OIDCAutoRedirectEnvUnset(t *testing.T) {
	// Setenv registers the restore; the variable must be absent, not empty.
	t.Setenv("GAMEPLANE_OIDC_AUTO_REDIRECT", "")
	if err := os.Unsetenv("GAMEPLANE_OIDC_AUTO_REDIRECT"); err != nil {
		t.Fatal(err)
	}
	var cfg config
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	cfg.bindFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if !cfg.oidcAutoRedirect {
		t.Fatal("oidcAutoRedirect = false with no flag or env; want true")
	}
}
