package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/pki"
)

func TestPKIFilesWritesTheComposePanel(t *testing.T) {
	dir, user := t.TempDir(), strconv.Itoa(os.Getuid())
	if err := runPKI(t.Context(), []string{"files", "--dir", dir, "--once", "--api-user", user, "--web-user", user}); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]struct {
		role pki.Role
		name string
	}{"gameplane-pki-api": {pki.RoleAPI, "api"}, "gameplane-pki-web": {pki.RoleWeb, "localhost"}} {
		material, err := pki.DirSource(filepath.Join(dir, folder)).Load()
		if err != nil {
			t.Fatal(err)
		}
		certs, err := pki.ParseCertificates(material.Cert)
		if err != nil {
			t.Fatal(err)
		}
		if id, err := pki.IdentityOf(certs[0]); err != nil || id.Role != want.role || id.Namespace != "compose" {
			t.Errorf("%s: %s, %v", folder, id, err)
		}
		if err := certs[0].VerifyHostname(want.name); err != nil {
			t.Errorf("%s: %v", folder, err)
		}
	}
}

func TestPKIRefusesBadArguments(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for name, args := range map[string][]string{
		"no command":       nil,
		"unknown command":  {"other"},
		"unknown flag":     {"files", "--other"},
		"renews too early": {"files", "--dir", t.TempDir(), "--certificate-lifetime=2h", "--renew-before=90m"},
		"no cluster":       {"serve", "--namespace=system"},
	} {
		if err := runPKI(ctx, args); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
