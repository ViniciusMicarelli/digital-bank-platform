-- Four-eyes decisions on Pix contestations (simulated MED) above the threshold.
ALTER TABLE approvals DROP CONSTRAINT approvals_kind_check;
ALTER TABLE approvals ADD CONSTRAINT approvals_kind_check CHECK (kind IN ('UNBLOCK_ACCOUNT', 'LIMIT_INCREASE', 'MANUAL_CREDIT', 'PIX_CONTESTATION'));
