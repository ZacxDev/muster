package oidc

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// KeySize is the length of the master key NewSealer takes: the connector
// store's key (MUSTER_CONNECTOR_ENCRYPTION_KEY), which the refresh-token key
// is derived from.
const KeySize = 32

// ErrDecrypt: a stored refresh token does not open with the configured key
// and its row's binding (another key, or a ciphertext moved to another row).
var ErrDecrypt = errors.New("oidc: the stored refresh token could not be decrypted with the configured key")

// sealInfo is the HKDF label and the domain separator from every other store
// derived from the same master key (internal/credentials, internal/pages): a
// ciphertext sealed by one never opens in another.
const sealInfo = "muster-oidc-refresh-v1"

// Sealer encrypts the provider refresh tokens muster keeps for the daily role
// re-check: AES-256-GCM under a key derived (HKDF-SHA256) from the master
// key, a random nonce prepended, and the row's user, issuer and subject bound
// in as associated data — internal/credentials' construction.
//
// 🔴 THE BINDING IS THE ROW. A token copied onto another user's identity row
// (a bad UPDATE, a restore into the wrong place) does not open (ErrDecrypt),
// so it can never be used to re-check, and so keep enabled, someone else.
type Sealer struct{ aead cipher.AEAD }

// NewSealer derives the sealer's key from master.
func NewSealer(master []byte) (*Sealer, error) {
	if len(master) != KeySize {
		return nil, fmt.Errorf("oidc: encryption key must be %d bytes, got %d", KeySize, len(master))
	}
	key, err := hkdf.Key(sha256.New, master, nil, sealInfo, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

func sealAAD(user int64, issuer, subject string) []byte {
	out := []byte(sealInfo)
	out = binary.BigEndian.AppendUint64(out, uint64(user))
	for _, s := range []string{issuer, subject} {
		out = binary.BigEndian.AppendUint32(out, uint32(len(s)))
		out = append(out, s...)
	}
	return out
}

// Seal encrypts token for the identity row (user, issuer, subject).
func (s *Sealer) Seal(user int64, issuer, subject, token string) ([]byte, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("oidc: nonce: %w", err)
	}
	return s.aead.Seal(nonce, nonce, []byte(token), sealAAD(user, issuer, subject)), nil
}

// Open decrypts a sealed token for the identity row (user, issuer, subject).
func (s *Sealer) Open(user int64, issuer, subject string, blob []byte) (string, error) {
	n := s.aead.NonceSize()
	if len(blob) < n+s.aead.Overhead() {
		return "", ErrDecrypt
	}
	pt, err := s.aead.Open(nil, blob[:n], blob[n:], sealAAD(user, issuer, subject))
	if err != nil {
		return "", ErrDecrypt
	}
	return string(pt), nil
}
