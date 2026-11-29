package relay

// Key and certificate material for self-hosted servers (v0.9). Everything
// is generated with crypto/rand and the stdlib only.

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"switchyard/internal/model"
)

const (
	// CertDNSName is the DNS SAN of every self-signed server certificate;
	// clients pinning by SPKI send it as SNI.
	CertDNSName = "switchyard.local"
	// MainCertValidity / NaiveCertValidity: Cronet (naive) refuses
	// certificates valid for more than ~200 days, even pinned ones.
	MainCertValidity  = 10 * 365 * 24 * time.Hour
	NaiveCertValidity = 180 * 24 * time.Hour
	// NaiveRenewBefore: deploy re-issues the naive cert below this.
	NaiveRenewBefore = 30 * 24 * time.Hour
	// NaiveWarnBefore: the health loop warns below this.
	NaiveWarnBefore = 14 * 24 * time.Hour
)

func randBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("relay: crypto/rand: " + err.Error())
	}
	return b
}

// NewUUID returns a random (v4) UUID.
func NewUUID() string {
	b := randBytes(16)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// NewPassword returns 24 random bytes as unpadded base64url (32 chars).
func NewPassword() string { return base64.RawURLEncoding.EncodeToString(randBytes(24)) }

// SS2022KeyLen is the PSK length of a shadowsocks-2022 method (0 = classic).
func SS2022KeyLen(method string) int {
	switch method {
	case "2022-blake3-aes-128-gcm":
		return 16
	case "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
		return 32
	}
	return 0
}

// NewSS2022Key returns a key for method: std base64 of 16/32 random bytes
// for 2022 methods, a random password for classic AEAD methods.
func NewSS2022Key(method string) string {
	if n := SS2022KeyLen(method); n > 0 {
		return base64.StdEncoding.EncodeToString(randBytes(n))
	}
	return NewPassword()
}

// NewRealityKeypair returns an X25519 key pair as RawURL base64 (43 chars).
func NewRealityKeypair() (priv, pub string, err error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(k.Bytes()), base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// RealityPublicKey derives the public key of a RawURL private key.
func RealityPublicKey(priv string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(priv)
	if err != nil {
		return "", err
	}
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// NewShortID returns 8 random bytes as 16 hex chars.
func NewShortID() string { return hex.EncodeToString(randBytes(8)) }

// certSANs is the SAN list of a server cert for host / dial address.
func certSANs(r model.Relay) []string {
	sans := []string{CertDNSName}
	for _, h := range []string{r.DialAddress(), r.Host} {
		if h != "" && !slices.Contains(sans, strings.ToLower(h)) {
			sans = append(sans, strings.ToLower(h))
		}
	}
	return sans
}

// NewServerCert issues a self-signed ECDSA P-256 leaf certificate for the
// given SANs (IPs become IP SANs) valid for validity. Ed25519 is not used:
// the hysteria2 client parrots Chrome and rejects it.
func NewServerCert(sans []string, validity time.Duration, now time.Time) (*model.ServerCert, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return certForKey(k, sans, validity, now)
}

func certForKey(k *ecdsa.PrivateKey, sans []string, validity time.Duration, now time.Time) (*model.ServerCert, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	t := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: CertDNSName},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(validity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, s := range sans {
		if ip := net.ParseIP(s); ip != nil {
			t.IPAddresses = append(t.IPAddresses, ip)
		} else {
			t.DNSNames = append(t.DNSNames, s)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &k.PublicKey, k)
	if err != nil {
		return nil, err
	}
	kd, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(pub)
	return &model.ServerCert{
		CertPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		KeyPEM:   string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd})),
		SPKI:     base64.StdEncoding.EncodeToString(sum[:]),
		NotAfter: t.NotAfter.UTC(),
		SANs:     slices.Clone(sans),
	}, nil
}

// renewCert re-issues c with the same key (the SPKI pin stays valid).
func renewCert(c *model.ServerCert, sans []string, validity time.Duration, now time.Time) (*model.ServerCert, error) {
	blk, _ := pem.Decode([]byte(c.KeyPEM))
	if blk == nil {
		return NewServerCert(sans, validity, now)
	}
	key, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return NewServerCert(sans, validity, now)
	}
	ek, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return NewServerCert(sans, validity, now)
	}
	return certForKey(ek, sans, validity, now)
}

