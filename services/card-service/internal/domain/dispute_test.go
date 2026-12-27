package domain

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testClearedAuth(now time.Time) Authorization {
	return Authorization{
		ID:        uuid.New(),
		CardID:    uuid.New(),
		AccountID: uuid.New(),
		Status:    Cleared,
		Cleared:   100_00,
		CreatedAt: now.Add(-24 * time.Hour),
		Purchase:  Purchase{MerchantName: "LOJA TESTE", Function: Debit},
	}
}

func TestDisputeRepresentmentStateMachineAndSoD(t *testing.T) {
	now := time.Now().UTC()
	a := testClearedAuth(now)
	d, err := NewDispute(a, DisputeNotReceived, 50_00, "nao chegou", false, now)
	if err != nil {
		t.Fatalf("NewDispute: %v", err)
	}
	if err := d.SubmitRepresentment("analyst-2", "comprovante", now); err == nil {
		t.Fatal("expected representment on OPEN dispute to fail")
	}
	if err := d.Decide("analyst-1", true, "aceito", now); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if d.CaseStage != StageChargebackDecided {
		t.Fatalf("CaseStage = %q, want CHARGEBACK_DECIDED", d.CaseStage)
	}
	if err := d.StartArbitration("analyst-2", "escalar", now); err == nil {
		t.Fatal("expected arbitration before representment to fail")
	}
	if err := d.SubmitRepresentment("analyst-2", "nota fiscal enviada", now); err != nil {
		t.Fatalf("SubmitRepresentment: %v", err)
	}
	if d.CaseStage != StageRepresentment {
		t.Fatalf("CaseStage = %q, want REPRESENTMENT", d.CaseStage)
	}
	if err := d.StartArbitration("analyst-5", "lojista contestou", now); err != nil {
		t.Fatalf("StartArbitration: %v", err)
	}
	if d.CaseStage != StageArbitration {
		t.Fatalf("CaseStage = %q, want ARBITRATION", d.CaseStage)
	}

	// Segregation of duties: initial decision analyst and representment analyst cannot decide arbitration.
	for _, forbidden := range []string{"analyst-1", "analyst-2", "analyst-5"} {
		err := d.DecideArbitration(forbidden, false, "decisao", now)
		r, ok := AsRefused(err)
		if !ok || r.Reason != "SEGREGATION_OF_DUTIES" {
			t.Fatalf("SoD for %s: got %v", forbidden, err)
		}
	}

	if err := d.DecideArbitration("analyst-3", false, "bandeira decidiu a favor do lojista", now); err != nil {
		t.Fatalf("DecideArbitration: %v", err)
	}
	if d.CaseStage != StageFinal || d.FinalOutcome != OutcomeLost || d.Status != DisputeWon {
		t.Fatalf("final state = (%q, %q, %q)", d.CaseStage, d.FinalOutcome, d.Status)
	}
	if err := d.DecideArbitration("analyst-4", true, "reentrada", now); err == nil {
		t.Fatal("expected terminal re-entry to fail")
	}
}

func TestValidateAndBuildEvidence(t *testing.T) {
	now := time.Now().UTC()
	disputeID, accountID := uuid.New(), uuid.New()
	pdf := append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte("a"), 64)...)
	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46, 0x49, 0x46}

	built, err := ValidateAndBuildEvidence(disputeID, accountID, "analyst-2", []DisputeEvidenceInput{
		{Filename: "../../evil/receipt.pdf", MimeType: "application/pdf", Content: pdf},
		{Filename: "photo.png", Content: png},
		{Filename: "scan.jpg", MimeType: "image/jpeg", Content: jpg},
	}, 0, 0, now)
	if err != nil {
		t.Fatalf("ValidateAndBuildEvidence: %v", err)
	}
	if len(built) != 3 || built[0].Filename != "receipt.pdf" || built[1].MimeType != "image/png" || built[0].SHA256 == "" {
		t.Fatalf("unexpected built evidence: %+v", built)
	}

	// Reject HTML/SVG.
	if _, err := ValidateAndBuildEvidence(disputeID, accountID, "analyst-2", []DisputeEvidenceInput{
		{Filename: "xss.html", Content: []byte("<html><script>alert(1)</script></html>")},
	}, 0, 0, now); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for HTML, got %v", err)
	}

	// Reject MIME mismatch.
	if _, err := ValidateAndBuildEvidence(disputeID, accountID, "analyst-2", []DisputeEvidenceInput{
		{Filename: "fake.pdf", MimeType: "application/pdf", Content: png},
	}, 0, 0, now); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for MIME mismatch, got %v", err)
	}

	// Reject > 1 MiB per file.
	oversize := append([]byte("%PDF-1.4\n"), make([]byte, MaxEvidenceBytesPerFile)...)
	if _, err := ValidateAndBuildEvidence(disputeID, accountID, "analyst-2", []DisputeEvidenceInput{
		{Filename: "big.pdf", Content: oversize},
	}, 0, 0, now); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for >1MiB, got %v", err)
	}

	// Reject cumulative > 5 files.
	if _, err := ValidateAndBuildEvidence(disputeID, accountID, "analyst-2", []DisputeEvidenceInput{
		{Filename: "extra.pdf", Content: pdf},
	}, 5, 500, now); err == nil {
		t.Fatal("expected >5 files to be refused")
	}
}
