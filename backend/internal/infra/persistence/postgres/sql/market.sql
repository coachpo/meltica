-- name: RetireMissingMarkets :exec
-- The catalog revision advances on every confirmed absence. Only the first
-- absence can tell us when the venue last supplied the stored terms.
UPDATE market_instruments SET listed = FALSE, observed_ms = @observed_ms::bigint,
    definition = CASE WHEN listed
        THEN definition || jsonb_build_object('retainedTermsAt', observed_ms)
        ELSE definition END
WHERE venue = @venue::text AND segment = @segment::text
    AND (@family::text = '' OR family = @family::text)
    AND observed_ms <= @observed_ms::bigint
    AND NOT (instrument_key = ANY(@active_keys::text[]));

-- name: SaveMarkets :exec
INSERT INTO market_instruments (
    instrument_key, venue, segment, family, native_id, definition, observed_ms, listed
)
SELECT item->>'key', item->>'venue', item->>'segment', COALESCE(item->>'family', ''),
       item->>'nativeId', item, @observed_ms::bigint, TRUE
FROM jsonb_array_elements(@definitions::jsonb) AS items(item)
ON CONFLICT (instrument_key) DO UPDATE SET definition = EXCLUDED.definition,
    family = EXCLUDED.family, observed_ms = EXCLUDED.observed_ms, listed = TRUE
WHERE market_instruments.observed_ms <= EXCLUDED.observed_ms;

-- name: GetMarket :one
SELECT definition, observed_ms, listed FROM market_instruments
WHERE instrument_key = @key::text;

-- name: SearchMarkets :many
-- Count keys before paging. A refresh can retire the entire requested
-- page without emptying the catalog. Return full definitions only for the page.
WITH matching AS (
    SELECT instrument_key, venue, segment, native_id
    FROM market_instruments
    WHERE (@venue::text = '' OR venue = @venue::text)
      AND (@segment::text = '' OR segment = @segment::text)
      AND (@family::text = '' OR family = @family::text)
      AND (@category::text = '' OR definition->>'category' = @category::text)
      AND (@include_retired::boolean OR listed)
      AND strpos(lower(native_id), lower(@query_text::text)) > 0
), selected AS (
    SELECT * FROM matching
    ORDER BY venue, segment, native_id
    LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(page_offset)::int
)
SELECT totals.total, m.definition, m.observed_ms, m.listed
FROM (SELECT count(*) AS total FROM matching) AS totals
LEFT JOIN selected AS p ON true
LEFT JOIN market_instruments AS m ON m.instrument_key = p.instrument_key
ORDER BY p.venue, p.segment, p.native_id;

-- name: LockMarket :one
SELECT instrument_key FROM market_instruments
WHERE instrument_key = @key::text FOR UPDATE;

-- name: AppendMarketEvents :one
WITH batch AS (
    SELECT unnest(@ids::bigint[]) AS seq,
           unnest(@times_ms::bigint[]) AS event_ms,
           unnest(@arrivals::bigint[]) AS received_ms,
           unnest(@origins::text[]) AS origin,
           unnest(@prices::text[]) AS price,
           unnest(@quantities::text[]) AS quantity,
           unnest(@sides::text[]) AS side,
           unnest(@opens::text[]) AS open_px,
           unnest(@highs::text[]) AS high_px,
           unnest(@lows::text[]) AS low_px,
           unnest(@starts::text[]) AS first_id,
           unnest(@ends::text[]) AS last_id
), inserted AS (
    INSERT INTO market_events
    SELECT @key::text, @feed::text, batch.* FROM batch
    ON CONFLICT (instrument_key, feed, sequence) DO NOTHING
    RETURNING sequence
)
SELECT (SELECT count(*) FROM inserted)::bigint AS written,
    EXISTS (
        SELECT 1 FROM batch b JOIN market_events m ON m.sequence=b.seq
        WHERE m.instrument_key = @key::text AND m.feed = @feed::text
          AND ROW(m.event_ms,m.price,m.quantity,m.side,m.open_px,m.high_px,m.low_px,m.first_id,m.last_id)
            IS DISTINCT FROM ROW(b.event_ms,b.price,b.quantity,b.side,b.open_px,b.high_px,b.low_px,b.first_id,b.last_id)
    ) AS conflict;

-- name: AddMarketCoverage :exec
INSERT INTO market_coverage (instrument_key,feed,covered)
SELECT @key::text, @feed::text, range_agg(int8range(segment.start_ms,segment.end_ms,'[)'))
FROM (SELECT unnest(@starts::bigint[]) AS start_ms,unnest(@ends::bigint[]) AS end_ms) AS segment
ON CONFLICT (instrument_key,feed)
DO UPDATE SET covered = market_coverage.covered + EXCLUDED.covered;

