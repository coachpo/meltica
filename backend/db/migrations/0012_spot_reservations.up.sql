-- Separate from order metadata exposed through the control API. Empty
-- ownership identifies older unverified orders, never a shared account.
ALTER TABLE orders
    ADD COLUMN owner_key TEXT NOT NULL DEFAULT '',
    ALTER COLUMN quantity TYPE NUMERIC,
    ALTER COLUMN price TYPE NUMERIC;

ALTER TABLE executions
    ALTER COLUMN fill_quantity TYPE NUMERIC,
    ALTER COLUMN fill_price TYPE NUMERIC,
    ALTER COLUMN fee TYPE NUMERIC;

ALTER TABLE balances
    ALTER COLUMN total TYPE NUMERIC,
    ALTER COLUMN available TYPE NUMERIC;

CREATE INDEX unsettled_debits ON internal_transfers (owner_key, (terms->>'from'), (terms->>'asset'))
    WHERE state IN ('pending', 'unknown');

CREATE INDEX pending_spot_debits ON orders (owner_key) WHERE state = 'PENDING';
