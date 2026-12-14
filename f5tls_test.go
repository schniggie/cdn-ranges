package cdn_ranges

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"math/big"
	"testing"
	"time"
)

func TestF5CertFingerprintsAndChain(t *testing.T) {
	ov, cross, err := f5CACerts()
	if err != nil {
		t.Fatal(err)
	}

	ovFP := sha256.Sum256(ov.Raw)
	crossFP := sha256.Sum256(cross.Raw)
	if got := hex.EncodeToString(ovFP[:]); got != "8eb2f17d668941c39a7fca0cee127ae0ebaf444610631cca3cd19eab46c5824a" {
		t.Fatalf("OV R40 fingerprint %s", got)
	}
	if got := hex.EncodeToString(crossFP[:]); got != "92f351bf3d54164dfa8dd8f9e1139d3150349786485d2b9eecd00e2971c1e6c5" {
		t.Fatalf("R46 cross fingerprint %s", got)
	}

	// The cross certificate carries Root R46's key, which signed the intermediate.
	if err := ov.CheckSignatureFrom(cross); err != nil {
		t.Fatal(err)
	}

	roots, err := x509.SystemCertPool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cross.Verify(x509.VerifyOptions{
		Roots:     roots,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestF5TLSConfigVerifies(t *testing.T) {
	if _, err := f5HTTPClient(); err != nil {
		t.Fatal(err)
	}
	cfg := f5ClientTLSConfig
	if cfg == nil || cfg.InsecureSkipVerify || cfg.RootCAs == nil || cfg.VerifyConnection == nil {
		t.Fatal("F5 TLS config must verify the certificate, not skip verification")
	}
	if err := cfg.VerifyConnection(tls.ConnectionState{}); err == nil {
		t.Fatal("accepted a handshake with no certificates")
	}
}

func TestVerifyF5RejectsUntrustedLeaf(t *testing.T) {
	if _, err := f5HTTPClient(); err != nil {
		t.Fatal(err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: f5DocsHost},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{f5DocsHost},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyF5Peer([]*x509.Certificate{cert}, f5DocsHost); err == nil {
		t.Fatal("accepted a self-signed certificate for docs.f5.com")
	}
	if err := verifyF5Peer([]*x509.Certificate{cert}, "example.com"); err == nil {
		t.Fatal("accepted a certificate for a different host")
	}
}

func TestHttpGetF5RejectsOtherHosts(t *testing.T) {
	_, err := HttpGetF5(context.Background(), "https://example.com/ips")
	if err == nil {
		t.Fatal("expected error")
	}
}
