package youdubot

import (
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"errors"
	"net"
	"sync"
)

// CAs that issue certificates for private Youdu deployments: Youdu CA V2, and Root CA RSA V3 with its intermediate CA.
//
//go:embed internal/certs/youdu-ca.pem
var youduCAPEM []byte

var youduRoots = sync.OnceValue(func() *x509.CertPool {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(youduCAPEM) {
		panic("youdubot: embedded Youdu CA bundle is invalid")
	}
	return pool
})

var defaultRoots = sync.OnceValue(func() *x509.CertPool {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	pool.AppendCertsFromPEM(youduCAPEM)
	return pool
})

func clientTLSConfig(base *tls.Config, host string) *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if base != nil {
		cfg = base.Clone()
	}
	if cfg.RootCAs != nil {
		return cfg
	}
	cfg.RootCAs = defaultRoots()
	if net.ParseIP(host) == nil || cfg.ServerName != "" || cfg.InsecureSkipVerify || cfg.VerifyConnection != nil {
		return cfg
	}
	// Skip the built-in verification and verify in VerifyConnection instead; see verifyIPHost.
	cfg.InsecureSkipVerify = true
	cfg.VerifyConnection = verifyIPHost(host, cfg.RootCAs, youduRoots())
	return cfg
}

// verifyIPHost first verifies the chain and IP SAN as usual. Private Youdu deployments are often reached by IP
// with certificates that lack an IP SAN. In that case only chains to a Youdu CA are accepted,
// so a certificate from an arbitrary public CA cannot use this to bypass the host name check.
func verifyIPHost(host string, roots, youdu *x509.CertPool) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("youdubot: server presented no certificate")
		}
		leaf := cs.PeerCertificates[0]
		intermediates := x509.NewCertPool()
		for _, cert := range cs.PeerCertificates[1:] {
			intermediates.AddCert(cert)
		}
		_, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: intermediates})
		if err == nil {
			return nil
		}
		if _, youduErr := leaf.Verify(x509.VerifyOptions{Roots: youdu, Intermediates: intermediates}); youduErr == nil {
			return nil
		}
		return err
	}
}
