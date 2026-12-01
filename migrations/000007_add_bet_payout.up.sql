ALTER TABLE bets ADD COLUMN payout_cents BIGINT;

ALTER TABLE bets ADD CONSTRAINT bets_payout_check CHECK (
    (status = 'pending' AND payout_cents IS NULL)
    OR (status <> 'pending' AND payout_cents IS NOT NULL AND payout_cents >= 0)
)