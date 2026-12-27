package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func ev(t *testing.T, typ string, p map[string]any) Event {
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return Event{ID: uuid.NewString(), Type: typ, Payload: raw}
}

func stale(e Event) Event {
	e.OccurredAt = time.Now().Add(-MaxAge - time.Hour)
	return e
}

func TestBRL(t *testing.T) {
	for minor, want := range map[int64]string{5: "R$ 0,05", 1_234_56: "R$ 1.234,56", 1_000_000_00: "R$ 1.000.000,00", -15_00: "-R$ 15,00"} {
		if got := BRL(minor); got != want {
			t.Errorf("BRL(%d) = %s, want %s", minor, got, want)
		}
	}
}

func TestFromEvent(t *testing.T) {
	acc := uuid.NewString()
	cases := []struct {
		typ     string
		payload map[string]any
		title   string
		body    string
	}{
		{"pix.transfer.received", map[string]any{"account_id": acc, "amount_minor": 15050, "counterparty_name": "Bruno"},
			"Pix recebido", "Você recebeu R$ 150,50 de Bruno."},
		{"card.authorization.approved", map[string]any{"account_id": acc, "amount_minor": 4200, "merchant_name": "PADARIA", "function": "CREDIT"},
			"Compra aprovada", "Compra de R$ 42,00 em PADARIA no crédito."},
		{"card.dispute.opened", map[string]any{"account_id": acc, "amount_minor": 8000, "merchant_name": "LOJA X", "reason": "NOT_RECOGNIZED"},
			"Contestação aberta", "Recebemos sua contestação de R$ 80,00 em LOJA X. Avisamos quando ela for analisada. Por segurança, bloqueamos o cartão."},
		{"card.dispute.decided", map[string]any{"account_id": acc, "amount_minor": 8000, "merchant_name": "LOJA X", "status": "LOST", "decision_reason": "comprovante de entrega"},
			"Contestação recusada", "Sua contestação de R$ 80,00 em LOJA X foi recusada: comprovante de entrega."},
		{"card.dispute.representment_submitted", map[string]any{"account_id": acc, "amount_minor": 8000, "merchant_name": "LOJA X", "case_stage": "REPRESENTMENT"},
			"Estabelecimento reapresentou a cobrança", "O estabelecimento LOJA X contestou o estorno de R$ 80,00. Seu dinheiro continua com você enquanto a bandeira analisa o caso."},
		{"card.dispute.arbitration_started", map[string]any{"account_id": acc, "amount_minor": 8000, "merchant_name": "LOJA X"},
			"Contestação em arbitragem", "O caso de R$ 80,00 em LOJA X foi para a arbitragem da bandeira. Avisamos quando houver a decisão final."},
		{"card.dispute.arbitration_decided", map[string]any{"account_id": acc, "amount_minor": 8000, "merchant_name": "LOJA X", "final_outcome": "WON"},
			"Arbitragem a seu favor", "A decisão final foi a seu favor: os R$ 80,00 de LOJA X estão definitivamente estornados."},
		{"card.dispute.arbitration_decided", map[string]any{"account_id": acc, "amount_minor": 8000, "merchant_name": "LOJA X", "final_outcome": "LOST"},
			"Arbitragem decidida contra a contestação", "A decisão final de R$ 80,00 em LOJA X não foi favorável, mas o banco assumiu o prejuízo: o valor estornado continua com você."},
		{"card.purchase.refunded", map[string]any{"account_id": acc, "amount_minor": 2500, "merchant_name": "LOJA X", "function": "CREDIT"},
			"Estorno recebido", "R$ 25,00 de LOJA X voltaram na sua fatura."},
		{"identity.session.new_device", map[string]any{"customer_id": "c-1", "device": "Safari no iPhone"}, "Novo acesso à sua conta",
			"Sua conta foi acessada de um dispositivo novo: Safari no iPhone. Se não foi você, encerre esse acesso em Ajustes › Dispositivos e troque sua senha."},
		{"statement.budget.threshold", map[string]any{"account_id": acc, "category": "FOOD", "threshold": 80, "budget": 50000, "spent": 41000},
			"80% do orçamento: Alimentação", "Você já gastou R$ 410,00 dos R$ 500,00 planejados para o mês."},
		{"statement.budget.threshold", map[string]any{"account_id": acc, "category": "TOTAL", "threshold": 100, "budget": 300000, "spent": 312050},
			"Orçamento estourado: Gastos do mês", "Você gastou R$ 3.120,50 este mês, acima do orçamento de R$ 3.000,00."},
		{"transaction.completed", map[string]any{"type": "MANUAL_CREDIT", "to_account_id": acc, "amount_minor": 2500,
			"description": "Crédito do Digital Bank: Estorno da tarifa cobrada por engano."},
			"Crédito do Digital Bank", "Creditamos R$ 25,00 na sua conta. Estorno da tarifa cobrada por engano."},
		{"card.authorization.declined", map[string]any{"account_id": acc, "amount_minor": 2500, "merchant_name": "STREAMING", "reason": "card monthly limit"},
			"Compra recusada", "Uma compra de R$ 25,00 em STREAMING foi recusada: passou do limite mensal do cartão."},
		{"account.closed", map[string]any{"account_id": acc}, "Conta encerrada",
			"Sua conta foi encerrada, com cartões cancelados e chaves Pix removidas. Os comprovantes e o extrato continuam disponíveis."},
		{"credit.limit.changed", map[string]any{"account_id": acc, "previous_limit": 100000, "granted": 300000},
			"Limite aumentado", "Seu limite passou de R$ 1.000,00 para R$ 3.000,00."},
		{"credit.invoice.planned", map[string]any{"account_id": acc, "installments": 6, "installment": 11807},
			"Fatura parcelada", "Sua fatura foi parcelada em 6x de R$ 118,07. A primeira parcela já está na fatura atual."},
		{"credit.invoice.closed", map[string]any{"account_id": acc, "remaining": 25000, "due_date": "2026-12-20"},
			"Sua fatura fechou", "Fatura de R$ 250,00 com vencimento em 20/12/2026."},
		{"user.kyc.approved", map[string]any{"customer_id": "c-1"}, "Cadastro aprovado",
			"Sua identidade foi verificada. Você já pode abrir sua conta."},
		{"user.consent.granted", map[string]any{"customer_id": "c-1", "app_name": "PoupaMais", "scopes": []string{"BALANCE", "STATEMENT"}},
			"Compartilhamento autorizado", "PoupaMais pode ver seu saldo e seu extrato (simulado). Você revoga quando quiser."},
		{"user.consent.revoked", map[string]any{"customer_id": "c-1", "app_name": "PoupaMais"},
			"Compartilhamento revogado", "PoupaMais não acessa mais seus dados."},
		{"user.consent.expired", map[string]any{"customer_id": "c-1", "app_name": "PoupaMais"},
			"Compartilhamento expirou", "O acesso de PoupaMais terminou. Autorize de novo se quiser continuar."},
		{"user.consent.access_summary", map[string]any{"customer_id": "c-1", "app_name": "PoupaMais", "scopes": []string{"BALANCE", "STATEMENT"}, "count": 7},
			"Seus dados foram consultados", "PoupaMais leu seu saldo e seu extrato (7 consultas)."},
		{"transaction.completed", map[string]any{"type": "INTERNAL_TRANSFER", "to_account_id": acc, "amount_minor": 1000, "metadata": map[string]string{}},
			"Transferência recebida", "Você recebeu uma transferência de R$ 10,00."},
	}
	for _, c := range cases {
		ds, err := FromEvent(ev(t, c.typ, c.payload), time.Now())
		wantAccount := acc
		if strings.HasPrefix(c.typ, "user.consent.") || c.typ == "user.kyc.approved" || c.typ == "identity.session.new_device" {
			wantAccount = uuid.Nil.String()
		}
		if err != nil || len(ds) != 1 || ds[0].Title != c.title || ds[0].Body != c.body || ds[0].AccountID.String() != wantAccount {
			t.Errorf("%s: %+v %v", c.typ, ds, err)
		}
	}
	for _, skip := range []Event{
		ev(t, "pix.transfer.completed", map[string]any{"account_id": acc, "direction": "INCOMING"}),
		ev(t, "transaction.completed", map[string]any{"type": "INTERNAL_TRANSFER", "to_account_id": acc, "metadata": map[string]string{"end_to_end_id": "E1"}}),
		ev(t, "transaction.completed", map[string]any{"type": "PIX_OUT", "from_account_id": acc}),
		ev(t, "credit.invoice.closed", map[string]any{"account_id": acc, "remaining": 0}),
		ev(t, "ledger.entry.posted", map[string]any{}),
		ev(t, "card.authorization.approved", map[string]any{"amount_minor": 100}), // no account in old events
		ev(t, "user.consent.access_summary", map[string]any{"customer_id": "c-1", "app_name": "X", "count": 0}),
		ev(t, "user.consent.revoked", map[string]any{"app_name": "X"}), // no customer
		stale(ev(t, "pix.transfer.received", map[string]any{"account_id": acc})),
	} {
		if ds, err := FromEvent(skip, time.Now()); err != nil || len(ds) != 0 {
			t.Errorf("%s should not notify: %+v %v", skip.Type, ds, err)
		}
	}
}

