-- Live resumption is independent of historical downloads, which may be
-- arbitrarily far in the past or concurrent with the active subscription.
CREATE TABLE market_capture (
    instrument_key TEXT NOT NULL,
    feed TEXT NOT NULL,
    sequence BIGINT NOT NULL,
    PRIMARY KEY (instrument_key, feed),
    FOREIGN KEY (instrument_key, feed, sequence)
        REFERENCES market_events(instrument_key, feed, sequence)
);
