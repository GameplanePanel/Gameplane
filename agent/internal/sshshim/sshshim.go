// Package sshshim is the "ssh" command restic runs for sftp: backup
// repositories.
//
// restic starts an SFTP session by running `ssh <host> [-p port] [-l user] -s
// sftp` and speaking the SFTP protocol over that process's stdin and stdout.
// The restic Job pods run as a user id that has no entry in the image's
// /etc/passwd, and OpenSSH's client exits at once in that case ("No user
// exists for uid"); the archive worker runs restic in the distroless agent
// image, which has no ssh at all. The operator therefore copies the agent
// binary into the pod as "ssh" (see Install) and puts it first on PATH, and
// this package answers that one command line.
//
// It authenticates with the destination Secret's private key only, and only
// accepts a host key listed in the Secret's known_hosts: there is no
// trust-on-first-use and no way to skip the host key check.
package sshshim

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	// KeyDir is where the operator mounts the destination Secret's
	// ssh-privatekey and known_hosts keys.
	KeyDir = "/gameplane-ssh"
	// PrivateKeyFile is the client key read from KeyDir.
	PrivateKeyFile = KeyDir + "/ssh-privatekey"
	// KnownHostsFile holds the pinned server host keys, read from KeyDir.
	KnownHostsFile = KeyDir + "/known_hosts"

	// dialTimeout bounds the TCP connect and the SSH handshake.
	dialTimeout = 30 * time.Second
	// executableMode is the mode of the installed copy.
	executableMode os.FileMode = 0o755
	// exitFailure is the exit status OpenSSH uses for its own errors.
	exitFailure = 255
)

// Config is one connection request, parsed from restic's command line.
type Config struct {
	Host string
	Port string
	User string
}

// ParseArgs parses the argument list restic builds for an sftp: repository:
// `<host> [-p port] [-l user] -s sftp`. Anything else is refused, so the shim
// can never be used as a general SSH client.
func ParseArgs(args []string) (Config, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") || args[0] == "" {
		return Config{}, errors.New("usage: ssh <host> [-p port] [-l user] -s sftp")
	}
	cfg := Config{Host: strings.TrimSuffix(strings.TrimPrefix(args[0], "["), "]"), Port: "22"}
	subsystem := ""
	for i := 1; i < len(args); i += 2 {
		if i+1 >= len(args) {
			return Config{}, fmt.Errorf("option %q needs a value", args[i])
		}
		v := args[i+1]
		switch args[i] {
		case "-p":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 65535 {
				return Config{}, fmt.Errorf("invalid port %q", v)
			}
			cfg.Port = v
		case "-l":
			cfg.User = v
		case "-s":
			subsystem = v
		default:
			return Config{}, fmt.Errorf("unsupported option %q", args[i])
		}
	}
	if subsystem != "sftp" {
		return Config{}, errors.New("only the sftp subsystem is supported")
	}
	if cfg.User == "" {
		return Config{}, errors.New("the repository URL has no user: use sftp:user@host:/path")
	}
	return cfg, nil
}