-- name: MissingMarketRanges :many
-- A successful page can precede publication of a scheduled reference.
-- Check only the part actually scanned: a user may request years of
-- unavailable history and should receive a single unscanned interval.
WITH periods AS (
    SELECT unnest(@funding_periods::bigint[]) AS duration_ms
), repairs AS (
    SELECT first_id, last_id, int8range(start_ms, end_ms, '[)') AS span
    FROM market_breaks
    WHERE instrument_key = @key::text AND feed = @feed::text
      AND (@pending_only::boolean OR (start_ms < @end_ms::bigint AND end_ms > @start_ms::bigint))
), spans AS (
    SELECT CASE WHEN @pending_only::boolean
           THEN COALESCE((SELECT range_agg(span) FROM repairs), '{}'::int8multirange)
           ELSE int8multirange(int8range(@start_ms::bigint,@end_ms::bigint,'[)')) END AS requested,
           COALESCE((SELECT covered FROM market_coverage
                     WHERE instrument_key = @key::text AND feed = @feed::text),
                    '{}'::int8multirange) AS scanned,
           (SELECT max(duration_ms) FROM periods) AS period_ms
), expected AS (
    SELECT slot.ts
    FROM spans s
    CROSS JOIN LATERAL unnest(s.scanned * s.requested) AS block(part)
    CROSS JOIN LATERAL generate_series(
        ((lower(block.part) + s.period_ms - 1) / s.period_ms) * s.period_ms,
        upper(block.part)-1, s.period_ms
    ) AS slot(ts)
    UNION ALL
    -- Each observed short-period assessment attests to the enclosing
    -- boundaries on every coarser clock. For example, 01:00 requires
    -- both 02:00 and 04:00 even when neither has been downloaded yet.
    SELECT boundary.ts
    FROM spans s
    JOIN market_events e ON e.instrument_key = @key::text AND e.feed = @feed::text
      AND e.event_ms >= lower(s.requested) - s.period_ms
      AND e.event_ms < upper(s.requested) + s.period_ms
    JOIN periods p ON p.duration_ms < s.period_ms AND e.event_ms % p.duration_ms <> 0
    CROSS JOIN LATERAL (VALUES
        (e.event_ms / p.duration_ms * p.duration_ms),
        ((e.event_ms / p.duration_ms + 1) * p.duration_ms)
    ) AS boundary(ts)
    WHERE (s.requested * s.scanned) @> boundary.ts
), missing_anchors AS (
    SELECT range_agg(int8range(slot.ts,slot.ts+1,'[)')) AS gaps
    FROM expected slot
    WHERE NOT EXISTS (
        SELECT 1 FROM market_events e
        WHERE e.instrument_key = @key::text AND e.feed = @feed::text
          AND e.event_ms = slot.ts
    )
), unresolved_ids AS (
    -- Once all IDs are known, keep only the unscanned time fragments
    -- pending. Scanned parts of a repair must stay usable after restart.
    SELECT range_agg(b.span) AS gaps
    FROM repairs b CROSS JOIN spans s
    WHERE s.scanned @> b.span OR
        (SELECT count(*) FROM market_events e
         WHERE e.instrument_key = @key::text AND e.feed = @feed::text
           AND e.sequence BETWEEN b.first_id AND b.last_id
           AND b.span @> e.event_ms) < b.last_id - b.first_id + 1
)
SELECT lower(gap)::bigint AS start_ms, upper(gap)::bigint AS end_ms
FROM spans s CROSS JOIN missing_anchors a CROSS JOIN unresolved_ids u
CROSS JOIN LATERAL unnest(
    s.requested - (s.scanned - COALESCE(u.gaps, '{}'::int8multirange)
     - COALESCE(a.gaps, '{}'::int8multirange))
) AS gaps(gap)
ORDER BY start_ms;

-- name: MarketDownloads :many
-- A replay barrier covers the full unresolved jump. The downloader, by
-- contrast, resumes only unfinished time pages. Once time is fully scanned,
-- retry only the remaining holes between distinct adjacent sequence IDs.
WITH request AS (
    SELECT int8range(@start_ms::bigint,@end_ms::bigint,'[)') AS span,
           COALESCE((SELECT covered FROM market_coverage
                     WHERE instrument_key = @key::text AND feed = @feed::text),
                    '{}'::int8multirange) AS covered
), pairs AS (
    SELECT e.event_ms, e.sequence,
           lead(e.event_ms) OVER chain AS next_ms,
           lead(e.sequence) OVER chain AS next_id
    FROM market_breaks b
    JOIN market_events e ON b.instrument_key=e.instrument_key AND b.feed=e.feed
        AND e.sequence BETWEEN b.first_id AND b.last_id
    CROSS JOIN request r
    WHERE b.instrument_key = @key::text AND b.feed = @feed::text
      AND int8range(b.start_ms,b.end_ms,'[)') && r.span
      AND r.covered @> (int8range(b.start_ms,b.end_ms,'[)') * r.span)
    WINDOW chain AS (PARTITION BY b.first_id,b.last_id ORDER BY e.sequence)
), retry AS (
    SELECT range_agg(int8range(p.event_ms,p.next_ms+1,'[)')) AS spans
    FROM pairs p WHERE p.next_id-p.sequence>1
)
SELECT lower(gap)::bigint AS start_ms,upper(gap)::bigint AS end_ms
FROM request r CROSS JOIN retry
CROSS JOIN LATERAL unnest(
    (int8multirange(r.span) - r.covered)
      + (int8multirange(r.span) * COALESCE(retry.spans,'{}'::int8multirange))
) AS gaps(gap)
ORDER BY start_ms;

