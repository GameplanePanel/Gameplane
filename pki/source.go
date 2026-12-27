package pki

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// The file names in a mounted Secret, and its data keys.
const (
	CertFile = "tls.crt"
	KeyFile  = "tls.key"
	CAFile   = "ca.crt"
)

// Material is what one part needs for its connections, in PEM.
type Material struct {
	Cert, Key, CA []byte
}

// Source returns a part's current material. It is asked again for every new
// connection, so a renewed certificate needs no restart. A source that cannot
// return usable material returns an error; there is no fallback to old trust.
type Source interface {
	Load() (Material, error)
}

// SourceFunc makes a Source of a function.
type SourceFunc func() (Material, error)

// Load calls f.
func (f SourceFunc) Load() (Material, error) { return f() }

// DirSource reads the material from a mounted Secret.
type DirSource string

// Load reads the three files from one generation of the mount. Kubernetes
// swaps the "..data" link when a Secret changes; following it once keeps a
// certificate of one generation from meeting the key of the next.
func (d DirSource) Load() (Material, error) { return retryMissing(d.read) }

// loadAttempts is more than a change of the files can use up: each one needs
// a new generation between finding the folder and reading its last file.
const loadAttempts = 5

// retryMissing reads again when a file is not there. The writer removes the
// old generation right after it switches to the new one, which can be while
// somebody still reads the old one.
func retryMissing(read func() (Material, error)) (Material, error) {
	var m Material
	var err error
	for range loadAttempts {
		if m, err = read(); !errors.Is(err, fs.ErrNotExist) {
			break
		}
	}
	return m, err
}

func (d DirSource) read() (Material, error) {
	dir := string(d)
	target, err := os.Readlink(filepath.Join(dir, "..data"))
	switch {
	case err == nil:
		dir = filepath.Join(dir, target)
	case !errors.Is(err, os.ErrNotExist):
		return Material{}, fmt.Errorf("resolve the mounted certificate: %w", err)
	}
	var m Material
	for _, file := range []struct {
		name string
		into *[]byte
	}{{CertFile, &m.Cert}, {KeyFile, &m.Key}, {CAFile, &m.CA}} {
		data, err := fs.ReadFile(os.DirFS(dir), file.name)
		if err != nil {
			return Material{}, fmt.Errorf("read %s: %w", filepath.Join(string(d), file.name), err)
		}
		*file.into = data
	}
	return m, nil
}

// parsed is material ready for a handshake.
type parsed struct {
	cert tls.Certificate
	pool *x509.CertPool
}

func load(src Source) (*parsed, error) {
	m, err := src.Load()
	if err != nil {
		return nil, fmt.Errorf("load certificate: %w", err)
	}
	cert, err := tls.X509KeyPair(m.Cert, m.Key)
	if err != nil {
		return nil, fmt.Errorf("load certificate: %w", err)
	}
	cas, err := ParseCertificates(m.CA)
	if err != nil {
		return nil, fmt.Errorf("load trusted authorities: %w", err)
	}
	pool := x509.NewCertPool()
	for _, ca := range cas {
		pool.AddCert(ca)
	}
	return &parsed{cert: cert, pool: pool}, nil
}

// Check reports whether the source has usable material now. A part calls it
// before it starts to listen, so a missing file is named in its first message.
func Check(src Source) error {
	_, err := load(src)
	return err
}
