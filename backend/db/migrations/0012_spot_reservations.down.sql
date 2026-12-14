-- Never silently truncate accounting history or discard a live order binding.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM orders WHERE owner_key <> '' AND state IN ('PENDING','ACK','PARTIAL')) THEN
        RAISE EXCEPTION 'cannot discard the account binding of an unresolved order';
    END IF;
    IF EXISTS (SELECT 1 FROM orders WHERE quantity <> quantity::numeric(32,16) OR price <> price::numeric(32,16))
        OR EXISTS (SELECT 1 FROM executions WHERE fill_quantity <> fill_quantity::numeric(32,16)
            OR fill_price <> fill_price::numeric(32,16) OR fee <> fee::numeric(32,16))
        OR EXISTS (SELECT 1 FROM balances WHERE total <> total::numeric(32,16) OR available <> available::numeric(32,16)) THEN
        RAISE EXCEPTION 'numeric precision loss on downgrade';
    END IF;
END $$;

DROP INDEX pending_spot_debits;
DROP INDEX unsettled_debits;

ALTER TABLE balances
    ALTER COLUMN total TYPE NUMERIC(32,16),
    ALTER COLUMN available TYPE NUMERIC(32,16);

ALTER TABLE executions
    ALTER COLUMN fill_quantity TYPE NUMERIC(32,16),
    ALTER COLUMN fill_price TYPE NUMERIC(32,16),
    ALTER COLUMN fee TYPE NUMERIC(32,16);

ALTER TABLE orders
    ALTER COLUMN quantity TYPE NUMERIC(32,16),
    ALTER COLUMN price TYPE NUMERIC(32,16),
    DROP COLUMN owner_key;
