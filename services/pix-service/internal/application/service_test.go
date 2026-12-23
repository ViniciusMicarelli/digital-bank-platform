package application_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-common/money"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/outbox"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/pgtest"
	pgstore "github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/adapters/postgres"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/adapters/qrfetch"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/adapters/simulator"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/domain"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/internal/ports"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/pix-service/migrations"
)

type fakeAccounts struct{ holders map[uuid.UUID]ports.Holder }

func (f *fakeAccounts) Holder(_ context.Context, id uuid.UUID) (ports.Holder, error) {
	h, ok := f.holders[id]
	if !ok {
		return ports.Holder{}, domain.ErrNotFound
	}
	return h, nil
}

// fakeTxs simulates transaction-service with in-memory balances.
type fakeTxs struct {
	mu           sync.Mutex
	balance      map[uuid.UUID]int64
	txs          map[string]ports.TxResult // by idempotency key
	byID         map[uuid.UUID]string
	completeErr  error
	lastMetadata map[string]string
	blocks       map[uuid.UUID]medBlock // MED blocks waiting for Complete/Compensate
	// strict makes the fake behave like a ledger that refuses a second settlement of
	// a hold that is already settled (the answer a real racing pair would get),
	// and counts the settlements that reached it.
	strict               bool
	completes, compensat int
}

type medBlock struct {
	from, to uuid.UUID
	amount   int64
}

func newTxs() *fakeTxs {
	return &fakeTxs{balance: map[uuid.UUID]int64{}, txs: map[string]ports.TxResult{}, byID: map[uuid.UUID]string{}}
}

func (f *fakeTxs) record(key string, r ports.TxResult) ports.TxResult {
	f.txs[key], f.byID[r.ID] = r, key
	return r
}

func (f *fakeTxs) Transfer(_ context.Context, key string, from, to uuid.UUID, amount money.Money, _ string, md map[string]string) (ports.TxResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastMetadata = md
	if r, ok := f.txs[key]; ok {
		return r, nil
	}
	if f.balance[from] < amount.Minor() {
		return f.record(key, ports.TxResult{ID: uuid.New(), Status: "FAILED", FailureReason: "INSUFFICIENT_FUNDS"}), nil
	}
	f.balance[from] -= amount.Minor()
	f.balance[to] += amount.Minor()
	return f.record(key, ports.TxResult{ID: uuid.New(), Status: "COMPLETED"}), nil
}

func (f *fakeTxs) ReserveOutgoing(_ context.Context, key string, from uuid.UUID, amount money.Money, _ string, _ map[string]string) (ports.TxResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.txs[key]; ok {
		return r, nil
	}
	if f.balance[from] < amount.Minor() {
		return f.record(key, ports.TxResult{ID: uuid.New(), Status: "FAILED", FailureReason: "INSUFFICIENT_FUNDS"}), nil
	}
	f.balance[from] -= amount.Minor()
	return f.record(key, ports.TxResult{ID: uuid.New(), Status: "RESERVED"}), nil
}

func (f *fakeTxs) setStatus(id uuid.UUID, st string) ports.TxResult {
	key := f.byID[id]
	r := f.txs[key]
	r.Status = st
	f.txs[key] = r
	return r
}

// BlockForMED mimics the ledger's hold-up-to: it takes what is available.
func (f *fakeTxs) BlockForMED(_ context.Context, key string, from, to uuid.UUID, amount money.Money, _ string, _ map[string]string) (ports.TxResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.txs[key]; ok {
		return r, nil
	}
	held := min(amount.Minor(), max(f.balance[from], 0))
	if held == 0 {
		return f.record(key, ports.TxResult{ID: uuid.New(), Status: "FAILED", FailureReason: "NOTHING_TO_HOLD"}), nil
	}
	f.balance[from] -= held
	r := f.record(key, ports.TxResult{ID: uuid.New(), Status: "RESERVED", Amount: brl2(held)})
	if f.blocks == nil {
		f.blocks = map[uuid.UUID]medBlock{}
	}
	f.blocks[r.ID] = medBlock{from: from, to: to, amount: held}
	return r, nil
}

