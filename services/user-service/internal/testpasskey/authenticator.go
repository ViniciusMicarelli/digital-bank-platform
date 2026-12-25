// Package testpasskey implements a local virtual authenticator for protocol tests.
// Keys are generated per test; it performs no network or platform authenticator I/O.
package testpasskey

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

type Authenticator struct {
	ID                []byte
	Public            ed25519.PublicKey
	private           ed25519.PrivateKey
	Actor, RP, Origin string
}

func New(t testing.TB, actor string) *Authenticator {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	if _, err = rand.Read(id); err != nil {
		t.Fatal(err)
	}
	return &Authenticator{ID: id, Public: pub, private: priv, Actor: actor, RP: "localhost", Origin: "http://localhost:8081"}
}
func enc(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
func marshal(t testing.TB, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func (a *Authenticator) client(t testing.TB, options []byte, kind string) []byte {
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(options, &o); err != nil {
		t.Fatal(err)
	}
	if o.PublicKey.Challenge == "" {
		t.Fatal("missing challenge")
	}
	return marshal(t, map[string]any{"type": kind, "challenge": o.PublicKey.Challenge, "origin": a.Origin, "crossOrigin": false})
}
func (a *Authenticator) authData(flags byte, count uint32) []byte {
	rp := sha256.Sum256([]byte(a.RP))
	b := append(rp[:], flags)
	b = binary.BigEndian.AppendUint32(b, count)
	return b
}
func (a *Authenticator) Registration(t testing.TB, options []byte) []byte {
	t.Helper()
	key, err := cbor.Marshal(map[int]any{1: 1, 3: -8, -1: 6, -2: []byte(a.Public)})
	if err != nil {
		t.Fatal(err)
	}
	data := a.authData(0x45, 0)
	data = append(data, make([]byte, 16)...)
	data = binary.BigEndian.AppendUint16(data, uint16(len(a.ID)))
	data = append(data, a.ID...)
	data = append(data, key...)
	att, err := cbor.Marshal(map[string]any{"fmt": "none", "authData": data, "attStmt": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	return marshal(t, map[string]any{"id": enc(a.ID), "rawId": enc(a.ID), "type": "public-key", "response": map[string]any{"clientDataJSON": enc(a.client(t, options, "webauthn.create")), "attestationObject": enc(att), "transports": []string{"internal"}}})
}
func (a *Authenticator) Assertion(t testing.TB, options []byte, count uint32, flags byte) []byte {
	t.Helper()
	client := a.client(t, options, "webauthn.get")
	data := a.authData(flags, count)
	hash := sha256.Sum256(client)
	signed := append(append([]byte{}, data...), hash[:]...)
	return marshal(t, map[string]any{"id": enc(a.ID), "rawId": enc(a.ID), "type": "public-key", "response": map[string]any{"clientDataJSON": enc(client), "authenticatorData": enc(data), "signature": enc(ed25519.Sign(a.private, signed)), "userHandle": enc([]byte(a.Actor))}})
}
