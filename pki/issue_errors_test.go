package pki

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"
)

func pemBlock(kind string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})
}

func TestIssueRefusesAnExpiredCA(t *testing.T) {
	ca := newCA(t)
	_, err := ca.Issue(apiRequest(), ca.NotAfter().Add(time.Second))
	if err == nil || !strings.Contains(err.Error(), "the CA expired on") {
		t.Fatalf("err = %v, want one that names the end of the CA", err)
	}
}

func TestParseCertificatesSkipsOtherBlocksAndRefusesDamage(t *testing.T) {
	bundle := newCA(t).Bundle()
	if certs, err := ParseCertificates(append(pemBlock("PARAMETERS", []byte("x")), bundle...)); err != nil || len(certs) != 1 {
		t.Fatalf("got %d certificates, %v; want the one after the other block", len(certs), err)
	}
	damaged := append(bytes.Clone(bundle), pemBlock("CERTIFICATE", []byte("not a certificate"))...)
	if _, err := ParseCertificates(damaged); err == nil {
		t.Error("a bundle with a damaged certificate was accepted")
	}
	if _, err := NotAfter(nil); err == nil {
		t.Error("an empty file has no end of validity")
	}
}

func TestParseKeyFormats(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := parseKey(append(pemBlock("EC PARAMETERS", []byte("x")), pemBlock("EC PRIVATE KEY", der)...))
	if err != nil || !key.PublicKey.Equal(signer.Public()) {
		t.Fatalf("SEC 1 key: %v", err)
	}
	for _, kind := range []string{"PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY"} {
		if _, err := parseKey(pemBlock(kind, []byte("damaged"))); err == nil {
			t.Errorf("a damaged %s was accepted", kind)
		}
	}
	exchange, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if der, err = x509.MarshalPKCS8PrivateKey(exchange); err != nil {
		t.Fatal(err)
	}
	if _, err := parseKey(pemBlock("PRIVATE KEY", der)); err == nil {
		t.Error("a key that cannot sign was accepted")
	}
}
