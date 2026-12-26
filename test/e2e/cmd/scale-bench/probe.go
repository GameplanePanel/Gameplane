package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// apiSession is one logged-in user. Cookies are kept by hand because the
// API marks them Secure and the URL may be of a panel without TLS.
type apiSession struct {
	base string
	hc   *http.Client
	tls  *tls.Config
	csrf string

	username, password string
	loggedIn           time.Time

	mu      sync.Mutex
	cookies map[string]string
}

// newSession talks to the API at base and verifies it with config.
func newSession(base string, config *tls.Config) *apiSession {
	tr := &http.Transport{Proxy: nil, TLSClientConfig: config, MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second}
	return &apiSession{base: base, tls: config, hc: &http.Client{Transport: tr}, cookies: map[string]string{}}
}

func (s *apiSession) request(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, rd)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && s.csrf != "" {
		req.Header.Set("X-Gameplane-CSRF", s.csrf)
	}
	s.mu.Lock()
	for name, value := range s.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	s.mu.Unlock()
	return req, nil
}

// do performs one call and reads the whole body.
func (s *apiSession) do(ctx context.Context, method, path string, body any) (int, []byte, http.Header, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := s.request(ctx, method, path, body)
	if err != nil {
		return 0, nil, nil, err
	}
	resp, err := s.hc.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, resp.Header, fmt.Errorf("read %s: %w", path, err)
	}
	s.mu.Lock()
	for _, c := range resp.Cookies() {
		s.cookies[c.Name] = c.Value
	}
	s.mu.Unlock()
	return resp.StatusCode, data, resp.Header, nil
}

// refresh signs in again before the session reaches the API's 12-hour limit.
func (s *apiSession) refresh(ctx context.Context) error {
	if time.Since(s.loggedIn) < 10*time.Hour {
		return nil
	}
	return s.login(ctx, s.username, s.password)
}

// login signs in, waiting out 429 replies.
func (s *apiSession) login(ctx context.Context, username, password string) error {
	for {
		status, data, header, err := s.do(ctx, http.MethodPost, "/auth/login",
			map[string]string{"username": username, "password": password})
		if err != nil {
			return fmt.Errorf("login %s: %w", username, err)
		}
		if status == http.StatusTooManyRequests {
			wait, err := strconv.Atoi(header.Get("Retry-After"))
			if err != nil || wait < 1 {
				wait = 15
			}
			progress("login of %s rate limited, waiting %ds", username, wait)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(wait) * time.Second):
			}
			continue
		}
		if status != http.StatusOK {
			return fmt.Errorf("login %s: status %d", username, status)
		}
		var out struct {
			CSRF string `json:"csrf"`
		}
		if err := json.Unmarshal(data, &out); err != nil {
			return fmt.Errorf("decode login reply: %w", err)
		}
		s.csrf = out.CSRF
		s.username, s.password, s.loggedIn = username, password, time.Now()
		return nil
	}
}
