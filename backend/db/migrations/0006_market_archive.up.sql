-- Public market data has a separate identity and lifetime from private
-- provider aliases. Removing a connection never removes the local archive.
CREATE TABLE market_instruments (
    instrument_key TEXT PRIMARY KEY,
    venue TEXT NOT NULL,
    segment TEXT NOT NULL,
    family TEXT NOT NULL,
    native_id TEXT NOT NULL,
    definition JSONB NOT NULL,
    observed_ms BIGINT NOT NULL,
    listed BOOLEAN NOT NULL DEFAULT true,
    UNIQUE (venue, segment, native_id)
);
CREATE INDEX market_catalog ON market_instruments (venue, segment, family, listed, native_id);

CREATE TABLE market_events (
    instrument_key TEXT NOT NULL REFERENCES market_instruments,
    feed TEXT NOT NULL,
    sequence BIGINT NOT NULL,
    event_ms BIGINT NOT NULL,
    received_ms BIGINT NOT NULL,
    origin TEXT NOT NULL,
    price TEXT NOT NULL,
    quantity TEXT NOT NULL,
    side TEXT NOT NULL,
    open_px TEXT NOT NULL,
    high_px TEXT NOT NULL,
    low_px TEXT NOT NULL,
    first_id TEXT NOT NULL,
    last_id TEXT NOT NULL,
    PRIMARY KEY (instrument_key, feed, sequence)
);
CREATE INDEX market_replay ON market_events (instrument_key, feed, event_ms, sequence);

-- Absence of trades is not proof of an outage. Track exactly the intervals
-- scanned, separately from the rows they contained. All bounds are UTC ms.
CREATE TABLE market_coverage (
    instrument_key TEXT NOT NULL REFERENCES market_instruments,
    feed TEXT NOT NULL,
    covered INT8MULTIRANGE NOT NULL DEFAULT '{}',
    PRIMARY KEY (instrument_key, feed)
);
