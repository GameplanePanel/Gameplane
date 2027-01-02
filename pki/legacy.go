package pki

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"slices"
)

// acceptLegacy lets a client reach a part that is still served by an old
// authority. It exists for the transition release only (OD-4) and goes away
// with the closing release.
//
// The server decides which of the two certificates is shown: it lists the
// authorities it accepts, and the certificate of the install CA wins when both
// would do. A server that shows an identity must have it from the install CA; a
// server without one must be served by the old authority.
func (c Client) acceptLegacy(config *tls.Config, current *parsed) error {
	old, err := load(c.Legacy)
	if errors.Is(err, fs.ErrNotExist) {
		// An install without an old authority has no such files.
		return nil
	}
	if err != nil {
		return fmt.Errorf("old authority: %w", err)
	}
	config.MinVersion = tls.VersionTLS12
	config.Certificates = nil
	config.RootCAs = x509.NewCertPool()
	for _, ca := range slices.Concat(current.cas, old.cas) {
		config.RootCAs.AddCert(ca)
	}
	config.GetClientCertificate = func(request *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		if request.SupportsCertificate(&current.cert) != nil && request.SupportsCertificate(&old.cert) == nil {
			return &old.cert, nil
		}
		return &current.cert, nil
	}
	config.VerifyConnection = func(state tls.ConnectionState) error {
		if _, err := Caller(&state); err != nil {
			return issuedBy(state, old.pool)
		}
		if err := issuedBy(state, current.pool); err != nil {
			return err
		}
		return c.Expect.check(state)
	}
	return nil
}

// issuedBy reports whether the server's certificate comes from one of roots.
// The name in it was already compared by crypto/tls.
func issuedBy(state tls.ConnectionState, roots *x509.CertPool) error {
	if len(state.PeerCertificates) == 0 {
		return ErrNoIdentity
	}
	intermediates := x509.NewCertPool()
	for _, cert := range state.PeerCertificates[1:] {
		intermediates.AddCert(cert)
	}
	if _, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates}); err != nil {
		return fmt.Errorf("server certificate is from the wrong authority: %w", err)
	}
	return nil
}
