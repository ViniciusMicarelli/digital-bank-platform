package application

import (
	"testing"

	"github.com/google/uuid"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
)

func TestQRPaymentHashRequestIdentity(t *testing.T) {
	from := uuid.New()
	amount := money.MustParse("12.50", money.BRL)
	original := qrPaymentHash(from, "payload", nil, "")
	if original != qrPaymentHash(from, " \npayload\t", nil, "") {
		t.Fatal("copy/paste whitespace must be ignored")
	}
	for _, other := range []string{
		qrPaymentHash(uuid.New(), "payload", nil, ""),
		qrPaymentHash(from, "another payload", nil, ""),
		qrPaymentHash(from, "payload", &amount, ""),
		qrPaymentHash(from, "payload", nil, "description"),
	} {
		if original == other {
			t.Fatal("different request identities matched")
		}
	}
}
