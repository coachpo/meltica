ALTER TABLE order_gate
    ADD COLUMN pending JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(pending)='object');
