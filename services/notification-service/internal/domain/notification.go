// Package domain turns domain events from the other services into customer
// notifications, and decides which channels deliver them.
package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound        = errors.New("not found")
	ErrInvalidArgument = errors.New("invalid argument")
)

type Category string

const (
	CategoryPix      Category = "PIX"
	CategoryTransfer Category = "TRANSFER"
	CategoryCard     Category = "CARD"
	CategoryCredit   Category = "CREDIT"
	CategoryBoleto   Category = "BOLETO"
	CategoryAccount  Category = "ACCOUNT"
	CategoryProfile  Category = "PROFILE"
)

type Channel string

const (
	InApp Channel = "IN_APP"
	Push  Channel = "PUSH"
	Email Channel = "EMAIL"
)

// Draft is a notification about one account, before we know its customer.
type Draft struct {
	EventID   string
	AccountID uuid.UUID
	// CustomerID is set for notifications about the customer, not an
	// account (onboarding); AccountID is then Nil.
	CustomerID string
	Category   Category
	Title      string
	Body       string
	// Important ones (security, money that failed to move, bills) also go
	// by e-mail when the customer allows it.
	Important  bool
	OccurredAt time.Time
	// Group overrides the push group derived from Category (GroupOf).
	Group PushGroup
}

type Notification struct {
	ID         uuid.UUID
	CustomerID string
	Draft
	Channels []Channel
	ReadAt   *time.Time
	Created  time.Time
}

type Preferences struct {
	Push  bool
	Email bool
}

// DefaultPreferences: push on, e-mail off.
var DefaultPreferences = Preferences{Push: true}

// Channels decides how a notification is delivered: always in the app; by
// push if allowed; by e-mail if allowed and important.
func (p Preferences) Channels(d Draft) []Channel {
	ch := []Channel{InApp}
	if p.Push {
		ch = append(ch, Push)
	}
	if p.Email && d.Important {
		ch = append(ch, Email)
	}
	return ch
}

// BRL formats centavos the Brazilian way: R$ 1.234,56.
func BRL(minor int64) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	units := strconv.FormatInt(minor/100, 10)
	var sb strings.Builder
	for i, r := range units {
		if i > 0 && (len(units)-i)%3 == 0 {
			sb.WriteByte('.')
		}
		sb.WriteRune(r)
	}
	return fmt.Sprintf("%sR$ %s,%02d", sign, sb.String(), minor%100)
}

// Event is the envelope fields the mapping needs.
type Event struct {
	ID         string
	Type       string
	OccurredAt time.Time
	Payload    json.RawMessage
}

// payload is the union of the fields used from every event type.
type payload struct {
	AccountID       string            `json:"account_id"`
	Direction       string            `json:"direction"`
	Status          string            `json:"status"`
	CounterpartName string            `json:"counterparty_name"`
	AmountMinor     int64             `json:"amount_minor"`
	Amount          int64             `json:"amount"`
	FailureReason   string            `json:"failure_reason"`
	Reason          string            `json:"reason"`
	MerchantName    string            `json:"merchant_name"`
	Function        string            `json:"function"`
	ResponseCode    string            `json:"response_code"`
	Total           int64             `json:"total"`
	Remaining       int64             `json:"remaining"`
	DueDate         string            `json:"due_date"`
	Unpaid          int64             `json:"unpaid"`
	Fine            int64             `json:"fine"`
	Interest        int64             `json:"interest"`
	PayeeName       string            `json:"payee_name"`
	ScheduledFor    string            `json:"scheduled_for"`
	Type            string            `json:"type"`
	CustomerID      string            `json:"customer_id"`
	ToAccountID     string            `json:"to_account_id"`
	FromAccountID   string            `json:"from_account_id"`
	Metadata        map[string]string `json:"metadata"`
	DecisionReason  string            `json:"decision_reason"`
	FinalOutcome    string            `json:"final_outcome"`
	Installments    int               `json:"installments"`
	Granted         int64             `json:"granted"`
	Requested       int64             `json:"requested"`
	PreviousLimit   int64             `json:"previous_limit"`
	Installment     int64             `json:"installment"`
	Source          string            `json:"source"`
	Category        string            `json:"category"`
	Threshold       int               `json:"threshold"`
	Budget          int64             `json:"budget"`
	Spent           int64             `json:"spent"`
	Device          string            `json:"device"`
	Description     string            `json:"description"`
	AppName         string            `json:"app_name"`
	Scopes          []string          `json:"scopes"`
	Count           int               `json:"count"`

	// Pix contestation (simulated MED).
	PayerAccountID     string `json:"payer_account_id"`
	ReceiverAccountID  string `json:"receiver_account_id"`
	BlockedMinor       int64  `json:"blocked_minor"`
	UnrecoverableMinor int64  `json:"unrecoverable_minor"`
	ReturnedMinor      int64  `json:"returned_minor"`
	Decision           string `json:"decision"`
	DeadlineAt         string `json:"analysis_deadline_at"`
}

