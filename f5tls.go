package cdn_ranges

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// docs.f5.com serves only its leaf certificate. The issuer is Sectigo Public
// Server Authentication CA OV R40, which is itself signed by Sectigo Public
// Server Authentication Root R46. Browsers complete that chain by fetching
// the AIA URL; Go's verifier does not, so a normal handshake fails with
// "certificate signed by unknown authority".
//
// The two PEM files are the missing intermediate and the USERTrust
// cross-sign of Root R46 (same key as the root, signed by USERTrust RSA,
// which is in the system trust store even where Root R46 is not yet).
// The handshake trust store contains the system roots plus that one
// intermediate, so the default verifier can build a chain when the server
// omits it. VerifyConnection then checks the chain again against the system
// roots only, with the intermediate supplied as an intermediate rather than
// as a trust anchor, and still checks the hostname.
//
//	OV R40 SHA-256: 8E:B2:F1:7D:66:89:41:C3:9A:7F:CA:0C:EE:12:7A:E0:EB:AF:44:46:10:63:1C:CA:3C:D1:9E:AB:46:C5:82:4A
//	R46 cross SHA-256: 92:F3:51:BF:3D:54:16:4D:FA:8D:D8:F9:E1:13:9D:31:50:34:97:86:48:5D:2B:9E:EC:D0:0E:29:71:C1:E6:C5
//
//go:embed certs/sectigo_ov_r40.pem
var sectigoOVR40PEM []byte

//go:embed certs/sectigo_r46_usertrust.pem
var sectigoR46CrossPEM []byte

const f5DocsHost = "docs.f5.com"

var (
	f5TLSOnce         sync.Once
	f5TLSClient       *http.Client
	f5TLSInitErr      error
	f5OVIntermediate  *x509.Certificate
	f5R46Cross        *x509.Certificate
	f5SystemRoots     *x509.CertPool
	f5HandshakeRoots  *x509.CertPool
	f5ClientTLSConfig *tls.Config
)

// HttpGetF5 fetches a docs.f5.com URL with the Sectigo intermediates above
// supplied locally. Other hosts are rejected so this client cannot mask a
// broken chain anywhere else.
func HttpGetF5(ctx context.Context, rawURL string) ([]byte, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid F5 URL: %w", err)
	}
	if parsed.Hostname() != f5DocsHost {
		return nil, fmt.Errorf("refusing F5 fetch for host %q", parsed.Hostname())
	}

	client, err := f5HTTPClient()
	if err != nil {
		return nil, err
	}
	return httpGet(ctx, rawURL, client)
}

func f5HTTPClient() (*http.Client, error) {
	f5TLSOnce.Do(func() {
		ov, cross, err := f5CACerts()
		if err != nil {
			f5TLSInitErr = err
			return
		}
		strict, err := x509.SystemCertPool()
		if err != nil {
			f5TLSInitErr = fmt.Errorf("system certificate pool: %w", err)
			return
		}
		handshake, err := x509.SystemCertPool()
		if err != nil {
			f5TLSInitErr = fmt.Errorf("system certificate pool: %w", err)
			return
		}
		if strict == nil || handshake == nil {
			f5TLSInitErr = errors.New("system certificate pool is empty")
			return
		}
		// The extra intermediate lets the default verifier build
		// leaf -> OV R40 when the server does not send it. The strict
		// pool stays limited to the system roots.
		handshake.AddCert(ov)
		f5OVIntermediate = ov
		f5R46Cross = cross
		f5SystemRoots = strict
		f5HandshakeRoots = handshake
		f5ClientTLSConfig = f5TLSConfig()

		f5TLSClient = &http.Client{
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 20,
				TLSClientConfig:     f5ClientTLSConfig,
			},
			Timeout: 30 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if req.URL.Hostname() != f5DocsHost {
					return fmt.Errorf("refusing redirect to %s", req.URL.Host)
				}
				if len(via) >= 5 {
					return errors.New("stopped after 5 redirects")
				}
				return nil
			},
		}
	})
	if f5TLSInitErr != nil {
		return nil, f5TLSInitErr
	}
	return f5TLSClient, nil
}

func f5TLSConfig() *tls.Config {
	return &tls.Config{
		RootCAs: f5HandshakeRoots,
		// Default verification treats OV R40 as a trust anchor so the
		// handshake can proceed. This callback requires a chain that ends
		// at a system root instead.
		VerifyConnection: func(cs tls.ConnectionState) error {
			return verifyF5Peer(cs.PeerCertificates, cs.ServerName)
		},
	}
}

func f5CACerts() (*x509.Certificate, *x509.Certificate, error) {
	ov, err := parsePEMCert(sectigoOVR40PEM)
	if err != nil {
		return nil, nil, fmt.Errorf("Sectigo OV R40: %w", err)
	}
	if ov.Subject.CommonName != "Sectigo Public Server Authentication CA OV R40" {
		return nil, nil, fmt.Errorf("unexpected OV intermediate %q", ov.Subject.CommonName)
	}
	cross, err := parsePEMCert(sectigoR46CrossPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("Sectigo R46 cross certificate: %w", err)
	}
	if cross.Subject.CommonName != "Sectigo Public Server Authentication Root R46" {
		return nil, nil, fmt.Errorf("unexpected R46 cross certificate %q", cross.Subject.CommonName)
	}
	return ov, cross, nil
}

func parsePEMCert(pemBytes []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("no PEM certificate")
	}
	return x509.ParseCertificate(block.Bytes)
}

// verifyF5Peer checks that the peer certificate chains to the system trust
// store once the missing Sectigo certificates are supplied, and that it is
// valid for docs.f5.com. The OV intermediate alone is enough where Root R46
// is already a trust anchor. The USERTrust cross-sign covers stores that
// trust USERTrust RSA but do not yet ship Root R46.
func verifyF5Peer(certs []*x509.Certificate, serverName string) error {
	if serverName != f5DocsHost {
		return fmt.Errorf("refusing to verify %q with the F5 certificate pool", serverName)
	}
	if len(certs) == 0 {
		return errors.New("no peer certificates")
	}
	if f5OVIntermediate == nil || f5SystemRoots == nil {
		if _, err := f5HTTPClient(); err != nil {
			return err
		}
	}

	direct := verifyF5Chain(certs, serverName, []*x509.Certificate{f5OVIntermediate})
	if direct == nil {
		return nil
	}
	crossed := verifyF5Chain(certs, serverName, []*x509.Certificate{f5OVIntermediate, f5R46Cross})
	if crossed == nil {
		return nil
	}
	return fmt.Errorf("certificate verification failed: %w", direct)
}

func verifyF5Chain(certs []*x509.Certificate, serverName string, extra []*x509.Certificate) error {
	pool := x509.NewCertPool()
	for _, c := range extra {
		if c != nil {
			pool.AddCert(c)
		}
	}
	for _, c := range certs[1:] {
		pool.AddCert(c)
	}
	_, err := certs[0].Verify(x509.VerifyOptions{
		DNSName:       serverName,
		Roots:         f5SystemRoots,
		Intermediates: pool,
	})
	return err
}
