package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// sessionJar keeps the API's cookies and sends them over plain HTTP. The API
// marks them Secure, which the standard jar would hold back on the in-cluster
// Service address.
type sessionJar struct {
	mu      sync.Mutex
	cookies map[string]*http.Cookie
}

func (j *sessionJar) SetCookies(_ *url.URL, cookies []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range cookies {
		if c.MaxAge < 0 {
			delete(j.cookies, c.Name)
			continue
		}
		j.cookies[c.Name] = c
	}
}

func (j *sessionJar) Cookies(_ *url.URL) []*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]*http.Cookie, 0, len(j.cookies))
	for _, c := range j.cookies {
		out = append(out, c)
	}
	return out
}

// panel is one signed-in client of the API.
type panel struct {
	base string
	http *http.Client
	csrf string
}

func newPanel(base string) *panel {
	return &panel{base: base, http: &http.Client{
		Jar:     &sessionJar{cookies: map[string]*http.Cookie{}},
		Timeout: 15 * time.Second,
	}}
}

// do sends one request and returns the status and the body. A status outside
// 200 to 299 is an error too.
func (p *panel) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode the body of %s %s: %w", method, path, err)
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, payload)
	if err != nil {
		return nil, fmt.Errorf("build %s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("X-Gameplane-CSRF", p.csrf)
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read the answer to %s %s: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("%s %s: status %d", method, path, resp.StatusCode)
	}
	return data, nil
}

func (p *panel) login(ctx context.Context, username, password string) error {
	data, err := p.do(ctx, http.MethodPost, "/auth/login", map[string]string{"username": username, "password": password})
	if err != nil {
		return err
	}
	var answer struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return fmt.Errorf("decode the sign-in answer: %w", err)
	}
	if answer.CSRF == "" {
		return fmt.Errorf("the sign-in answer has no CSRF token")
	}
	p.csrf = answer.CSRF
	return nil
}

// createUser adds an account without a password, which costs the API one
// transaction and no password hash.
func (p *panel) createUser(ctx context.Context, name string) error {
	_, err := p.do(ctx, http.MethodPost, "/users", map[string]string{"username": name, "role": "viewer"})
	return err
}

// usernames lists every account the panel holds.
func (p *panel) usernames(ctx context.Context) (map[string]bool, error) {
	data, err := p.do(ctx, http.MethodGet, "/users", nil)
	if err != nil {
		return nil, err
	}
	var users []struct {
		Username string `json:"username"`
	}
	if err := json.Unmarshal(data, &users); err != nil {
		return nil, fmt.Errorf("decode the user list: %w", err)
	}
	out := make(map[string]bool, len(users))
	for _, u := range users {
		out[u.Username] = true
	}
	return out, nil
}
