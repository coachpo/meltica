-- The claim is committed before the venue can receive a transfer. Never
-- cascade this journal when a connection alias or workspace is replaced.
CREATE TABLE internal_transfers (
    request_id UUID PRIMARY KEY,
    terms JSONB NOT NULL,
    owner_key TEXT NOT NULL,
    claim_hash TEXT NOT NULL,
    requested_ms BIGINT NOT NULL,
    updated_ms BIGINT NOT NULL,
    state TEXT NOT NULL CHECK(state IN ('unknown','pending','succeeded','failed')),
    venue_id TEXT NOT NULL DEFAULT '',
    code TEXT NOT NULL DEFAULT '',
    version BIGINT NOT NULL DEFAULT 1
);
CREATE INDEX recent_transfers ON internal_transfers(requested_ms DESC, request_id);
CREATE INDEX provider_transfers ON internal_transfers((terms->>'provider'),requested_ms DESC);