func TestChannels(t *testing.T) {
	d := Draft{Important: true}
	if ch := DefaultPreferences.Channels(d); len(ch) != 2 || ch[1] != Push {
		t.Fatalf("default = %v", ch)
	}
	if ch := (Preferences{Push: false, Email: true}).Channels(d); len(ch) != 2 || ch[1] != Email {
		t.Fatalf("email only = %v", ch)
	}
	if ch := (Preferences{Email: true}).Channels(Draft{}); len(ch) != 1 {
		t.Fatalf("not important, no e-mail = %v", ch)
	}
}

func TestPixContestationNotices(t *testing.T) {
	payer, receiver := uuid.NewString(), uuid.NewString()
	base := map[string]any{"payer_account_id": payer, "receiver_account_id": receiver, "amount_minor": 10000,
		"blocked_minor": 6000, "unrecoverable_minor": 4000, "analysis_deadline_at": "2026-06-08T15:00:00Z"}
	with := func(extra map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range base {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	cases := []struct {
		typ        string
		payload    map[string]any
		recipients map[string]string // account -> title
	}{
		{"pix.contestation.opened", base, map[string]string{payer: "Contestação de Pix aberta"}},
		{"pix.contestation.blocked", base, map[string]string{payer: "Valor bloqueado", receiver: "Valor bloqueado na sua conta"}},
		{"pix.contestation.blocked", with(map[string]any{"blocked_minor": 0, "unrecoverable_minor": 10000}), map[string]string{payer: "Nada para bloquear"}},
		{"pix.contestation.decided", with(map[string]any{"status": "RETURNED", "returned_minor": 6000}), map[string]string{payer: "Contestação aceita", receiver: "Valor bloqueado devolvido"}},
		{"pix.contestation.decided", with(map[string]any{"status": "REJECTED", "decision_reason": "sem indício"}), map[string]string{payer: "Contestação recusada", receiver: "Valor liberado"}},
		{"pix.contestation.decided", with(map[string]any{"status": "EXPIRED"}), map[string]string{payer: "Contestação encerrada sem decisão", receiver: "Valor liberado"}},
	}
	for _, tc := range cases {
		drafts, err := FromEvent(ev(t, tc.typ, tc.payload), time.Now())
		if err != nil || len(drafts) != len(tc.recipients) {
			t.Fatalf("%s: %d drafts, %v", tc.typ, len(drafts), err)
		}
		for _, d := range drafts {
			if want := tc.recipients[d.AccountID.String()]; want != d.Title {
				t.Errorf("%s: %s got %q, want %q", tc.typ, d.AccountID, d.Title, want)
			}
			if d.AccountID.String() == receiver && (strings.Contains(d.Body, "golpe") || strings.Contains(d.Body, "sem indício") || strings.Contains(d.Body, "R$ 100,00")) {
				t.Errorf("the receiver's notice leaks the payer's side: %q", d.Body)
			}
		}
	}
	got, _ := FromEvent(ev(t, "pix.contestation.blocked", base), time.Now())
	if want := "Bloqueamos R$ 60,00 do Pix de R$ 100,00. Os outros R$ 40,00 já tinham saído da conta de quem recebeu e não são recuperáveis. Ela fica em análise até 08/06/2026."; got[0].Body != want {
		t.Errorf("payer body = %q", got[0].Body)
	}
}
