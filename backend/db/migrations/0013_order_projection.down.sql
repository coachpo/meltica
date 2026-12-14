DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM order_gate WHERE pending <> '{}'::jsonb) THEN
        RAISE EXCEPTION 'resolve pending order projections before downgrade';
    END IF;
END $$;
ALTER TABLE order_gate DROP COLUMN pending;
