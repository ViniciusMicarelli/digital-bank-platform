-- Explicit bank loss account for card disputes lost in final arbitration
-- after the customer's initial chargeback refund has already settled (DB-49 Policy 2).
INSERT INTO ledger_accounts (id, kind, currency, code)
VALUES ('00000000-0000-0000-0000-000000000009', 'INTERNAL', 'BRL', 'card-dispute-loss');
INSERT INTO balances (account_id) VALUES ('00000000-0000-0000-0000-000000000009');
