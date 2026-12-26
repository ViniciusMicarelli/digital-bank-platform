package secretbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestCustomerEnvelopeFieldsAndVersion(t *testing.T) {
	e, err := NewEnvelope(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	wrapped, key, err := e.Generate("customer-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := e.Unwrap("customer-a", 1, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"document", "phone", "address"} {
		pt := []byte("synthetic fixture " + field)
		enc := key.Seal(field, pt)
		got, err := loaded.Open(field, enc)
		if err != nil || !bytes.Equal(got, pt) {
			t.Fatal("field round trip failed")
		}
		if bytes.Contains(enc, pt) {
			t.Fatal("plaintext in ciphertext")
		}
		if _, err := loaded.Open("different", enc); !errors.Is(err, ErrDecrypt) {
			t.Fatal("field binding failed")
		}
		wrappedNext, next, err := e.Generate("customer-a", 2)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(wrapped, wrappedNext) {
			t.Fatal("rotation reused wrapped key")
		}
		if _, err := next.Open(field, enc); !errors.Is(err, ErrDecrypt) {
			t.Fatal("fresh data key reused old field")
		}
	}
	for _, tc := range []struct {
		owner   string
		version int64
		wrapped []byte
	}{{"customer-b", 1, wrapped}, {"customer-a", 2, wrapped}, {"customer-a", 1, []byte("invalid")}} {
		if _, err := e.Unwrap(tc.owner, tc.version, tc.wrapped); !errors.Is(err, ErrDecrypt) {
			t.Fatal("context binding failed")
		}
	}
	other, _ := NewEnvelope(bytes.Repeat([]byte{4}, 32))
	if _, err := other.Unwrap("customer-a", 1, wrapped); !errors.Is(err, ErrDecrypt) {
		t.Fatal("wrong KEK accepted")
	}
	if _, _, err := e.Generate("", 1); err == nil {
		t.Fatal("empty owner accepted")
	}
	if _, _, err := e.Generate("a", 0); err == nil {
		t.Fatal("invalid version accepted")
	}
	// Format, structured logs and JSON expose no key or owner fields.
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("fixture", "envelope", e, "key", key)
	for _, v := range []any{e, key} {
		formatted := fmt.Sprintf("%v %+v %#v", v, v, v)
		if strings.Contains(formatted, "customer-a") || !strings.Contains(formatted, "redacted") {
			t.Fatal("unsafe key formatting")
		}
		raw, err := json.Marshal(v)
		if err != nil || string(raw) != "{}" {
			t.Fatal("key was serialized")
		}
	}
	if strings.Contains(buf.String(), "customer-a") || !strings.Contains(buf.String(), "redacted") {
		t.Fatal("unsafe key logging")
	}
}