// clientConfig builds the SSH client configuration from the key and
// known_hosts files. The host key algorithms are limited to the types pinned
// for this host, so a server that also has keys of other types still
// negotiates the pinned one instead of failing the check.
func clientConfig(cfg Config, keyFile, knownHostsFile string) (*ssh.ClientConfig, error) {
	keyPEM, err := os.ReadFile(filepath.Clean(keyFile))
	if err != nil {
		return nil, fmt.Errorf("read private key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	hostKeys, err := knownhosts.New(knownHostsFile)
	if err != nil {
		return nil, fmt.Errorf("read known_hosts: %w", err)
	}
	address := net.JoinHostPort(cfg.Host, cfg.Port)
	algos, err := pinnedAlgorithms(hostKeys, address)
	if err != nil {
		return nil, err
	}
	return &ssh.ClientConfig{
		User:              cfg.User,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback:   hostKeys,
		HostKeyAlgorithms: algos,
		Timeout:           dialTimeout,
	}, nil
}

// pinnedAlgorithms returns the host key algorithms known_hosts lists for
// address. It asks the callback about a key no host can have: the KeyError it
// returns carries every pinned key for that address.
func pinnedAlgorithms(hostKeys ssh.HostKeyCallback, address string) ([]string, error) {
	remote := &net.TCPAddr{IP: net.IPv4zero}
	err := hostKeys(address, remote, probeKey{})
	var keyErr *knownhosts.KeyError
	if !errors.As(err, &keyErr) || len(keyErr.Want) == 0 {
		return nil, fmt.Errorf("known_hosts has no entry for %s", address)
	}
	var algos []string
	seen := map[string]bool{}
	for _, k := range keyErr.Want {
		for _, a := range algorithmsFor(k.Key.Type()) {
			if !seen[a] {
				seen[a] = true
				algos = append(algos, a)
			}
		}
	}
	return algos, nil
}

// algorithmsFor maps a key type to the signature algorithms that verify it:
// an RSA host key signs with rsa-sha2-512 or rsa-sha2-256 on current servers.
func algorithmsFor(keyType string) []string {
	if keyType == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}
	return []string{keyType}
}

// probeKey is a public key that matches no known_hosts entry.
type probeKey struct{}

func (probeKey) Type() string                        { return "gameplane-probe" }
func (probeKey) Marshal() []byte                     { return []byte("gameplane-probe") }
func (probeKey) Verify([]byte, *ssh.Signature) error { return errors.New("probe key") }

// Run connects, starts the sftp subsystem and copies it to stdin and stdout
// until either side closes.
func Run(ctx context.Context, cfg Config, keyFile, knownHostsFile string, stdin io.Reader, stdout, stderr io.Writer) error {
	clientCfg, err := clientConfig(cfg, keyFile, knownHostsFile)
	if err != nil {
		return err
	}
	address := net.JoinHostPort(cfg.Host, cfg.Port)
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("connect %s: %w", address, err)
	}
	if err := conn.SetDeadline(time.Now().Add(dialTimeout)); err != nil {
		_ = conn.Close()
		return fmt.Errorf("set handshake deadline: %w", err)
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, address, clientCfg)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("ssh handshake with %s: %w", address, err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = sshConn.Close()
		return fmt.Errorf("clear handshake deadline: %w", err)
	}
	client := ssh.NewClient(sshConn, chans, reqs)
	defer func() { _ = client.Close() }()
	session, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("open session: %w", err)
	}
	defer func() { _ = session.Close() }()
	// RequestSubsystem does not start the session the way Start or Run
	// do, so Session.Wait cannot be used: the pipes carry the SFTP stream
	// and the session ends when the server closes its side.
	in, err := session.StdinPipe()
	if err != nil {
		return fmt.Errorf("sftp stdin: %w", err)
	}
	out, err := session.StdoutPipe()
	if err != nil {
		return fmt.Errorf("sftp stdout: %w", err)
	}
	errOut, err := session.StderrPipe()
	if err != nil {
		return fmt.Errorf("sftp stderr: %w", err)
	}
	if err := session.RequestSubsystem("sftp"); err != nil {
		return fmt.Errorf("start sftp subsystem: %w", err)
	}
	go func() {
		if stdin != nil {
			_, _ = io.Copy(in, stdin)
		}
		_ = in.Close()
	}()
	go func() { _, _ = io.Copy(stderr, errOut) }()
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(stdout, out)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("sftp session: %w", err)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("sftp session: %w", ctx.Err())
	}
}

// Main is the entry point when the agent binary runs as "ssh". It returns the
// process exit status.
func Main(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cfg, err := ParseArgs(args)
	if err == nil {
		err = Run(ctx, cfg, PrivateKeyFile, KnownHostsFile, stdin, stdout, stderr)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gameplane ssh: %v\n", err)
		return exitFailure
	}
	return 0
}

// Install copies the running executable to dir/ssh with mode 0755. The
// operator runs it in an init container (the agent image has no shell or cp)
// so restic in the other containers of the pod finds it first on PATH.
func Install(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find executable: %w", err)
	}
	return copyExecutable(self, filepath.Join(dir, "ssh"))
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(filepath.Clean(src))
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(filepath.Clean(dst), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	// restic runs as another user id in some pods (the server's applied
	// user), so the copy must be executable by everyone in the pod.
	if err := out.Chmod(executableMode); err != nil {
		_ = out.Close()
		return fmt.Errorf("chmod %s: %w", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("copy to %s: %w", dst, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close %s: %w", dst, err)
	}
	return nil
}
