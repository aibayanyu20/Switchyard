package relay

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// SecretKeyFile is the name of the credential encryption key in the data dir.
const SecretKeyFile = "relay-secret.key"

// Credentials are SSH login secrets. They are write-only in the API and
// travel only over SSH auth / session stdin (never argv, never logs).
type Credentials struct {
	Password     string `json:"password,omitempty"`
	PrivateKey   string `json:"privateKey,omitempty"`
	Passphrase   string `json:"passphrase,omitempty"`
	SudoPassword string `json:"sudoPassword,omitempty"`
}

// Secrets lists the non-empty secret values (for redaction).
func (c Credentials) Secrets() []string {
	var out []string
	for _, s := range []string{c.Password, c.PrivateKey, c.Passphrase, c.SudoPassword} {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// IsZero reports whether no field is set.
func (c Credentials) IsZero() bool { return c == Credentials{} }

// Sealer encrypts stored SSH credentials with AES-256-GCM.
type Sealer struct {
	aead cipher.AEAD
}

// NewSealer loads or creates <dataDir>/relay-secret.key (32 random bytes,
// mode 0600). With dataDir "" it uses a random in-memory key.
func NewSealer(dataDir string) (*Sealer, error) {
	key := make([]byte, 32)
	if dataDir == "" {
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		return newSealer(key)
	}
	path := filepath.Join(dataDir, SecretKeyFile)
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(b) != 32 {
			return nil, fmt.Errorf("%s: want 32 bytes, got %d", path, len(b))
		}
		return newSealer(b)
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return NewSealer(dataDir)
		}
		return nil, err
	}
	if _, err := f.Write(key); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return newSealer(key)
}

func newSealer(key []byte) (*Sealer, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

// Seal encrypts c (JSON) as nonce||ciphertext.
func (s *Sealer) Seal(c Credentials) ([]byte, error) {
	pt, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(nonce, nonce, pt, []byte("switchyard-relay-credentials")), nil
}

// Open decrypts a Seal blob.
func (s *Sealer) Open(b []byte) (Credentials, error) {
	var c Credentials
	n := s.aead.NonceSize()
	if len(b) < n {
		return c, errors.New("保存的凭据已损坏")
	}
	pt, err := s.aead.Open(nil, b[:n], b[n:], []byte("switchyard-relay-credentials"))
	if err != nil {
		return c, errors.New("无法解密保存的凭据（密钥文件已更换？请重新输入）")
	}
	err = json.Unmarshal(pt, &c)
	return c, err
}

// SealBytes encrypts b with the given associated data (v0.10: subscriber
// tokens and credentials, external subscription URLs).
func (s *Sealer) SealBytes(aad string, b []byte) ([]byte, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(nonce, nonce, b, []byte(aad)), nil
}

// OpenBytes decrypts a SealBytes blob.
func (s *Sealer) OpenBytes(aad string, b []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(b) < n {
		return nil, errors.New("加密数据已损坏")
	}
	pt, err := s.aead.Open(nil, b[:n], b[n:], []byte(aad))
	if err != nil {
		return nil, errors.New("无法解密（密钥文件已更换？）")
	}
	return pt, nil
}
