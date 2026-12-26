package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const viewerPrefix = "scale-bench-viewer-"

func adminSession(ctx context.Context, cfg config) (*apiSession, error) {
	pw, err := os.ReadFile(filepath.Clean(cfg.adminPassFile))
	if err != nil {
		return nil, fmt.Errorf("read admin password: %w", err)
	}
	config, err := apiTLS(cfg.apiCAFile)
	if err != nil {
		return nil, err
	}
	s := newSession(cfg.apiURL, config)
	if err := s.login(ctx, cfg.adminUser, strings.TrimSpace(string(pw))); err != nil {
		return nil, err
	}
	return s, nil
}

// apiTLS trusts the certificate authority of the install under test. The
// benchmark reaches the API by a node's address, so it checks the certificate
// against the name of the API's Service.
func apiTLS(caFile string) (*tls.Config, error) {
	if caFile == "" {
		return &tls.Config{MinVersion: tls.VersionTLS12}, nil
	}
	pem, err := os.ReadFile(filepath.Clean(caFile))
	if err != nil {
		return nil, fmt.Errorf("read the API's certificate authority: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s holds no certificate", caFile)
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: "gameplane-api"}, nil
}

// createViewers makes one read-only account per viewer and logs each in.
func createViewers(ctx context.Context, admin *apiSession, base string, n int) ([]*apiSession, error) {
	run := 100000 + randInt(900000)
	out := make([]*apiSession, 0, n)
	for i := range n {
		name := fmt.Sprintf("%s%d-%d", viewerPrefix, run, i)
		password := fmt.Sprintf("sb-%d-%d-%d", randInt(1<<62), randInt(1<<62), i)
		status, body, _, err := admin.do(ctx, http.MethodPost, "/users", map[string]string{
			"username": name, "password": password, "role": "viewer",
		})
		if err != nil {
			return out, fmt.Errorf("create viewer: %w", err)
		}
		if status < 200 || status > 299 {
			return out, fmt.Errorf("create viewer %s: status %d: %s", name, status, body)
		}
		s := newSession(base, admin.tls)
		if err := s.login(ctx, name, password); err != nil {
			return out, err
		}
		out = append(out, s)
	}
	return out, nil
}

// deleteViewers removes every benchmark account.
func deleteViewers(ctx context.Context, admin *apiSession) error {
	status, body, _, err := admin.do(ctx, http.MethodGet, "/users", nil)
	if err != nil {
		return fmt.Errorf("list users: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("list users: status %d", status)
	}
	var users []struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	if err := json.Unmarshal(body, &users); err != nil {
		return fmt.Errorf("decode users: %w", err)
	}
	var errs []error
	for _, u := range users {
		if !strings.HasPrefix(u.Username, viewerPrefix) {
			continue
		}
		status, _, _, err := admin.do(ctx, http.MethodDelete, "/users/"+strconv.FormatInt(u.ID, 10), nil)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("delete user %s: %w", u.Username, err))
		case status >= 300:
			errs = append(errs, fmt.Errorf("delete user %s: status %d", u.Username, status))
		}
	}
	return errors.Join(errs...)
}
