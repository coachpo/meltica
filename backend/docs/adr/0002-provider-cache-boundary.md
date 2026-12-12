# Keep provider state hot, not account history

Provider state and routes are read frequently during control-plane and subscription operations. Order, execution and balance histories can grow much larger.

Keep provider state in memory and restore it from persisted snapshots. Read order and balance history from PostgreSQL rather than maintaining another full in-memory copy. This avoids duplicating those datasets and gives up a cache for historical reads.
