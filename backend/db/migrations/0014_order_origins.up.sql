-- An instance name is reusable; its order owner is not. Keep referenced
-- definitions addressable after retirement without making them bootable.
ALTER TABLE strategy_instances DROP CONSTRAINT strategy_instances_instance_id_key;
ALTER TABLE strategy_instances ADD COLUMN retired_at TIMESTAMPTZ;
CREATE UNIQUE INDEX strategy_instances_current_name ON strategy_instances (instance_id) WHERE retired_at IS NULL;
ALTER TABLE orders DROP CONSTRAINT orders_strategy_instance_id_fkey;
ALTER TABLE orders ADD CONSTRAINT orders_strategy_instance_id_fkey
    FOREIGN KEY (strategy_instance_id) REFERENCES strategy_instances(id) ON DELETE RESTRICT;
CREATE INDEX orders_journal_time_id ON orders(placed_at DESC, id DESC);
CREATE INDEX executions_order_time_id ON executions(order_id, traded_at DESC, id DESC);
