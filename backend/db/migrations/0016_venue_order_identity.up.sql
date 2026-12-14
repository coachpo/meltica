-- Venue order IDs are scoped to one instrument and account, not to
-- the provider alias through which an operator observed that account.
CREATE UNIQUE INDEX orders_venue_identity
    ON orders (owner_key, instrument, external_order_ref)
    WHERE owner_key <> '' AND external_order_ref IS NOT NULL AND external_order_ref <> '';