func (f *fakeTxs) Complete(_ context.Context, id uuid.UUID) (ports.TxResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.completeErr != nil {
		return ports.TxResult{}, f.completeErr
	}
	if f.strict && f.txs[f.byID[id]].Status != "RESERVED" {
		return ports.TxResult{}, status.Error(codes.FailedPrecondition, "hold already settled")
	}
	f.completes++
	if b, ok := f.blocks[id]; ok {
		if f.txs[f.byID[id]].Status == "RESERVED" {
			f.balance[b.to] += b.amount
		}
	}
	return f.setStatus(id, "COMPLETED"), nil
}

func (f *fakeTxs) Compensate(_ context.Context, id uuid.UUID, reason string) (ports.TxResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.strict && f.txs[f.byID[id]].Status != "RESERVED" {
		return ports.TxResult{}, status.Error(codes.FailedPrecondition, "hold already settled")
	}
	f.compensat++
	if b, ok := f.blocks[id]; ok && f.txs[f.byID[id]].Status == "RESERVED" {
		f.balance[b.from] += b.amount
	}
	r := f.setStatus(id, "FAILED")
	r.FailureReason = reason
	return r, nil
}

func (f *fakeTxs) CreditIncoming(_ context.Context, key string, to uuid.UUID, amount money.Money, _ string, _ map[string]string) (ports.TxResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.txs[key]; ok {
		return r, nil
	}
	f.balance[to] += amount.Minor()
	return f.record(key, ports.TxResult{ID: uuid.New(), Status: "COMPLETED"}), nil
}

type env struct {
	accounts *fakeAccounts
	qrSigner application.QRSigner
	svc      *application.Service
	store    *pgstore.Store
	pool     *pgxpool.Pool
	txs      *fakeTxs
	ana      uuid.UUID
	bruno    uuid.UUID
	ctx      context.Context
}

