package remote

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/zalando/go-keyring"
)

const (
	serverName = "ct0x.internal"
	keyService = "ct0x.host"
)

var errKey = errors.New("无法使用系统安全存储中的主机密钥，请检查钥匙串并重试")

type authority struct {
	root   *x509.Certificate
	key    ed25519.PrivateKey
	server tls.Certificate
}

func digest(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func hostIdentity(der []byte) (*authority, error) {
	if len(der) == 0 {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, errKey
		}
		now := time.Now()
		root := &x509.Certificate{
			Subject:   pkix.Name{CommonName: "ct0x " + rand.Text()},
			NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(20, 0, 0),
			IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign,
		}
		der, err = x509.CreateCertificate(rand.Reader, root, root, pub, key)
		if err != nil || keyring.Set(keyService, digest(der), base64.StdEncoding.EncodeToString(key.Seed())) != nil {
			return nil, errKey
		}
	}
	root, err := x509.ParseCertificate(der)
	if err != nil || !root.IsCA || root.CheckSignatureFrom(root) != nil || time.Now().After(root.NotAfter) {
		return nil, errKey
	}
	secret, err := keyring.Get(keyService, digest(der))
	if err != nil {
		return nil, errKey
	}
	seed, err := base64.StdEncoding.DecodeString(secret)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errKey
	}
	ca := &authority{root: root, key: ed25519.NewKeyFromSeed(seed)}
	if !ca.key.Public().(ed25519.PublicKey).Equal(root.PublicKey) {
		return nil, errKey
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, errKey
	}
	leaf, err := ca.issue(pub, x509.ExtKeyUsageServerAuth)
	if err != nil {
		return nil, errKey
	}
	ca.server = tls.Certificate{Certificate: [][]byte{leaf}, PrivateKey: key}
	return ca, nil
}

func (ca *authority) issue(pub ed25519.PublicKey, usage x509.ExtKeyUsage) ([]byte, error) {
	now := time.Now()
	leaf := &x509.Certificate{
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(5, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
	if leaf.NotAfter.After(ca.root.NotAfter) {
		leaf.NotAfter = ca.root.NotAfter
	}
	if usage == x509.ExtKeyUsageServerAuth {
		leaf.DNSNames = []string{serverName}
	} else if bytes.Equal(pub, ca.key.Public().(ed25519.PublicKey)) {
		return nil, errKey
	}
	return x509.CreateCertificate(rand.Reader, leaf, ca.root, pub, ca.key)
}
