ALTER TABLE events_outbox DROP CONSTRAINT events_outbox_status_check;
ALTER TABLE events_outbox ADD CONSTRAINT events_outbox_status_check
    CHECK (status IN ('pending', 'processing', 'delivered', 'quarantined'));
