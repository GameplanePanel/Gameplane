package handlers

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	corev1 "k8s.io/api/core/v1"
)

// Destination Secret keys for sftp: repositories. They match the keys a git
// ModuleSource uses and the ones the operator mounts for the agent's SSH
// helper (operator/internal/controller/backup_repo_ssh.go).
const (
	destinationSSHKeyKey     = "ssh-privatekey"
	destinationKnownHostsKey = "known_hosts"

	maxDestinationSSHKeyBytes     = 16 << 10
	maxDestinationKnownHostsBytes = 64 << 10
)

func isSFTPURL(repo string) bool {
	return strings.HasPrefix(strings.TrimSpace(repo), "sftp:")
}

func hasSecretKey(s *corev1.Secret, key string) bool {
	if len(s.Data[key]) > 0 {
		return true
	}
	return s.StringData[key] != ""
}

// destinationSecretData is the stringData written for a destination.
func destinationSecretData(in *destinationCreate) map[string]string {
	data := map[string]string{"repo": in.URL, "password": in.Password}
	if isSFTPURL(in.URL) {
		data[destinationSSHKeyKey] = withTrailingNewline(in.SSHPrivateKey)
		data[destinationKnownHostsKey] = withTrailingNewline(in.KnownHosts)
	}
	for k, v := range in.Credentials {
		data[k] = v
	}
	return data
}

func withTrailingNewline(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	return s + "\n"
}

// validateDestinationSSH checks the SSH fields: an sftp: URL needs a user, a
// private key restic can use without a passphrase, and known_hosts lines that
// pin the URL's host. Other URLs must not carry SSH fields.
func validateDestinationSSH(in *destinationCreate) error {
	if !isSFTPURL(in.URL) {
		if strings.TrimSpace(in.SSHPrivateKey) != "" || strings.TrimSpace(in.KnownHosts) != "" {
			return errors.New("an SSH private key and known hosts only apply to sftp: repositories")
		}
		return nil
	}
	host, port, err := sftpHostPort(in.URL)
	if err != nil {
		return err
	}
	if strings.TrimSpace(in.SSHPrivateKey) == "" || strings.TrimSpace(in.KnownHosts) == "" {
		return errors.New("an sftp: repository needs an SSH private key and known hosts")
	}
	if len(in.SSHPrivateKey) > maxDestinationSSHKeyBytes {
		return errors.New("the SSH private key is too large")
	}
	if len(in.KnownHosts) > maxDestinationKnownHostsBytes {
		return errors.New("known hosts is too large")
	}
	if _, err := ssh.ParsePrivateKey([]byte(in.SSHPrivateKey)); err != nil {
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return errors.New("the SSH private key has a passphrase; use a key without one")
		}
		return errors.New("the SSH private key is not a valid OpenSSH or PEM private key")
	}
	return checkKnownHosts(in.KnownHosts, net.JoinHostPort(host, port))
}

// sftpHostPort returns the host and port of an sftp: repository URL in
// either of restic's forms, sftp:user@host:/path or
// sftp://user@host[:port]//path. A user is required: the SSH helper does not
// guess one.
func sftpHostPort(repo string) (string, string, error) {
	repo = strings.TrimSpace(repo)
	var user, host, port string
	if strings.HasPrefix(repo, "sftp://") {
		u, err := url.Parse(repo)
		if err != nil || u.Hostname() == "" {
			return "", "", errors.New("the sftp: URL is not valid; use sftp:user@host:/path")
		}
		user, host, port = u.User.Username(), u.Hostname(), u.Port()
	} else {
		rest := strings.TrimPrefix(repo, "sftp:")
		at := strings.Index(rest, "@")
		if at >= 0 {
			user, rest = rest[:at], rest[at+1:]
		}
		if strings.HasPrefix(rest, "[") {
			end := strings.Index(rest, "]")
			if end < 0 {
				return "", "", errors.New("the sftp: URL is not valid; use sftp:user@host:/path")
			}
			host, rest = rest[1:end], rest[end+1:]
		} else {
			colon := strings.Index(rest, ":")
			if colon < 0 {
				return "", "", errors.New("the sftp: URL is not valid; use sftp:user@host:/path")
			}
			host, rest = rest[:colon], rest[colon:]
		}
		if !strings.HasPrefix(rest, ":") || len(rest) < 2 {
			return "", "", errors.New("the sftp: URL is not valid; use sftp:user@host:/path")
		}
	}
	if host == "" {
		return "", "", errors.New("the sftp: URL has no host; use sftp:user@host:/path")
	}
	if user == "" {
		return "", "", errors.New("the sftp: URL has no user; use sftp:user@host:/path")
	}
	if port == "" {
		port = "22"
	}
	return host, port, nil
}

// checkKnownHosts parses known_hosts text and requires an entry for address
// (host:port). Hashed names and wildcard patterns are accepted without a
// match here: the agent's helper applies them when it connects.
func checkKnownHosts(text, address string) error {
	want := knownhosts.Normalize(address)
	rest := []byte(text)
	entries, matched, opaque := 0, false, false
	for {
		marker, hosts, _, _, next, err := ssh.ParseKnownHosts(rest)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("known hosts has a line that is not a known_hosts entry: %w", err)
		}
		rest = next
		if marker != "" {
			continue
		}
		entries++
		for _, h := range hosts {
			switch {
			case strings.HasPrefix(h, "|1|"), strings.ContainsAny(h, "*?!"):
				// Hashed names and patterns are not resolved here.
				opaque = true
			case knownhosts.Normalize(h) == want:
				matched = true
			}
		}
	}
	if entries == 0 {
		return errors.New("known hosts has no host key; paste the output of ssh-keyscan for the server")
	}
	if !matched && !opaque {
		return fmt.Errorf("known hosts has no entry for %s", want)
	}
	return nil
}