// CertDERSHA256 returns the hex sha256 of a PEM certificate's DER (the
// "pinSHA256" of some hysteria2 share links).
func CertDERSHA256(certPEM string) string {
	blk, _ := pem.Decode([]byte(certPEM))
	if blk == nil {
		return ""
	}
	sum := sha256.Sum256(blk.Bytes)
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------------------
// ServerSecrets lifecycle
// ---------------------------------------------------------------------------

// ErrSecretsLost: the stored secrets cannot be opened (key file replaced).
var ErrSecretsLost = errors.New("secrets_lost")

func secretsAAD(id int64) []byte {
	return []byte("switchyard-server-inbounds:" + strconv.FormatInt(id, 10))
}

// SealSecrets encrypts sec for server id.
func (s *Sealer) SealSecrets(id int64, sec model.ServerSecrets) ([]byte, error) {
	pt, err := json.Marshal(sec)
	if err != nil {
		return nil, err
	}
	nonce := randBytes(s.aead.NonceSize())
	return s.aead.Seal(nonce, nonce, pt, secretsAAD(id)), nil
}

// OpenSecrets decrypts a SealSecrets blob (nil/empty blob → empty secrets).
func (s *Sealer) OpenSecrets(id int64, b []byte) (model.ServerSecrets, error) {
	sec := model.ServerSecrets{Inbounds: map[string]model.InboundSecret{}}
	if len(b) == 0 {
		return sec, nil
	}
	n := s.aead.NonceSize()
	if len(b) < n {
		return sec, ErrSecretsLost
	}
	pt, err := s.aead.Open(nil, b[:n], b[n:], secretsAAD(id))
	if err != nil {
		return sec, ErrSecretsLost
	}
	if err := json.Unmarshal(pt, &sec); err != nil {
		return sec, ErrSecretsLost
	}
	if sec.Inbounds == nil {
		sec.Inbounds = map[string]model.InboundSecret{}
	}
	return sec, nil
}

// SecretValues lists every secret value of sec (for redaction).
func SecretValues(sec model.ServerSecrets) []string {
	var out []string
	add := func(xs ...string) {
		for _, x := range xs {
			if x != "" {
				out = append(out, x)
			}
		}
	}
	for _, s := range sec.Inbounds {
		add(s.UUID, s.Password, s.ObfsPassword, s.RealityPrivate, s.ShortID, s.InnerKey)
	}
	for _, c := range []*model.ServerCert{sec.Cert, sec.NaiveCert} {
		if c != nil {
			add(c.KeyPEM)
			// PEM bodies are long; redact each base64 line of the key too.
			for _, l := range strings.Split(c.KeyPEM, "\n") {
				if len(l) > 16 && !strings.HasPrefix(l, "-----") {
					add(l)
				}
			}
		}
	}
	return out
}

// needsTLSCert reports whether spec uses our self-signed main certificate.
func needsTLSCert(sp model.InboundSpec) bool {
	if sp.Protocol == "naive" {
		return false
	}
	if sp.TLSMode == "acme" {
		return false
	}
	switch sp.Protocol {
	case "trojan", "hysteria2", "hysteria", "tuic":
		return true
	case "anytls", "vless", "vmess", "http":
		return sp.Security == "tls"
	}
	return false
}

// EnsureMaterial fills sec with the material every inbound of r needs:
// existing keys are kept, missing ones generated; certificates are issued
// when needed and the naive cert renewed below NaiveRenewBefore or when its
// SANs no longer match. With prune, secrets of keys not in r.Inbounds are
// dropped. It reports whether sec changed.
func EnsureMaterial(r model.Relay, sec *model.ServerSecrets, now time.Time, prune bool) (bool, error) {
	changed := false
	if sec.Inbounds == nil {
		sec.Inbounds = map[string]model.InboundSecret{}
	}
	needCert, needNaive := false, false
	keys := map[string]bool{}
	for _, sp := range r.Inbounds {
		keys[sp.Key] = true
		cur, had := sec.Inbounds[sp.Key]
		next := cur
		switch sp.Protocol {
		case "vless", "vmess":
			if next.UUID == "" {
				next.UUID = NewUUID()
			}
		case "tuic":
			if next.UUID == "" {
				next.UUID = NewUUID()
			}
			if next.Password == "" {
				next.Password = NewPassword()
			}
		case "shadowsocks":
			if next.Password == "" || !validSSKey(sp.Method, next.Password) {
				next.Password = NewSS2022Key(sp.Method)
			}
		case "snell":
			if next.Password == "" {
				next.Password = NewPassword() // 24 random bytes → 32 chars (12–255 required)
			}
		case "shadowtls":
			if next.Password == "" {
				next.Password = NewPassword()
			}
			if next.InnerKey == "" {
				next.InnerKey = NewSS2022Key(model.RelaySS2022Method)
			}
		default: // trojan hysteria2 hysteria anytls naive socks http mixed
			if next.Password == "" {
				next.Password = NewPassword()
			}
		}
		if (sp.Protocol == "hysteria2" && sp.Obfs != "") || (sp.Protocol == "hysteria" && sp.Obfs != "") {
			if next.ObfsPassword == "" {
				next.ObfsPassword = NewPassword()
			}
		}
		if sp.Security == "reality" {
			if next.RealityPrivate == "" {
				priv, pub, err := NewRealityKeypair()
				if err != nil {
					return changed, err
				}
				next.RealityPrivate, next.RealityPublic = priv, pub
			}
			if next.ShortID == "" {
				next.ShortID = NewShortID()
			}
		}
		if !had || next != cur {
			sec.Inbounds[sp.Key] = next
			changed = true
		}
		if needsTLSCert(sp) {
			needCert = true
		}
		if sp.Protocol == "naive" {
			needNaive = true
		}
	}
	if prune {
		for k := range sec.Inbounds {
			if !keys[k] {
				delete(sec.Inbounds, k)
				changed = true
			}
		}
	}
	sans := certSANs(r)
	if needCert && sec.Cert == nil {
		c, err := NewServerCert(sans, MainCertValidity, now)
		if err != nil {
			return changed, err
		}
		sec.Cert, changed = c, true
	}
	if needNaive {
		nc := sec.NaiveCert
		if nc == nil || nc.NotAfter.Sub(now) < NaiveRenewBefore || !slices.Equal(nc.SANs, sans) {
			var c *model.ServerCert
			var err error
			if nc == nil {
				c, err = NewServerCert(sans, NaiveCertValidity, now)
			} else {
				c, err = renewCert(nc, sans, NaiveCertValidity, now)
			}
			if err != nil {
				return changed, err
			}
			sec.NaiveCert, changed = c, true
		}
	} else if prune && sec.NaiveCert != nil {
		sec.NaiveCert, changed = nil, true
	}
	return changed, nil
}

func validSSKey(method, key string) bool {
	n := SS2022KeyLen(method)
	if n == 0 {
		return key != ""
	}
	b, err := base64.StdEncoding.DecodeString(key)
	return err == nil && len(b) == n
}

// MissingSecrets returns the inbound keys of r without material (deploy
// fails with secrets_lost for them unless regenerated).
func MissingSecrets(r model.Relay, sec model.ServerSecrets) []string {
	var out []string
	for _, sp := range r.Inbounds {
		if _, ok := sec.Inbounds[sp.Key]; !ok {
			out = append(out, sp.Key)
		}
	}
	return out
}

func fmtPorts(set []PortL4) string {
	var parts []string
	for _, p := range set {
		switch {
		case p.TCP && p.UDP:
			parts = append(parts, fmt.Sprintf("TCP/UDP %d", p.Port))
		case p.TCP:
			parts = append(parts, fmt.Sprintf("TCP %d", p.Port))
		case p.UDP:
			parts = append(parts, fmt.Sprintf("UDP %d", p.Port))
		}
	}
	return strings.Join(parts, "、")
}
