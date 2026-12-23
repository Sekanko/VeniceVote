package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

// sealer szyfruje AES-GCM. Etykieta wiąże szyfrogram z jego przeznaczeniem.
type sealer struct{ aead cipher.AEAD }

func newSealer(key []byte) (sealer, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return sealer{}, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return sealer{aead}, err
}

func (s sealer) seal(label string, plain []byte) []byte {
	return s.aead.Seal(nil, nil, plain, []byte(label))
}

func (s sealer) open(label string, sealed []byte) ([]byte, error) {
	if len(sealed) < s.aead.Overhead() {
		return nil, errors.New("za krótki szyfrogram")
	}
	return s.aead.Open(nil, nil, sealed, []byte(label))
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // od Go 1.24 nie zwraca błędu
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