// declineReasons tells the customer, in Portuguese, why card-service declined.
var declineReasons = map[string]string{
	"CVV required for card-not-present purchases": "o código de segurança (CVV) não foi informado",
	"amount above the single purchase limit":      "o valor passa do máximo por compra",
	"card blocked":                                "o cartão está bloqueado",
	"card cancelled":                              "o cartão foi cancelado",
	"card expired":                                "o cartão está vencido",
	"contactless disabled":                        "o pagamento por aproximação está desligado",
	"expiry date does not match":                  "a validade informada não confere",
	"international purchases disabled":            "as compras internacionais estão desligadas",
	"merchant category not allowed":               "este tipo de estabelecimento não é permitido",
	"online purchases disabled":                   "as compras online estão desligadas",
	"temporary card expired":                      "o cartão temporário expirou",
	"wrong CVV":                                   "o código de segurança (CVV) está errado",
	"card monthly limit":                          "passou do limite mensal do cartão",
	"temporary card already used":                 "o cartão temporário já foi usado",
	"INSUFFICIENT_FUNDS":                          "saldo insuficiente",
	"LIMIT_EXCEEDED":                              "passou do limite de transações da conta",
	"ACCOUNT_NOT_ACTIVE":                          "a conta não está ativa",
	"CREDIT_LINE_BLOCKED":                         "o crédito está bloqueado",
	"INSUFFICIENT_LIMIT":                          "limite de crédito insuficiente",
	"NO_CREDIT_LINE":                              "o crédito não está ativado",
	"unknown card":                                "cartão não reconhecido",
}

// declineReason is the customer's words for a decline reason (as is when unknown).
func declineReason(r string) string {
	if t, ok := declineReasons[r]; ok {
		return t
	}
	return r
}

// budgetCategories names the spending categories of a budget alert.
var budgetCategories = map[string]string{
	"TOTAL": "Gastos do mês", "FOOD": "Alimentação", "TRANSPORT": "Transporte", "SHOPPING": "Compras", "SUBSCRIPTIONS": "Assinaturas",
	"HEALTH": "Saúde", "LEISURE": "Lazer", "TRAVEL": "Viagens", "HOME": "Casa", "EDUCATION": "Educação", "BILLS": "Contas e boletos",
	"TRANSFERS": "Pix e transferências", "OTHER": "Outros",
}

func brDate(s string) string {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return s
	}
	return d.Format("02/01/2006")
}

// MaxAge: events older than this are not notified (a consumer catching up
// after an outage should not announce yesterday's news).
const MaxAge = 24 * time.Hour