-- name: MarketInventory :many
SELECT e.instrument_key,e.feed, MIN(e.event_ms)::bigint AS first_ms,
       MAX(e.event_ms)::bigint AS last_ms, COUNT(*) AS items
FROM market_events e
WHERE (@key::text = '' OR e.instrument_key = @key::text)
GROUP BY e.instrument_key,e.feed
ORDER BY last_ms DESC,e.instrument_key,e.feed;

-- name: MarketFootprint :one
SELECT (pg_total_relation_size('market_events') + pg_total_relation_size('market_coverage')
        + pg_total_relation_size('market_instruments') + pg_total_relation_size('market_capture') + pg_total_relation_size('market_breaks'))::bigint AS bytes_used;

-- name: AdvanceCapture :exec
INSERT INTO market_capture(instrument_key,feed,sequence) VALUES (@key::text,@feed::text,@sequence::bigint)
ON CONFLICT(instrument_key,feed) DO UPDATE SET sequence=EXCLUDED.sequence
WHERE market_capture.sequence < EXCLUDED.sequence;

-- name: LastCapture :one
SELECT e.* FROM market_events e
JOIN market_capture c USING(instrument_key,feed,sequence)
WHERE e.instrument_key = @key::text AND e.feed = @feed::text;

-- name: RecordMarketBreak :exec
INSERT INTO market_breaks(instrument_key,feed,first_id,last_id,start_ms,end_ms)
VALUES (@key::text,@feed::text,@first_id::bigint,@last_id::bigint,@start_ms::bigint,@end_ms::bigint)
ON CONFLICT DO NOTHING;

-- name: CheckMarketContinuity :one
-- A REST page can cover an existing WS observation, or a late point can
-- contradict an older scan. Check the merged interval (all timestamp ties)
-- plus its immediate neighbours. The latter also handle empty bridge pages.
WITH merged AS (
    (SELECT event_ms, sequence FROM market_events
     WHERE instrument_key = @key::text AND feed = @feed::text
       AND event_ms < @start_ms::bigint
     ORDER BY event_ms DESC, sequence DESC LIMIT 1)
    UNION ALL
    SELECT event_ms, sequence FROM market_events
    WHERE instrument_key = @key::text AND feed = @feed::text
      AND event_ms >= @start_ms::bigint AND event_ms < @end_ms::bigint
    UNION ALL
    (SELECT event_ms, sequence FROM market_events
     WHERE instrument_key = @key::text AND feed = @feed::text
       AND event_ms >= @end_ms::bigint
     ORDER BY event_ms, sequence LIMIT 1)
), adjacent AS (
    SELECT lag(event_ms) OVER chain AS prev_ms, lag(sequence) OVER chain AS prev_id,
           event_ms, sequence FROM merged
    WINDOW chain AS (ORDER BY event_ms, sequence)
), recorded AS (
    INSERT INTO market_breaks(instrument_key,feed,first_id,last_id,start_ms,end_ms)
    SELECT c.instrument_key,c.feed,p.prev_id,p.sequence,p.prev_ms,p.event_ms+1
    FROM market_coverage c CROSS JOIN adjacent p
    WHERE c.instrument_key = @key::text AND c.feed = @feed::text
      AND p.sequence-p.prev_id > 1
      AND c.covered @> int8range(p.prev_ms,p.event_ms+1,'[)')
    ON CONFLICT DO NOTHING
)
-- An inversion invalidates the batch even without a coverage row. A late
-- frame with an earlier event time still sorts into its correct position.
SELECT EXISTS (SELECT 1 FROM adjacent WHERE sequence < prev_id) AS reversed;

-- name: ResolveMarketBreaks :exec
-- Sequence continuity and a completed scan are distinct proofs. A full
-- first page with no time coverage cannot consume the durable repair job.
DELETE FROM market_breaks b USING market_coverage c
WHERE b.instrument_key = @key::text AND b.feed = @feed::text
  AND c.instrument_key = b.instrument_key AND c.feed = b.feed
  AND c.covered @> int8range(b.start_ms, b.end_ms, '[)')
  AND b.end_ms > @start_ms::bigint AND b.start_ms < @end_ms::bigint
  AND (SELECT count(*) FROM market_events e
       WHERE e.instrument_key = b.instrument_key AND e.feed = b.feed
         AND e.sequence BETWEEN b.first_id AND b.last_id
         AND e.event_ms >= b.start_ms AND e.event_ms < b.end_ms) = b.last_id - b.first_id + 1;
