package pki

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"
)

const (
	// CALifetime is how long a generated CA is valid.
	CALifetime = 10 * 365 * 24 * time.Hour
	// DefaultLifetime is how long a certificate of a part is valid.
	DefaultLifetime = 90 * 24 * time.Hour
	// DefaultRenewBefore is the time left at which a certificate is renewed.
	DefaultRenewBefore = 30 * 24 * time.Hour
	// clockTolerance lets a part whose clock is behind use a new certificate.
	clockTolerance = time.Hour
	// lifetimeTolerance is how far two issuers' clocks may differ before one
	// takes the other's certificate for one of a longer lifetime.
	lifetimeTolerance = time.Minute
)

// CA signs the certificates of one install.
type CA struct {
	cert   *x509.Certificate
	key    crypto.Signer
	bundle []byte
}

// NewCA creates a CA and returns it with its certificate and key in PEM.
func NewCA(commonName string, now time.Time) (ca *CA, certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generate CA key: %w", err)
	}
	template := &x509.Certificate{
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             now.Add(-clockTolerance),
		NotAfter:              now.Add(CALifetime),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create CA certificate: %w", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if keyPEM, err = encodeKey(key); err != nil {
		return nil, nil, nil, err
	}
	if ca, err = ParseCA(certPEM, keyPEM); err != nil {
		return nil, nil, nil, err
	}
	return ca, certPEM, keyPEM, nil
}

// ParseCA reads a CA. certPEM may hold several certificates: the one that
// belongs to the key signs, and all of them are handed to the parts as trust.
func ParseCA(certPEM, keyPEM []byte) (*CA, error) {
	certs, err := ParseCertificates(certPEM)
	if err != nil {
		return nil, fmt.Errorf("ca.crt: %w", err)
	}
	key, err := parseKey(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("ca.key: %w", err)
	}
	public, ok := key.Public().(interface{ Equal(crypto.PublicKey) bool })
	if !ok {
		return nil, errors.New("ca.key: unsupported key type")
	}
	for _, cert := range certs {
		if !public.Equal(cert.PublicKey) {
			continue
		}
		if !cert.IsCA || cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0 {
			return nil, errors.New("ca.crt: the certificate of ca.key may not sign certificates")
		}
		return &CA{cert: cert, key: key, bundle: bytes.Clone(certPEM)}, nil
	}
	return nil, errors.New("ca.crt holds no certificate of ca.key")
}

// Bundle returns the certificates a part must trust, in PEM.
func (ca *CA) Bundle() []byte { return bytes.Clone(ca.bundle) }

// Fingerprint identifies the CA certificate that signs.
func (ca *CA) Fingerprint() string { return fingerprint(ca.cert) }

// CertPEM returns the certificate that signs, without any other the parts
// trust beside it.
func (ca *CA) CertPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})
}

// Generation identifies the CA that signs together with what the parts trust.
// It changes with every step of a CA replacement.
func (ca *CA) Generation() string {
	sum := sha256.Sum256(append(bytes.Clone(ca.cert.Raw), ca.bundle...))
	return hex.EncodeToString(sum[:])
}

// NotAfter is the end of the CA's validity.
func (ca *CA) NotAfter() time.Time { return ca.cert.NotAfter }

func fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// Request describes the certificate of one part.
type Request struct {
	Identity Identity
	// DNSNames are the names callers dial. A part that only calls has none.
	DNSNames []string
	// Serves and Calls say on which side of a connection the part presents it.
	Serves, Calls bool
	Lifetime      time.Duration
}

func (r Request) usages() []x509.ExtKeyUsage {
	var usages []x509.ExtKeyUsage
	if r.Serves {
		usages = append(usages, x509.ExtKeyUsageServerAuth)
	}
	if r.Calls {
		usages = append(usages, x509.ExtKeyUsageClientAuth)
	}
	return usages
}

func (r Request) validate() error {
	if err := r.Identity.Validate(); err != nil {
		return err
	}
	switch {
	case !r.Serves && !r.Calls:
		return fmt.Errorf("%s neither serves nor calls", r.Identity)
	case r.Serves && len(r.DNSNames) == 0:
		return fmt.Errorf("%s serves without a DNS name", r.Identity)
	case r.Lifetime <= 0:
		return fmt.Errorf("%s has no lifetime", r.Identity)
	}
	return nil
}