// FromEvent maps an event to the notifications it causes (none for most).
// now is used to drop stale events.
func FromEvent(ev Event, now time.Time) ([]Draft, error) {
	if !ev.OccurredAt.IsZero() && now.Sub(ev.OccurredAt) > MaxAge {
		return nil, nil
	}
	var p payload
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return nil, fmt.Errorf("decode %s: %w", ev.Type, err)
	}
	account := p.AccountID
	d := Draft{EventID: ev.ID, OccurredAt: ev.OccurredAt}
	switch ev.Type {
	case "pix.transfer.received":
		d.Category, d.Title = CategoryPix, "Pix recebido"
		d.Body = fmt.Sprintf("Você recebeu %s de %s.", BRL(p.AmountMinor), p.CounterpartName)
	case "pix.transfer.completed":
		if p.Direction != "OUTGOING" {
			return nil, nil
		}
		d.Category, d.Title = CategoryPix, "Pix enviado"
		d.Body = fmt.Sprintf("Seu Pix de %s para %s foi concluído.", BRL(p.AmountMinor), p.CounterpartName)
	case "pix.transfer.failed":
		d.Category, d.Title, d.Important = CategoryPix, "Pix não concluído", true
		d.Body = fmt.Sprintf("Seu Pix de %s para %s não foi concluído (%s). O valor não saiu da sua conta.", BRL(p.AmountMinor), p.CounterpartName, p.FailureReason)
	case "pix.contestation.opened", "pix.contestation.blocked", "pix.contestation.decided":
		return contestationDrafts(ev, p, d), nil
	case "transaction.completed":
		if p.Type == "MANUAL_CREDIT" { // a credit by the bank (two analysts approved it)
			account = p.ToAccountID
			d.Category, d.Title, d.Important, d.Group = CategoryAccount, "Crédito do Digital Bank", true, GroupTransactions
			d.Body = fmt.Sprintf("Creditamos %s na sua conta. %s", BRL(p.AmountMinor), strings.TrimPrefix(p.Description, "Crédito do Digital Bank: "))
			break
		}
		// Transfers between accounts here, other than Pix (pix-service notifies those).
		if p.Type != "INTERNAL_TRANSFER" || p.Metadata["end_to_end_id"] != "" {
			return nil, nil
		}
		account = p.ToAccountID
		d.Category, d.Title = CategoryTransfer, "Transferência recebida"
		d.Body = fmt.Sprintf("Você recebeu uma transferência de %s.", BRL(p.AmountMinor))
	case "card.authorization.approved":
		d.Category, d.Title = CategoryCard, "Compra aprovada"
		kind := "débito"
		if p.Function == "CREDIT" {
			kind = "crédito"
		}
		d.Body = fmt.Sprintf("Compra de %s em %s no %s.", BRL(p.AmountMinor), p.MerchantName, kind)
	case "card.authorization.declined":
		if p.AccountID == "" || p.AccountID == uuid.Nil.String() {
			return nil, nil // unknown card: nobody to tell
		}
		d.Category, d.Title, d.Important = CategoryCard, "Compra recusada", true
		d.Body = fmt.Sprintf("Uma compra de %s em %s foi recusada: %s.", BRL(p.AmountMinor), p.MerchantName, declineReason(p.Reason))
	case "card.dispute.opened":
		d.Category, d.Title = CategoryCard, "Contestação aberta"
		d.Body = fmt.Sprintf("Recebemos sua contestação de %s em %s. Avisamos quando ela for analisada.", BRL(p.AmountMinor), p.MerchantName)
		if p.Reason == "NOT_RECOGNIZED" {
			d.Important = true
			d.Body += " Por segurança, bloqueamos o cartão."
		}
	case "card.dispute.decided":
		d.Category, d.Important = CategoryCard, true
		if p.Status == "WON" {
			d.Title = "Contestação aceita"
			d.Body = fmt.Sprintf("Sua contestação de %s em %s foi aceita e o valor será devolvido.", BRL(p.AmountMinor), p.MerchantName)
		} else {
			d.Title = "Contestação recusada"
			d.Body = fmt.Sprintf("Sua contestação de %s em %s foi recusada: %s.", BRL(p.AmountMinor), p.MerchantName, p.DecisionReason)
		}
	case "card.dispute.representment_submitted":
		d.Category, d.Title, d.Important = CategoryCard, "Estabelecimento reapresentou a cobrança", true
		d.Body = fmt.Sprintf("O estabelecimento %s contestou o estorno de %s. Seu dinheiro continua com você enquanto a bandeira analisa o caso.", p.MerchantName, BRL(p.AmountMinor))
	case "card.dispute.arbitration_started":
		d.Category, d.Title = CategoryCard, "Contestação em arbitragem"
		d.Body = fmt.Sprintf("O caso de %s em %s foi para a arbitragem da bandeira. Avisamos quando houver a decisão final.", BRL(p.AmountMinor), p.MerchantName)
	case "card.dispute.arbitration_decided":
		d.Category, d.Important = CategoryCard, true
		if p.FinalOutcome == "WON" {
			d.Title = "Arbitragem a seu favor"
			d.Body = fmt.Sprintf("A decisão final foi a seu favor: os %s de %s estão definitivamente estornados.", BRL(p.AmountMinor), p.MerchantName)
		} else {
			d.Title = "Arbitragem decidida contra a contestação"
			d.Body = fmt.Sprintf("A decisão final de %s em %s não foi favorável, mas o banco assumiu o prejuízo: o valor estornado continua com você.", BRL(p.AmountMinor), p.MerchantName)
		}
	case "card.purchase.refunded":
		d.Category, d.Title = CategoryCard, "Estorno recebido"
		where := "na sua conta"
		if p.Function == "CREDIT" {
			where = "na sua fatura"
		}
		d.Body = fmt.Sprintf("%s de %s voltaram %s.", BRL(p.AmountMinor), p.MerchantName, where)
	case "credit.invoice.closed":
		if p.Remaining <= 0 {
			return nil, nil
		}
		d.Category, d.Title, d.Important = CategoryCredit, "Sua fatura fechou", true
		d.Body = fmt.Sprintf("Fatura de %s com vencimento em %s.", BRL(p.Remaining), brDate(p.DueDate))
	case "credit.invoice.overdue":
		d.Category, d.Title, d.Important = CategoryCredit, "Fatura em atraso", true
		d.Body = fmt.Sprintf("%s não foram pagos e foram para a próxima fatura, com multa de %s e juros de %s.",
			BRL(p.Unpaid), BRL(p.Fine), BRL(p.Interest))
	case "identity.session.new_device":
		d.Category, d.Important, d.CustomerID = CategoryProfile, true, p.CustomerID
		d.Title = "Novo acesso à sua conta"
		d.Body = fmt.Sprintf("Sua conta foi acessada de um dispositivo novo: %s. Se não foi você, encerre esse acesso em Ajustes › Dispositivos e troque sua senha.", p.Device)
		if d.CustomerID == "" {
			return nil, nil
		}
		return []Draft{d}, nil
	case "statement.budget.threshold":
		name := budgetCategories[p.Category]
		if name == "" {
			name = p.Category
		}
		d.Category, d.Group = CategoryAccount, GroupTransactions
		if p.Threshold >= 100 {
			d.Title, d.Important = "Orçamento estourado: "+name, true
			d.Body = fmt.Sprintf("Você gastou %s este mês, acima do orçamento de %s.", BRL(p.Spent), BRL(p.Budget))
		} else {
			d.Title = fmt.Sprintf("%d%% do orçamento: %s", p.Threshold, name)
			d.Body = fmt.Sprintf("Você já gastou %s dos %s planejados para o mês.", BRL(p.Spent), BRL(p.Budget))
		}
	case "credit.limit.changed":
		d.Category, d.Title, d.Important = CategoryCredit, "Limite atualizado", true
		d.Body = fmt.Sprintf("Seu limite agora é de %s.", BRL(p.Granted))
		if p.Granted > p.PreviousLimit {
			d.Title, d.Body = "Limite aumentado", fmt.Sprintf("Seu limite passou de %s para %s.", BRL(p.PreviousLimit), BRL(p.Granted))
		}
	case "credit.limit.in_review":
		d.Category, d.Title = CategoryCredit, "Pedido de limite em análise"
		d.Body = fmt.Sprintf("Recebemos seu pedido de limite de %s. Avisamos quando terminar.", BRL(p.Requested))
	case "credit.limit.rejected":
		d.Category, d.Title, d.Important = CategoryCredit, "Pedido de limite recusado", true
		d.Body = fmt.Sprintf("Não conseguimos aumentar seu limite para %s agora.", BRL(p.Requested))
	case "credit.invoice.planned":
		d.Category, d.Title, d.Important = CategoryCredit, "Fatura parcelada", true
		d.Body = fmt.Sprintf("Sua fatura foi parcelada em %dx de %s. A primeira parcela já está na fatura atual.", p.Installments, BRL(p.Installment))
	case "credit.invoice.payment.completed":
		d.Category, d.Title = CategoryCredit, "Pagamento de fatura recebido"
		d.Body = fmt.Sprintf("Recebemos o pagamento de %s da sua fatura.", BRL(p.Amount))
	case "boleto.payment.completed":
		d.Category, d.Title = CategoryBoleto, "Boleto pago"
		d.Body = fmt.Sprintf("Pagamento de %s para %s concluído.", BRL(p.Amount), p.PayeeName)
	case "boleto.payment.scheduled":
		d.Category, d.Title = CategoryBoleto, "Boleto agendado"
		d.Body = fmt.Sprintf("Pagamento de %s para %s agendado para %s.", BRL(p.Amount), p.PayeeName, brDate(p.ScheduledFor))
	case "boleto.payment.failed", "boleto.payment.rejected":
		d.Category, d.Title, d.Important = CategoryBoleto, "Boleto não pago", true
		d.Body = fmt.Sprintf("O pagamento para %s não foi feito (%s).", p.PayeeName, p.FailureReason)
	case "user.kyc.approved", "user.kyc.rejected", "user.kyc.review":
		d.Category, d.Important, d.CustomerID = CategoryProfile, true, p.CustomerID
		switch ev.Type {
		case "user.kyc.approved":
			d.Title, d.Body = "Cadastro aprovado", "Sua identidade foi verificada. Você já pode abrir sua conta."
		case "user.kyc.rejected":
			d.Title, d.Body = "Cadastro não aprovado", fmt.Sprintf("Não conseguimos verificar sua identidade (%s). Revise seus dados e envie de novo.", p.Reason)
		default:
			d.Title, d.Body = "Cadastro em análise", "Estamos analisando seus dados. Avisamos assim que terminar."
		}
		if d.CustomerID == "" {
			return nil, nil
		}
		return []Draft{d}, nil
	case "user.consent.granted", "user.consent.revoked", "user.consent.expired", "user.consent.access_summary":
		// Simulated data sharing (not Open Finance Brasil): the customer is
		// told about every grant, end and (in summary) every read.
		d.Category, d.CustomerID = CategoryProfile, p.CustomerID
		app := p.AppName
		if app == "" {
			app = "Um app"
		}
		switch ev.Type {
		case "user.consent.granted":
			d.Title, d.Body = "Compartilhamento autorizado", fmt.Sprintf("%s pode ver %s (simulado). Você revoga quando quiser.", app, consentScopes(p.Scopes))
		case "user.consent.revoked":
			d.Title, d.Body = "Compartilhamento revogado", fmt.Sprintf("%s não acessa mais seus dados.", app)
		case "user.consent.expired":
			d.Title, d.Body = "Compartilhamento expirou", fmt.Sprintf("O acesso de %s terminou. Autorize de novo se quiser continuar.", app)
		default:
			if p.Count <= 0 {
				return nil, nil
			}
			d.Title, d.Body = "Seus dados foram consultados", fmt.Sprintf("%s leu %s (%d %s).", app, consentScopes(p.Scopes), p.Count, plural(p.Count, "consulta", "consultas"))
		}
		if d.CustomerID == "" {
			return nil, nil
		}
		return []Draft{d}, nil
	case "account.blocked":
		d.Category, d.Title, d.Important = CategoryAccount, "Conta bloqueada", true
		d.Body = "Sua conta foi bloqueada. Fale com a gente se não reconhece isso."
	case "account.closed":
		d.Category, d.Title, d.Important = CategoryAccount, "Conta encerrada", true
		d.Body = "Sua conta foi encerrada, com cartões cancelados e chaves Pix removidas. Os comprovantes e o extrato continuam disponíveis."
	case "account.unblocked":
		d.Category, d.Title, d.Important = CategoryAccount, "Conta desbloqueada", true
		d.Body = "Sua conta voltou a funcionar normalmente."
	default:
		return nil, nil
	}
	id, err := uuid.Parse(account)
	if err != nil || id == uuid.Nil {
		return nil, nil // nobody to notify (e.g. an event from before the field existed); retrying would not help
	}
	d.AccountID = id
	return []Draft{d}, nil
}

