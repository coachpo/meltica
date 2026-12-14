-- Known jumps outlive the socket and cannot be closed by a short/empty REST
-- page. Keep them separate from time coverage until every ID is present.
CREATE TABLE market_breaks (
    instrument_key TEXT NOT NULL REFERENCES market_instruments,
    feed TEXT NOT NULL,
    first_id BIGINT NOT NULL,
    last_id BIGINT NOT NULL,
    start_ms BIGINT NOT NULL,
    end_ms BIGINT NOT NULL,
    CHECK (first_id < last_id AND start_ms < end_ms),
    PRIMARY KEY (instrument_key, feed, first_id, last_id)
);