func setup(t *testing.T) env {
	t.Helper()
	pool := pgtest.NewDB(t, migrations.FS, ".")
	ana, bruno := uuid.New(), uuid.New()
	accounts := &fakeAccounts{holders: map[uuid.UUID]ports.Holder{
		ana:   {Name: "Ana Silva", Document: "52998224725", Active: true, CustomerID: uuid.New()},
		bruno: {Name: "Bruno Lima", Document: "11144477735", Active: true},
	}}
	txs := newTxs()
	txs.balance[ana] = 100_00
	store := pgstore.NewStore(pool)
	svc := application.New(store, accounts, txs, simulator.NewDirectory(), simulator.NewSPI(),
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	return env{accounts: accounts, svc: svc, store: store, pool: pool, txs: txs, ana: ana, bruno: bruno, ctx: context.Background()}
}

func brl(s string) money.Money { return money.MustParse(s, money.BRL) }

func TestRegisterKeys(t *testing.T) {
	e := setup(t)
	if _, err := e.svc.RegisterKey(e.ctx, e.ana, domain.KeyCPF, "111.444.777-35"); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("someone else's CPF err = %v", err)
	}
	if _, err := e.svc.RegisterKey(e.ctx, e.ana, domain.KeyCPF, "529.982.247-25"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RegisterKey(e.ctx, e.ana, domain.KeyEmail, "ana@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "ANA@example.com"); !errors.Is(err, domain.ErrKeyTaken) {
		t.Fatalf("taken key err = %v", err)
	}
	for range 3 {
		if _, err := e.svc.RegisterKey(e.ctx, e.ana, domain.KeyEVP, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.RegisterKey(e.ctx, e.ana, domain.KeyEVP, ""); !errors.Is(err, domain.ErrTooManyKeys) {
		t.Fatalf("sixth key err = %v", err)
	}
	keys, _ := e.svc.Keys(e.ctx, e.ana)
	if len(keys) != 5 {
		t.Fatalf("keys = %d", len(keys))
	}
	if err := e.svc.DeleteKey(e.ctx, e.bruno, keys[0].ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deleting someone else's key err = %v", err)
	}
	if err := e.svc.DeleteKey(e.ctx, e.ana, keys[0].ID); err != nil {
		t.Fatal(err)
	}
}

func TestLookup(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	_, _, owner, account, err := e.svc.Lookup(e.ctx, "bruno@example.com")
	if err != nil || owner.Name != "Bruno Lima" || owner.DocumentMasked != "***.444.777-**" || account != e.bruno {
		t.Fatalf("local lookup = %+v %v %v", owner, account, err)
	}
	_, _, owner, account, err = e.svc.Lookup(e.ctx, "maria@outrobanco.com.br")
	if err != nil || owner.ISPB != "12345678" || account != uuid.Nil {
		t.Fatalf("external lookup = %+v %v", owner, err)
	}
	if _, _, _, _, err := e.svc.Lookup(e.ctx, "nobody@nowhere.com"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown key err = %v", err)
	}
}

func TestSendInternal(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyPhone, "+5521998765432")
	tr, err := e.svc.Send(e.ctx, "send-1", e.ana, "+55 21 99876-5432", brl("25"), "almoço")
	if err != nil || tr.Status != domain.StatusCompleted || !tr.Internal() {
		t.Fatalf("send = %+v, %v", tr, err)
	}
	if e.txs.balance[e.bruno] != 25_00 || e.txs.lastMetadata["end_to_end_id"] != tr.EndToEndID {
		t.Fatalf("bruno = %d metadata = %v", e.txs.balance[e.bruno], e.txs.lastMetadata)
	}
	again, err := e.svc.Send(e.ctx, "send-1", e.ana, "+5521998765432", brl("25"), "almoço")
	if err != nil || again.ID != tr.ID || e.txs.balance[e.bruno] != 25_00 {
		t.Fatalf("idempotent retry = %+v, %v", again, err)
	}
	poor, err := e.svc.Send(e.ctx, "send-2", e.ana, "+5521998765432", brl("1000"), "")
	if err != nil || poor.Status != domain.StatusRejected || poor.FailureReason != "INSUFFICIENT_FUNDS" {
		t.Fatalf("insufficient = %+v, %v", poor, err)
	}
}

func TestSendExternal(t *testing.T) {
	e := setup(t)
	tr, err := e.svc.Send(e.ctx, "ext-1", e.ana, "maria@outrobanco.com.br", brl("40"), "")
	if err != nil || tr.Status != domain.StatusCompleted || tr.Internal() || tr.Counterparty.Name != "Maria Oliveira" {
		t.Fatalf("external send = %+v, %v", tr, err)
	}
	refused, err := e.svc.Send(e.ctx, "ext-2", e.ana, "recusa@outrobanco.com.br", brl("10"), "")
	if err != nil || refused.Status != domain.StatusFailed || refused.FailureReason != "RECEIVER_BANK_REJECTED" {
		t.Fatalf("refused = %+v, %v", refused, err)
	}
}

func TestSendRecoversAfterOutage(t *testing.T) {
	e := setup(t)
	e.txs.completeErr = errors.New("transaction-service unavailable")
	tr, err := e.svc.Send(e.ctx, "ext-1", e.ana, "maria@outrobanco.com.br", brl("40"), "")
	if err == nil || tr.Status != domain.StatusSentToSPI {
		t.Fatalf("during outage: %+v, %v", tr, err)
	}
	e.txs.completeErr = nil
	if n := e.svc.RecoverOnce(e.ctx, 0); n != 1 {
		t.Fatalf("recovered %d", n)
	}
	got, _ := e.svc.Transfer(e.ctx, tr.ID)
	if got.Status != domain.StatusCompleted {
		t.Fatalf("after recovery: %+v", got)
	}
}

func TestReceive(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	e2e := domain.NewEndToEndID("12345678", time.Now())
	payer := domain.Party{Name: "Maria Oliveira", ISPB: "12345678", BankName: "Banco Exemplo"}
	tr, err := e.svc.Receive(e.ctx, e2e, "bruno@example.com", brl("15"), payer, "presente")
	if err != nil || tr.Status != domain.StatusCompleted || tr.Direction != domain.Incoming {
		t.Fatalf("receive = %+v, %v", tr, err)
	}
	again, err := e.svc.Receive(e.ctx, e2e, "bruno@example.com", brl("15"), payer, "presente")
	if err != nil || again.ID != tr.ID || e.txs.balance[e.bruno] != 15_00 {
		t.Fatalf("duplicate delivery credited twice: %d", e.txs.balance[e.bruno])
	}
	if _, err := e.svc.Receive(e.ctx, domain.NewEndToEndID("12345678", time.Now()), "ghost@example.com", brl("1"), payer, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown key err = %v", err)
	}
	if _, err := e.svc.Receive(e.ctx, "bad", "bruno@example.com", brl("1"), payer, ""); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("bad e2e err = %v", err)
	}
}

func TestAccountClosedRemovesKeys(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.ana, domain.KeyEmail, "ana@example.com")
	ev, _ := outbox.NewEvent(e.ctx, "account-service", "account.closed", map[string]string{"account_id": e.ana.String()})
	for range 2 { // redelivery is harmless
		if err := e.store.HandleAccountEvent(e.ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	keys, _ := e.svc.Keys(e.ctx, e.ana)
	if len(keys) != 0 {
		t.Fatalf("keys left: %d", len(keys))
	}
	other, _ := outbox.NewEvent(e.ctx, "account-service", "account.blocked", json.RawMessage(`{}`))
	if err := e.store.HandleAccountEvent(e.ctx, other); err != nil {
		t.Fatal(err)
	}
}

func TestQRCodeOneTimeCharge(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	amount := brl("42.50")
	q, payload, err := e.svc.CreateQRCode(e.ctx, e.bruno, "bruno@example.com", &amount, "Pedido 7", true, false, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.svc.DecodeQRCode(e.ctx, payload)
	if err != nil || d.Receiver.Name != "Bruno Lima" || d.Charge == nil || d.Charge.TxID != q.TxID || *d.Code.Amount != amount {
		t.Fatalf("decode = %+v, %v", d, err)
	}

	paid, err := e.svc.PayQRCode(e.ctx, "pay-1", e.ana, payload, nil, "")
	if err != nil || paid.Status != domain.StatusCompleted || paid.QRTxID != q.TxID || e.txs.balance[e.bruno] != 42_50 {
		t.Fatalf("pay = %+v, %v (bruno %d)", paid, err, e.txs.balance[e.bruno])
	}
	// A retry with the same key returns the same payment.
	if again, err := e.svc.PayQRCode(e.ctx, "pay-1", e.ana, payload, nil, ""); err != nil || again.ID != paid.ID {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	// Anyone else paying the same one-time code is refused before money moves.
	if _, err := e.svc.PayQRCode(e.ctx, "pay-2", e.ana, payload, nil, ""); !errors.Is(err, domain.ErrQRUnavailable) {
		t.Fatalf("second payment err = %v", err)
	}
	if e.txs.balance[e.bruno] != 42_50 {
		t.Fatal("a one-time code was paid twice")
	}

	other := brl("1.00")
	if _, err := e.svc.PayQRCode(e.ctx, "pay-3", e.ana, payload, &other, ""); err == nil {
		t.Fatal("paying a different amount than the code's must fail")
	}
}

func TestQRCodeClaimReleasedWhenPaymentFails(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	amount := brl("500")
	_, payload, _ := e.svc.CreateQRCode(e.ctx, e.bruno, "bruno@example.com", &amount, "", true, false, 0)

	poor, err := e.svc.PayQRCode(e.ctx, "p1", e.ana, payload, nil, "") // Ana has R$ 100
	if err != nil || poor.Status != domain.StatusRejected {
		t.Fatalf("payment without funds = %+v, %v", poor, err)
	}
	e.txs.balance[e.ana] = 1_000_00
	if ok, err := e.svc.PayQRCode(e.ctx, "p2", e.ana, payload, nil, ""); err != nil || ok.Status != domain.StatusCompleted {
		t.Fatalf("the failed payment must release the code: %+v, %v", ok, err)
	}
}

func TestQRCodeOpenAmountAndExpiry(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	_, payload, err := e.svc.CreateQRCode(e.ctx, e.bruno, "bruno@example.com", nil, "Doações", false, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PayQRCode(e.ctx, "d1", e.ana, payload, nil, ""); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("open amount without amount err = %v", err)
	}
	for i, v := range []string{"5", "7"} { // reusable: several payers
		m := brl(v)
		if tr, err := e.svc.PayQRCode(e.ctx, fmt.Sprint("d-", i), e.ana, payload, &m, ""); err != nil || tr.Status != domain.StatusCompleted {
			t.Fatalf("donation %d = %+v, %v", i, tr, err)
		}
	}

	if _, _, err := e.svc.CreateQRCode(e.ctx, e.ana, "bruno@example.com", nil, "", false, false, 0); !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("someone else's key err = %v", err)
	}
	_, expiring, _ := e.svc.CreateQRCode(e.ctx, e.bruno, "bruno@example.com", nil, "", false, false, time.Minute)
	e.svc.SetClock(func() time.Time { return time.Now().Add(2 * time.Minute) })
	if _, err := e.svc.DecodeQRCode(e.ctx, expiring); !errors.Is(err, domain.ErrQRUnavailable) {
		t.Fatalf("expired code err = %v", err)
	}
}

func receive(t *testing.T, e env, key string, amount string) domain.Transfer {
	t.Helper()
	tr, err := e.svc.Receive(e.ctx, domain.NewEndToEndID("12345678", time.Now()), key, brl(amount),
		domain.Party{Name: "Maria Oliveira", ISPB: "12345678", BankName: "Banco Exemplo"}, "")
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestRefunds(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	in := receive(t, e, "bruno@example.com", "100")

	r1, err := e.svc.Refund(e.ctx, "r1", e.bruno, in.ID, brl("30"), "valor errado")
	if err != nil || r1.Status != domain.StatusCompleted || r1.RefundOf != in.ID || r1.Counterparty.Name != "Maria Oliveira" {
		t.Fatalf("partial refund = %+v, %v", r1, err)
	}
	if again, err := e.svc.Refund(e.ctx, "r1", e.bruno, in.ID, brl("30"), "valor errado"); err != nil || again.ID != r1.ID {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	if _, err := e.svc.Refund(e.ctx, "r2", e.bruno, in.ID, brl("70.01"), ""); !errors.Is(err, domain.ErrRefundTooLarge) {
		t.Fatalf("over-refund err = %v", err)
	}
	if _, err := e.svc.Refund(e.ctx, "r3", e.ana, in.ID, brl("1"), ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("refunding someone else's Pix err = %v", err)
	}
	got, _ := e.svc.Transfer(e.ctx, in.ID)
	if got.Refunded != 30_00 {
		t.Fatalf("refunded = %d", got.Refunded)
	}

	// A refund that fails (no funds) gives its reservation back.
	e.txs.balance[e.bruno] = 0
	failed, err := e.svc.Refund(e.ctx, "r4", e.bruno, in.ID, brl("70"), "")
	if err != nil || failed.Status != domain.StatusRejected {
		t.Fatalf("refund without funds = %+v, %v", failed, err)
	}
	if got, _ := e.svc.Transfer(e.ctx, in.ID); got.Refunded != 30_00 {
		t.Fatalf("failed refund kept its reservation: %d", got.Refunded)
	}

	sent, _ := e.svc.Send(e.ctx, "out", e.ana, "maria@outrobanco.com.br", brl("1"), "")
	if _, err := e.svc.Refund(e.ctx, "r5", e.ana, sent.ID, brl("1"), ""); !errors.Is(err, domain.ErrNotRefundable) {
		t.Fatalf("refunding an outgoing Pix err = %v", err)
	}
}

func TestConcurrentRefundsNeverExceedTheAmount(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	in := receive(t, e, "bruno@example.com", "100")
	e.txs.balance[e.bruno] = 1_000_00

	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() { _, _ = e.svc.Refund(e.ctx, fmt.Sprint("c", i), e.bruno, in.ID, brl("30"), "") })
	}
	wg.Wait()
	got, _ := e.svc.Transfer(e.ctx, in.ID)
	var completed int64
	_ = e.pool.QueryRow(e.ctx, `SELECT COALESCE(SUM(amount), 0) FROM pix_transfers WHERE refund_of = $1 AND status = 'COMPLETED'`, in.ID).Scan(&completed)
	if completed != 90_00 || got.Refunded != 90_00 {
		t.Fatalf("refunded %d (completed %d) of 100, want 90 (three refunds of 30)", got.Refunded, completed)
	}
}

func TestSameBankPixCanBeRefunded(t *testing.T) {
	e := setup(t)
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	sent, err := e.svc.Send(e.ctx, "s1", e.ana, "bruno@example.com", brl("60"), "aluguel")
	if err != nil || sent.Status != domain.StatusCompleted {
		t.Fatalf("send = %+v, %v", sent, err)
	}

	// Bruno now has a record of what he received, from Ana.
	in, err := e.store.TransferByKey(e.ctx, "in-internal:"+sent.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	if in.Direction != domain.Incoming || in.AccountID != e.bruno || in.InternalAccountID != e.ana ||
		in.Counterparty.Name != "Ana Silva" || in.Counterparty.DocumentMasked != "***.982.247-**" || in.EndToEndID != sent.EndToEndID {
		t.Fatalf("incoming record = %+v", in)
	}

	refund, err := e.svc.Refund(e.ctx, "r1", e.bruno, in.ID, brl("25"), "pagou a mais")
	if err != nil || refund.Status != domain.StatusCompleted || !refund.Internal() || refund.InternalAccountID != e.ana {
		t.Fatalf("refund = %+v, %v", refund, err)
	}
	if e.txs.balance[e.ana] != 100_00-60_00+25_00 || e.txs.balance[e.bruno] != 35_00 {
		t.Fatalf("balances ana=%d bruno=%d", e.txs.balance[e.ana], e.txs.balance[e.bruno])
	}
	if e.txs.lastMetadata["refund_of"] != in.ID.String() {
		t.Fatalf("refund metadata = %v", e.txs.lastMetadata)
	}

	// The money Ana got back is recorded, but it cannot be refunded again.
	back, err := e.store.TransferByKey(e.ctx, "in-internal:"+refund.ID.String())
	if err != nil || back.AccountID != e.ana || back.RefundOf != in.ID {
		t.Fatalf("refund's incoming record = %+v, %v", back, err)
	}
	if _, err := e.svc.Refund(e.ctx, "r2", e.ana, back.ID, brl("1"), ""); !errors.Is(err, domain.ErrNotRefundable) {
		t.Fatalf("refunding a refund err = %v", err)
	}
	if _, err := e.svc.Refund(e.ctx, "r3", e.bruno, in.ID, brl("35.01"), ""); !errors.Is(err, domain.ErrRefundTooLarge) {
		t.Fatalf("over-refund err = %v", err)
	}
}

func day(s string) time.Time {
	t, _ := time.ParseInLocation("2006-01-02 15:04", s+" 10:00", domain.Location)
	return t
}

func TestScheduledAndRecurringPix(t *testing.T) {
	e := setup(t)
	e.svc.SetClock(func() time.Time { return day("2026-11-17") })
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")

	if _, err := e.svc.Schedule(e.ctx, "s1", e.ana, "bruno@example.com", brl("10"), "presente", day("2026-11-20"), domain.Once, 0); err != nil {
		t.Fatal(err)
	}
	rent, err := e.svc.Schedule(e.ctx, "s2", e.ana, "bruno@example.com", brl("30"), "aluguel", day("2026-11-30"), domain.Monthly, 3)
	if err != nil || rent.NextDate.Format("2006-01-02") != "2026-11-30" {
		t.Fatalf("recurring = %+v, %v", rent, err)
	}
	if again, _ := e.svc.Schedule(e.ctx, "s2", e.ana, "bruno@example.com", brl("30"), "aluguel", day("2026-11-30"), domain.Monthly, 3); again.ID != rent.ID {
		t.Fatal("schedule creation must be idempotent")
	}

	run := func(date string) int {
		n, err := e.svc.RunDueSchedules(e.ctx, day(date))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if run("2026-11-19") != 0 {
		t.Fatal("nothing is due before the date")
	}
	if run("2026-11-20") != 1 || run("2026-11-20") != 0 || e.txs.balance[e.bruno] != 10_00 {
		t.Fatalf("one-time Pix must run once (bruno %d)", e.txs.balance[e.bruno])
	}
	run("2026-11-30")
	run("2026-12-30")
	e.txs.balance[e.ana] = 0 // the third month has no funds
	run("2027-01-30")
	sc, runs, _ := e.svc.ScheduleRuns(e.ctx, e.ana, rent.ID)
	if sc.Status != domain.ScheduleCompleted || len(runs) != 3 || runs[2].Status != "REJECTED" || e.txs.balance[e.bruno] != 70_00 {
		t.Fatalf("recurring = %+v runs %+v (bruno %d)", sc, runs, e.txs.balance[e.bruno])
	}

	weekly, _ := e.svc.Schedule(e.ctx, "s3", e.ana, "bruno@example.com", brl("1"), "", day("2027-02-01"), domain.Weekly, 0)
	if _, err := e.svc.CancelSchedule(e.ctx, e.bruno, weekly.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal("only the owner cancels")
	}
	if _, err := e.svc.CancelSchedule(e.ctx, e.ana, weekly.ID); err != nil {
		t.Fatal(err)
	}
	if run("2027-02-01") != 0 {
		t.Fatal("a cancelled schedule must not run")
	}
}

func TestPixAutomatico(t *testing.T) {
	e := setup(t)
	e.svc.SetClock(func() time.Time { return day("2026-11-17") })
	_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "academia@example.com") // Bruno is the receiver (a gym)
	_, _ = e.svc.RegisterKey(e.ctx, e.ana, domain.KeyEmail, "ana@example.com")

	m, err := e.svc.RequestMandate(e.ctx, e.bruno, "academia@example.com", "ana@example.com", brl("120"), domain.Monthly, "Mensalidade academia")
	if err != nil || m.Status != domain.MandatePending || m.PayerAccount != e.ana {
		t.Fatalf("request = %+v, %v", m, err)
	}
	if _, err := e.svc.ChargeMandate(e.ctx, "c1", e.bruno, m.ID, brl("99"), day("2026-11-25")); !errors.Is(err, domain.ErrMandateNotActive) {
		t.Fatalf("charge before approval: %v", err)
	}
	if _, err := e.svc.DecideMandate(e.ctx, e.ana, m.ID, true); err != nil {
		t.Fatal(err)
	}
	c, err := e.svc.ChargeMandate(e.ctx, "c1", e.bruno, m.ID, brl("99"), day("2026-11-25"))
	if err != nil || c.AccountID != e.ana || c.MandateID != m.ID {
		t.Fatalf("charge = %+v, %v", c, err)
	}
	if again, err := e.svc.ChargeMandate(e.ctx, "c1", e.bruno, m.ID, brl("99"), day("2026-11-25")); err != nil || again.ID != c.ID {
		t.Fatalf("retried charge = %v", err)
	}
	if _, err := e.svc.ChargeMandate(e.ctx, "c2", e.bruno, m.ID, brl("10"), day("2026-11-28")); !errors.Is(err, domain.ErrChargeNotAllowed) {
		t.Fatalf("second charge in November: %v", err)
	}
	if _, _ = e.svc.RunDueSchedules(e.ctx, day("2026-11-25")); e.txs.balance[e.bruno] != 99_00 {
		t.Fatalf("charge not paid: bruno %d", e.txs.balance[e.bruno])
	}

	// December's charge is scheduled, then Ana revokes: it must not be paid.
	if _, err := e.svc.ChargeMandate(e.ctx, "c3", e.bruno, m.ID, brl("99"), day("2026-12-26")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.RevokeMandate(e.ctx, e.ana, m.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = e.svc.RunDueSchedules(e.ctx, day("2026-12-26"))
	if e.txs.balance[e.bruno] != 99_00 {
		t.Fatal("a revoked mandate was charged")
	}
}

// serveQR plays the receiver bank's public endpoints for dynamic QR codes.
func serveQR(t *testing.T, e env, forge bool) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pix/qr/v2/{txid}", func(w http.ResponseWriter, r *http.Request) {
		jws, err := e.svc.DynamicPayload(r.Context(), r.PathValue("txid"))
		if err != nil {
			http.Error(w, err.Error(), 404)
			return
		}
		if forge { // same kid, different key, different receiver and amount
			evil := application.NewQRSigner(bytes.Repeat([]byte{6}, 32), "")
			tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{"txid": "x", "status": "ATIVA",
				"chave": "maria@outrobanco.com.br", "valor": map[string]string{"original": "999.00"}})
			tok.Header["kid"] = e.qrSigner.Kid
			jws, _ = tok.SignedString(evil.Key)
		}
		_, _ = io.WriteString(w, jws)
	})
	mux.HandleFunc("GET /pix/qr/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": e.svc.QRJWKS()})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestDynamicQRCode(t *testing.T) {
	for _, forge := range []bool{false, true} {
		e := setup(t)
		e.qrSigner = application.NewQRSigner(bytes.Repeat([]byte{8}, 32), "")
		host := serveQR(t, e, forge)
		e.qrSigner.Location = host + "/pix/qr/v2"
		e.svc.SetQRSigner(e.qrSigner)
		e.svc.SetQRFetcher(qrfetch.New("http"))
		_, _ = e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")

		amount := brl("33.30")
		_, payload, err := e.svc.CreateQRCode(e.ctx, e.bruno, "bruno@example.com", &amount, "Pedido 9", true, true, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(payload, "bruno@example.com") || strings.Contains(payload, "33.30") {
			t.Fatal("a dynamic code must carry only the URL")
		}
		d, err := e.svc.DecodeQRCode(e.ctx, payload)
		if forge {
			if err == nil {
				t.Fatalf("forged payload accepted: %+v", d)
			}
			continue
		}
		if err != nil || d.Code.Key != "bruno@example.com" || *d.Code.Amount != amount || d.Charge == nil {
			t.Fatalf("decode = %+v, %v", d, err)
		}
		paid, err := e.svc.PayQRCode(e.ctx, "p1", e.ana, payload, nil, "")
		if err != nil || paid.Status != domain.StatusCompleted || e.txs.balance[e.bruno] != 33_30 {
			t.Fatalf("pay = %+v, %v", paid, err)
		}
		// Once paid, the bank serves the charge as CONCLUIDA: it cannot be paid again.
		if _, err := e.svc.DecodeQRCode(e.ctx, payload); !errors.Is(err, domain.ErrQRUnavailable) {
			t.Fatalf("decode after payment: %v", err)
		}
	}
}

func TestContacts(t *testing.T) {
	e := setup(t)
	bob, _ := e.svc.RegisterKey(e.ctx, e.bruno, domain.KeyEmail, "bruno@example.com")
	mine, _ := e.svc.RegisterKey(e.ctx, e.ana, domain.KeyEmail, "ana@example.com")
	for i, key := range []string{"+5511987654321", "bruno@example.com", "+55 11 98765-4321"} {
		if tr, err := e.svc.Send(e.ctx, fmt.Sprintf("c-%d", i), e.ana, key, brl("5"), ""); err != nil || tr.Status != domain.StatusCompleted {
			t.Fatalf("send %d = %+v %v", i, tr, err)
		}
	}
	list, err := e.svc.Contacts(e.ctx, e.ana)
	if err != nil || len(list) != 2 || list[0].Key != "+5511987654321" || list[0].TimesSent != 2 || list[1].Name != "Bruno Lima" {
		t.Fatalf("recent = %+v %v", list, err)
	}
	if _, err := e.svc.SaveFavorite(e.ctx, e.ana, mine.Value, ""); !errorsReason(err, "OWN_KEY") {
		t.Fatalf("own key: %v", err)
	}
	if _, err := e.svc.SaveFavorite(e.ctx, e.ana, bob.Value, "  Irmão  "); err != nil {
		t.Fatal(err)
	}
	// A favorite never paid shows too (name from the lookup).
	if _, err := e.svc.SaveFavorite(e.ctx, e.ana, "maria@outrobanco.com.br", "Mãe"); err != nil {
		t.Fatal(err)
	}
	list, _ = e.svc.Contacts(e.ctx, e.ana)
	if len(list) != 3 || !list[0].Favorite || list[0].Nickname != "Irmão" || !list[1].Favorite || list[1].TimesSent != 0 || list[2].Favorite {
		t.Fatalf("with favorites = %+v", list)
	}
	if err := e.svc.RemoveFavorite(e.ctx, e.ana, "maria@outrobanco.com.br"); err != nil {
		t.Fatal(err)
	}
	if list, _ = e.svc.Contacts(e.ctx, e.ana); len(list) != 2 {
		t.Fatalf("after removing = %+v", list)
	}
}

func errorsReason(err error, reason string) bool {
	var r *domain.RejectedError
	return errors.As(err, &r) && r.Reason == reason
}

func brl2(minor int64) money.Money {
	m, _ := money.New(minor, money.BRL)
	return m
}