// contestationDrafts tells the payer and the receiver what happened to a Pix
// contestation. The receiver is told that money was blocked and what became of
// it, never who contested nor why. (Analysts are not notified: they work from
// the back-office queue, and the second analyst from the approvals list.)
func contestationDrafts(ev Event, p payload, base Draft) []Draft {
	to := func(account, title, body string, important bool) []Draft {
		id, err := uuid.Parse(account)
		if err != nil || id == uuid.Nil {
			return nil
		}
		d := base
		d.AccountID, d.Category, d.Title, d.Body, d.Important = id, CategoryPix, title, body, important
		return []Draft{d}
	}
	deadline := ""
	if t, err := time.Parse(time.RFC3339Nano, p.DeadlineAt); err == nil {
		deadline = " Ela fica em análise até " + t.In(brLocation()).Format("02/01/2006") + "."
	}
	switch ev.Type {
	case "pix.contestation.opened":
		return to(p.PayerAccountID, "Contestação de Pix aberta",
			fmt.Sprintf("Recebemos sua contestação do Pix de %s. Estamos tentando bloquear o valor com quem recebeu.", BRL(p.AmountMinor)), false)
	case "pix.contestation.blocked":
		var out []Draft
		if p.BlockedMinor == 0 {
			return to(p.PayerAccountID, "Nada para bloquear", fmt.Sprintf(
				"Não havia saldo para bloquear do Pix de %s: o valor já tinha saído da conta de quem recebeu. Não temos como recuperá-lo por aqui.", BRL(p.AmountMinor)), true)
		}
		body := fmt.Sprintf("Bloqueamos %s do Pix de %s.", BRL(p.BlockedMinor), BRL(p.AmountMinor))
		if p.UnrecoverableMinor > 0 {
			body += fmt.Sprintf(" Os outros %s já tinham saído da conta de quem recebeu e não são recuperáveis.", BRL(p.UnrecoverableMinor))
		}
		out = append(out, to(p.PayerAccountID, "Valor bloqueado", body+deadline, true)...)
		if p.ReceiverAccountID != "" {
			out = append(out, to(p.ReceiverAccountID, "Valor bloqueado na sua conta", fmt.Sprintf(
				"Bloqueamos %s do Pix que você recebeu, por contestação em análise.%s Se a contestação não for aceita, o valor volta para você.", BRL(p.BlockedMinor), deadline), true)...)
		}
		return out
	default: // decided
		var out []Draft
		switch p.Status {
		case "RETURNED":
			out = append(out, to(p.PayerAccountID, "Contestação aceita",
				fmt.Sprintf("Sua contestação foi aceita e %s voltaram para sua conta.", BRL(p.ReturnedMinor)), true)...)
			if p.ReceiverAccountID != "" {
				out = append(out, to(p.ReceiverAccountID, "Valor bloqueado devolvido",
					fmt.Sprintf("Os %s bloqueados na sua conta foram devolvidos a quem enviou o Pix, após análise.", BRL(p.ReturnedMinor)), true)...)
			}
		case "REJECTED":
			out = append(out, to(p.PayerAccountID, "Contestação recusada",
				fmt.Sprintf("Sua contestação do Pix de %s foi recusada: %s.", BRL(p.AmountMinor), p.DecisionReason), true)...)
			if p.ReceiverAccountID != "" {
				out = append(out, to(p.ReceiverAccountID, "Valor liberado",
					fmt.Sprintf("Liberamos os %s que estavam bloqueados na sua conta.", BRL(p.BlockedMinor)), true)...)
			}
		case "EXPIRED":
			out = append(out, to(p.PayerAccountID, "Contestação encerrada sem decisão",
				fmt.Sprintf("O prazo de análise da contestação do Pix de %s terminou e o bloqueio foi liberado.", BRL(p.AmountMinor)), true)...)
			if p.ReceiverAccountID != "" {
				out = append(out, to(p.ReceiverAccountID, "Valor liberado",
					fmt.Sprintf("Liberamos os %s que estavam bloqueados na sua conta.", BRL(p.BlockedMinor)), true)...)
			}
		}
		return out
	}
}

func brLocation() *time.Location {
	if loc, err := time.LoadLocation("America/Sao_Paulo"); err == nil {
		return loc
	}
	return time.UTC
}

// consentScopes names the granted scopes in plain Portuguese.
func consentScopes(scopes []string) string {
	names := map[string]string{"BALANCE": "seu saldo", "STATEMENT": "seu extrato", "CARDS_MASKED": "seus cartões (mascarados)"}
	var out []string
	for _, s := range scopes {
		if n, ok := names[s]; ok {
			out = append(out, n)
		}
	}
	switch len(out) {
	case 0:
		return "seus dados"
	case 1:
		return out[0]
	}
	return strings.Join(out[:len(out)-1], ", ") + " e " + out[len(out)-1]
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