// Issue signs a certificate with a new key. It never outlives the CA.
func (ca *CA) Issue(r Request, now time.Time) (Material, error) {
	if err := r.validate(); err != nil {
		return Material{}, err
	}
	if !now.Before(ca.cert.NotAfter) {
		return Material{}, fmt.Errorf("the CA expired on %s", ca.cert.NotAfter.UTC().Format(time.DateOnly))
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Material{}, fmt.Errorf("generate key: %w", err)
	}
	notAfter := now.Add(r.Lifetime)
	if notAfter.After(ca.cert.NotAfter) {
		notAfter = ca.cert.NotAfter
	}
	template := &x509.Certificate{
		// The name is for people who read the certificate. No part checks it.
		Subject:               pkix.Name{CommonName: commonName(r.Identity)},
		NotBefore:             now.Add(-clockTolerance),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           r.usages(),
		BasicConstraintsValid: true,
		DNSNames:              r.DNSNames,
		URIs:                  []*url.URL{r.Identity.URI()},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, key.Public(), ca.key)
	if err != nil {
		return Material{}, fmt.Errorf("sign certificate of %s: %w", r.Identity, err)
	}
	keyPEM, err := encodeKey(key)
	if err != nil {
		return Material{}, err
	}
	return Material{
		Cert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		Key:  keyPEM,
		CA:   ca.Bundle(),
	}, nil
}

// commonName is at most 64 characters, the limit of the field.
func commonName(id Identity) string {
	name := "gameplane-" + string(id.Role)
	if id.Server != "" {
		name = id.Server + "-" + string(id.Role)
	}
	return name[:min(len(name), 64)]
}

// Reason says why Current refused a certificate, or is empty.
type Reason string

// The reasons a certificate must be issued again.
const (
	ReasonUnusable     Reason = "unusable"      // missing, unreadable, or not the pair of its key
	ReasonOtherCA      Reason = "other-ca"      // not signed by this CA, or another trust bundle
	ReasonOtherRequest Reason = "other-request" // another name, DNS name or use
	ReasonExpiring     Reason = "expiring"
	ReasonTooLong      Reason = "too-long" // valid for longer than asked now
)

// Current reports whether m still answers the request, and why not. A
// certificate that already ends with the CA is not renewed again and again:
// a new one could not last longer.
func (ca *CA) Current(m Material, r Request, renewBefore time.Duration, now time.Time) (Reason, bool) {
	leaf, reason := ca.fresh(m, r.Lifetime, renewBefore, now)
	if leaf == nil {
		return reason, false
	}
	id, err := IdentityOf(leaf)
	if err != nil || id != r.Identity || !slices.Equal(leaf.DNSNames, r.DNSNames) || !slices.Equal(leaf.ExtKeyUsage, r.usages()) {
		return ReasonOtherRequest, false
	}
	return "", true
}

// Fresh reports whether m is of this CA, trusts what the CA says, does not
// end soon and is not valid for longer than lifetime, whatever part it is for.
func (ca *CA) Fresh(m Material, lifetime, renewBefore time.Duration, now time.Time) bool {
	leaf, _ := ca.fresh(m, lifetime, renewBefore, now)
	return leaf != nil
}

// fresh returns the certificate in m, or nil and why it needs a new one.
func (ca *CA) fresh(m Material, lifetime, renewBefore time.Duration, now time.Time) (*x509.Certificate, Reason) {
	pair, err := tls.X509KeyPair(m.Cert, m.Key)
	if err != nil {
		return nil, ReasonUnusable
	}
	leaf := pair.Leaf
	if leaf.CheckSignatureFrom(ca.cert) != nil || !bytes.Equal(m.CA, ca.bundle) {
		return nil, ReasonOtherCA
	}
	if !now.Before(leaf.NotAfter) || leaf.NotAfter.Sub(now) < renewBefore && leaf.NotAfter.Before(ca.cert.NotAfter) {
		return nil, ReasonExpiring
	}
	if leaf.NotAfter.Sub(now) > lifetime+lifetimeTolerance {
		return nil, ReasonTooLong
	}
	return leaf, ""
}

// NotAfter returns the end of validity of the first certificate in PEM.
func NotAfter(certPEM []byte) (time.Time, error) {
	certs, err := ParseCertificates(certPEM)
	if err != nil {
		return time.Time{}, err
	}
	return certs[0].NotAfter, nil
}

// ParseCertificates reads every certificate of a PEM file. One that cannot be
// read fails the whole file, so a damaged bundle never loses trust silently.
func ParseCertificates(data []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse certificate: %w", err)
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, errors.New("no certificate found")
	}
	return certs, nil
}

func encodeKey(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("encode key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// parseKey accepts the formats a supplied CA comes in: PKCS#8, PKCS#1 (RSA,
// what Helm writes) and SEC 1 (EC).
func parseKey(data []byte) (crypto.Signer, error) {
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("no private key found")
		}
		switch block.Type {
		case "PRIVATE KEY":
			key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse key: %w", err)
			}
			signer, ok := key.(crypto.Signer)
			if !ok {
				return nil, errors.New("the key cannot sign")
			}
			return signer, nil
		case "RSA PRIVATE KEY":
			key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse key: %w", err)
			}
			return key, nil
		case "EC PRIVATE KEY":
			key, err := x509.ParseECPrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse key: %w", err)
			}
			return key, nil
		}
	}
}

// FingerprintOf returns the fingerprint of the first certificate in PEM, in
// the form CA.Fingerprint has.
func FingerprintOf(certPEM []byte) (string, error) {
	certs, err := ParseCertificates(certPEM)
	if err != nil {
		return "", err
	}
	return fingerprint(certs[0]), nil
}
