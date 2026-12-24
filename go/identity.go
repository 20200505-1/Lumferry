// SPDX-License-Identifier: GPL-3.0-only
//
// Ported from nekodrop-huaweishare/src/identity.rs (GPL-3.0-only).
package main

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Identity struct {
	private *rsa.PrivateKey
	public  []byte // SubjectPublicKeyInfo DER
}

func hmacSHA256(key, data []byte) [32]byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	var out [32]byte
	copy(out[:], m.Sum(nil))
	return out
}

// keyHash: the first 16 bytes of the public key are the HMAC key for the whole.
func keyHash(public []byte) [32]byte {
	n := len(public)
	if n > 16 {
		n = 16
	}
	return hmacSHA256(public[:n], public)
}

func newIdentity(priv *rsa.PrivateKey) (*Identity, error) {
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		return nil, err
	}
	return &Identity{private: priv, public: der}, nil
}

func generateIdentity() (*Identity, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	return newIdentity(priv)
}

func defaultIdentityPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "hwshare", "huawei", "identity.pem")
}

func loadIdentity(path string) (*Identity, error) {
	if path == "" {
		path = defaultIdentityPath()
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		made, err := generateIdentity()
		if err != nil {
			return nil, err
		}
		if err := made.save(path); err == nil {
			return made, nil
		}
		// Another process may have created it first; fall through to load it.
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > 8192 {
		return nil, bad("the identity key is too large")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, bad("unreadable identity key")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, bad("unreadable identity key")
	}
	priv, ok := key.(*rsa.PrivateKey)
	if !ok || priv.N.BitLen() != 2048 {
		return nil, bad("the identity key must be RSA-2048")
	}
	return newIdentity(priv)
}

func (id *Identity) save(path string) error {
	der, err := x509.MarshalPKCS8PrivateKey(id.private)
	if err != nil {
		return err
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp-" + hex.EncodeToString(randomBytes(6))
	if err := os.WriteFile(tmp, pemBytes, 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	// O_EXCL semantics: link fails if another process created the file first.
	if err := os.Link(tmp, path); err != nil {
		if _, statErr := os.Stat(path); statErr == nil {
			return nil
		}
		return err
	}
	return nil
}

func (id *Identity) deviceHash() [16]byte {
	h := keyHash(id.public)
	var out [16]byte
	copy(out[:], hexUpper(h[:8]))
	return out
}

func (id *Identity) udid() string {
	h := keyHash(id.public)
	return string(hexUpper(h[:6]))
}

// senderID is the same six bytes as little-endian words: what a sender opens with.
func (id *Identity) senderID() string {
	h := keyHash(id.public)
	out := make([]byte, 0, 12)
	for i := 0; i < 6; i += 2 {
		out = append(out, fmt.Sprintf("%02X%02X", h[i+1], h[i])...)
	}
	return string(out)
}

// nodeID is the stable 64-digit MetaNode ID.
func (id *Identity) nodeID() string {
	text := append([]byte("anDrop META_NODE_ID\x00"), id.public...)
	h := hmacSHA256(id.public[:16], text)
	return string(hexUpper(h[:]))
}

func hexUpper(b []byte) []byte {
	return []byte(strings.ToUpper(hex.EncodeToString(b)))
}

func (id *Identity) decrypt(data []byte, sha1 bool) ([]byte, error) {
	mfg := crypto.SHA256
	if sha1 {
		mfg = crypto.SHA1
	}
	out, err := id.private.Decrypt(rand.Reader, data, &rsa.OAEPOptions{Hash: crypto.SHA256, MGFHash: mfg})
	if err != nil {
		return nil, bad("the RSA message does not open")
	}
	return out, nil
}

func peerKey(der []byte) (*rsa.PublicKey, error) {
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, bad("unsupported peer key")
	}
	pub, ok := key.(*rsa.PublicKey)
	if !ok || pub.N.BitLen() != 2048 {
		return nil, bad("unsupported peer key")
	}
	return pub, nil
}

// encryptOAEP always hashes with SHA-256; the negotiated version selects the MGF.
func encryptOAEP(pub *rsa.PublicKey, data []byte, sha1 bool) ([]byte, error) {
	mfg := crypto.SHA256
	if sha1 {
		mfg = crypto.SHA1
	}
	return rsa.EncryptOAEPWithOptions(rand.Reader, pub, data, &rsa.OAEPOptions{Hash: crypto.SHA256, MGFHash: mfg})
}
