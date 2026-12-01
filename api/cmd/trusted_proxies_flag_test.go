package main

import (
	"flag"
	"reflect"
	"testing"
)

// The serve path calls cfg.resolveTrustedProxies after fs.Parse, which splits
// cfg.trustedProxiesRaw into cfg.trustedProxies (AN-2). These tests cover the
// flag value and the split the serve path applies to it.

func TestBindFlags_TrustedProxiesFlagReachesRawValue(t *testing.T) {
	t.Setenv("GAMEPLANE_TRUSTED_PROXIES", "")
	var cfg config
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	cfg.bindFlags(fs)
	if err := fs.Parse([]string{"--trusted-proxies=203.0.113.1/32"}); err != nil {
		t.Fatal(err)
	}
	cfg.resolveTrustedProxies()
	if cfg.trustedProxiesRaw != "203.0.113.1/32" {
		t.Fatalf("trustedProxiesRaw = %q; want the --trusted-proxies value", cfg.trustedProxiesRaw)
	}
	if want := []string{"203.0.113.1/32"}; !reflect.DeepEqual(cfg.trustedProxies, want) {
		t.Fatalf("trustedProxies = %v; want %v", cfg.trustedProxies, want)
	}
}

func TestBindFlags_TrustedProxiesEnvDefault(t *testing.T) {
	t.Setenv("GAMEPLANE_TRUSTED_PROXIES", "198.51.100.0/24")
	var cfg config
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	cfg.bindFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if cfg.trustedProxiesRaw != "198.51.100.0/24" {
		t.Fatalf("trustedProxiesRaw = %q; want the GAMEPLANE_TRUSTED_PROXIES value", cfg.trustedProxiesRaw)
	}
}

func TestBindFlags_AllowNewerSchema(t *testing.T) {
	t.Setenv("GAMEPLANE_ALLOW_NEWER_SCHEMA", "")
	var off config
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	off.bindFlags(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if off.allowNewerSchema {
		t.Fatal("allowNewerSchema defaults to true; want false")
	}

	var on config
	fs = flag.NewFlagSet("serve", flag.ContinueOnError)
	on.bindFlags(fs)
	if err := fs.Parse([]string{"--allow-newer-schema"}); err != nil {
		t.Fatal(err)
	}
	if !on.allowNewerSchema {
		t.Fatal("--allow-newer-schema did not set allowNewerSchema")
	}
}
