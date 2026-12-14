-- Result bodies are immutable gzip-compressed JSON. Listing the latest
-- simulations must not deserialize or transfer their equity curves.
CREATE TABLE simulation_runs (
    run_id UUID PRIMARY KEY,
    started_ms BIGINT NOT NULL,
    summary JSONB NOT NULL,
    report BYTEA NOT NULL
);
CREATE INDEX recent_simulations ON simulation_runs(started_ms DESC,run_id);
