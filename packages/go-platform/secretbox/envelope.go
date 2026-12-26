package secretbox

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
)

// Envelope wraps independent customer data keys with an established AES-GCM
// Box. The caller persists only wrapped bytes and version, never clear keys.
type Envelope struct{ wrap *Box }

// DataKey exposes field operations, not key material. Owner, version and field
// are authenticated to prevent ciphertext reuse in a different storage context.
type DataKey struct {
	box     *Box
	owner   string
	version int64
}

func (Envelope) String() string         { return "[redacted envelope]" }
func (e Envelope) GoString() string     { return e.String() }
func (e Envelope) LogValue() slog.Value { return slog.StringValue(e.String()) }
func (DataKey) String() string          { return "[redacted data key]" }
func (k DataKey) GoString() string      { return k.String() }
func (k DataKey) LogValue() slog.Value  { return slog.StringValue(k.String()) }

func NewEnvelope(kek []byte) (*Envelope, error) {
	b, err := New(kek)
	if err != nil {
		return nil, err
	}
	return &Envelope{wrap: b}, nil
}

func envelopeAAD(owner string, version int64, field string) []byte {
	// JSON string-array encoding is unambiguous even when IDs contain delimiters.
	b, _ := json.Marshal([]string{"customer-envelope-v1", owner, strconv.FormatInt(version, 10), field})
	return b
}

func (e *Envelope) Generate(owner string, version int64) (wrapped []byte, key *DataKey, err error) {
	if owner == "" || version < 1 {
		return nil, nil, errors.New("secretbox: invalid key context")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, nil, errors.New("secretbox: key generation failed")
	}
	defer clear(raw)
	b, err := New(raw)
	if err != nil {
		return nil, nil, err
	}
	return e.wrap.Seal(raw, envelopeAAD(owner, version, "key")), &DataKey{box: b, owner: owner, version: version}, nil
}

func (e *Envelope) Unwrap(owner string, version int64, wrapped []byte) (*DataKey, error) {
	if owner == "" || version < 1 {
		return nil, ErrDecrypt
	}
	raw, err := e.wrap.Open(wrapped, envelopeAAD(owner, version, "key"))
	if err != nil {
		return nil, ErrDecrypt
	}
	defer clear(raw)
	b, err := New(raw)
	if err != nil {
		return nil, ErrDecrypt
	}
	return &DataKey{box: b, owner: owner, version: version}, nil
}

func (k *DataKey) Seal(field string, plaintext []byte) []byte {
	return k.box.Seal(plaintext, envelopeAAD(k.owner, k.version, "field:"+field))
}
func (k *DataKey) Open(field string, sealed []byte) ([]byte, error) {
	return k.box.Open(sealed, envelopeAAD(k.owner, k.version, "field:"+field))
}
