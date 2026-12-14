-- Do not put contradictory execution reports back into the retry queue.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM events_outbox WHERE status = 'quarantined') THEN
        RAISE EXCEPTION 'cannot downgrade with quarantined event evidence';
    END IF;
END $$;
ALTER TABLE events_outbox DROP CONSTRAINT events_outbox_status_check;
ALTER TABLE events_outbox ADD CONSTRAINT events_outbox_status_check
    CHECK (status IN ('pending', 'processing', 'delivered'));
