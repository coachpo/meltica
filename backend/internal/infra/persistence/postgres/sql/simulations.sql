-- name: SaveSimulation :exec
INSERT INTO simulation_runs(run_id,started_ms,summary,report)
VALUES (CAST(sqlc.arg(id)::text AS uuid),@started_ms::bigint,@summary::jsonb,@report::bytea);

-- name: Simulation :one
SELECT report FROM simulation_runs WHERE run_id = CAST(sqlc.arg(id)::text AS uuid);

-- name: Simulations :one
-- Merge the small active snapshot with saved summaries, never report bodies.
-- IDs can cross from memory to storage while this query is in flight.
WITH live AS (
    SELECT (a.item->>'id')::uuid AS run_id, (a.item->>'started')::bigint AS started_ms,
           a.item AS summary, true AS pending
    FROM jsonb_array_elements(@active_runs::jsonb) AS a(item)
), all_runs AS (
    SELECT p.run_id, p.started_ms, p.summary, false AS pending
    FROM simulation_runs p WHERE NOT EXISTS (SELECT 1 FROM live WHERE live.run_id = p.run_id)
    UNION ALL SELECT * FROM live
), matches AS (
    SELECT r.* FROM all_runs r
    WHERE (@mode::text = '' OR r.summary->>'mode' = @mode)
      AND (@state::text = '' OR (@state = 'active' AND r.pending) OR r.summary->>'state' = @state)
      AND (@search::text = '' OR strpos(r.run_id::text, lower(@search)) > 0
           OR strpos(lower(r.summary->>'key'), lower(@search)) > 0
           OR strpos(lower(r.summary->>'strategy'), lower(@search)) > 0
           OR strpos(lower(r.summary->>'tag'), lower(@search)) > 0
           OR strpos(lower(r.summary->>'hash'), lower(@search)) > 0)
), sortable AS (
    SELECT m.*,
           CASE @sort_by::text
               WHEN 'market' THEN lower(m.summary->>'key')
               WHEN 'strategy' THEN lower(m.summary->>'strategy')
           END AS words,
           CASE @sort_by::text
               WHEN 'fills' THEN (m.summary->>'fills')::bigint
               WHEN 'started' THEN m.started_ms
           END AS amount
    FROM matches m
), ranked AS (
    SELECT pending,summary,row_number() OVER (ORDER BY
           CASE WHEN @descending::boolean THEN words END DESC,
           CASE WHEN NOT @descending::boolean THEN words END ASC,
           CASE WHEN @descending::boolean THEN amount END DESC,
           CASE WHEN NOT @descending::boolean THEN amount END ASC,
           started_ms DESC,run_id) AS position
    FROM sortable
)
SELECT count(*)::bigint AS total,
       count(*) FILTER (WHERE pending)::bigint AS active,
       COALESCE(jsonb_agg(summary ORDER BY position)
                FILTER (WHERE position > @skip_rows::bigint AND position <= @end_row::bigint),
                '[]'::jsonb)::jsonb AS runs
FROM ranked;
