package youdubot

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedYouduCAs(t *testing.T) {
	t.Parallel()

	assert.NotNil(t, youduRoots())
	assert.NotNil(t, defaultRoots())
}

func TestVerifyIPHostRequiresYouduCAWithoutIPSAN(t *testing.T) {
	t.Parallel()

	youduCA, youduKey := newCA(t, "Youdu Test CA")
	publicCA, publicKey := newCA(t, "Public Test CA")
	youdu, public := x509.NewCertPool(), x509.NewCertPool()
	youdu.AddCert(youduCA)
	public.AddCert(publicCA)
	public.AddCert(youduCA)
	verify := verifyIPHost("10.0.0.8", public, youdu)

	for _, tc := range []struct {
		name string
		leaf *x509.Certificate
		ok   bool
	}{
		{"Youdu leaf without IP SAN", newLeaf(t, youduCA, youduKey, nil), true},
		{"public leaf without IP SAN", newLeaf(t, publicCA, publicKey, nil), false},
		{"public leaf with matching IP SAN", newLeaf(t, publicCA, publicKey, net.ParseIP("10.0.0.8")), true},
	} {
		err := verify(tls.ConnectionState{PeerCertificates: []*x509.Certificate{tc.leaf}})
		if tc.ok {
			assert.NoError(t, err, tc.name)
		} else {
			assert.Error(t, err, tc.name)
		}
	}
	assert.Error(t, verify(tls.ConnectionState{}))
}

func TestClientTLSConfig(t *testing.T) {
	t.Parallel()

	ip := clientTLSConfig(nil, "10.0.0.8")
	assert.True(t, ip.InsecureSkipVerify)
	assert.NotNil(t, ip.VerifyConnection)

	dns := clientTLSConfig(nil, "youdu.example.com")
	assert.False(t, dns.InsecureSkipVerify)
	assert.Same(t, defaultRoots(), dns.RootCAs)

	serverName := clientTLSConfig(&tls.Config{ServerName: "youdu.internal"}, "10.0.0.8")
	assert.Equal(t, "youdu.internal", serverName.ServerName)
	assert.False(t, serverName.InsecureSkipVerify)
	assert.Nil(t, serverName.VerifyConnection)
	assert.Same(t, defaultRoots(), serverName.RootCAs)

	custom := &tls.Config{RootCAs: x509.NewCertPool()}
	got := clientTLSConfig(custom, "10.0.0.8")
	assert.NotSame(t, custom, got)
	assert.False(t, got.InsecureSkipVerify, "standard verification applies when RootCAs is set")
}

func newCA(t *testing.T, name string) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert, key
}

func newLeaf(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, ip net.IP) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "youdu.internal"},
		DNSNames:     []string{"youdu.internal"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}
