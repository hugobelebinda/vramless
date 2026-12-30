package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"time"
)

// certificate wraps this computer's key in the certificate that TLS asks for.
// Nothing in it counts but the key: the other side compares that, and no
// authority signs anything.
func certificate(key ed25519.PrivateKey) (tls.Certificate, error) {
	t := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "vramless"},
		NotBefore:    time.Unix(0, 0),
		NotAfter:     time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC), // it has no end (RFC 5280, 4.1.2.5)
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("this computer's certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// peerKey is the key the other side has just proved to hold.
func peerKey(cs tls.ConnectionState) ([]byte, error) {
	if len(cs.PeerCertificates) == 0 {
		return nil, errors.New("the other computer showed no key")
	}
	if _, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey); !ok {
		return nil, errors.New("the other computer's key is of a kind that Vramless doesn't use")
	}
	return cs.PeerCertificates[0].RawSubjectPublicKeyInfo, nil
}

func hostTLS(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		// Every key is let through to ServeHTTP, which knows the paired ones: an
		// unknown one can do nothing there but pair.
		ClientAuth:             tls.RequireAnyClientCert,
		SessionTicketsDisabled: true, // each connection shows its key
		NextProtos:             []string{"http/1.1"},
	}
}

// errOtherKey says that another computer answers at the host's address.
var errOtherKey = errors.New("another computer answers at that address")

// guestTLS accepts the host with this key alone. Without one, which is only
// while pairing, any: the proofs then say who it is.
func guestTLS(cert tls.Certificate, host string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{cert},
		InsecureSkipVerify: true, //nolint:gosec // G402: no authority knows these keys; VerifyConnection compares the key itself
		NextProtos:         []string{"http/1.1"},
		VerifyConnection: func(cs tls.ConnectionState) error {
			key, err := peerKey(cs)
			if err != nil {
				return err
			}
			if host != "" && subtle.ConstantTimeCompare([]byte(publicKey(key)), []byte(host)) != 1 {
				return errOtherKey
			}
			return nil
		},
	}
}
