-- One gateway controls this database. Once opened, an unclosed session
-- requires explicit recovery: its last failure may not have reached disk.
CREATE TABLE order_gate (
    singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    latch TEXT NOT NULL DEFAULT '' CHECK (latch IN ('', 'manual', 'automatic', 'interrupted')),
    breaches BIGINT NOT NULL DEFAULT 0 CHECK (breaches >= 0),
    cooldown_until TEXT NOT NULL DEFAULT '',
    revision TEXT NOT NULL,
    dirty BOOLEAN NOT NULL DEFAULT false
);
INSERT INTO order_gate(revision) VALUES (gen_random_uuid()::text);
