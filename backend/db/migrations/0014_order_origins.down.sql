DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM strategy_instances si JOIN orders o ON o.strategy_instance_id = si.id WHERE si.retired_at IS NOT NULL) THEN
        RAISE EXCEPTION 'cannot downgrade with archived order origins';
    END IF;
END $$;
DELETE FROM strategy_instances WHERE retired_at IS NOT NULL;
DROP INDEX executions_order_time_id;
DROP INDEX orders_journal_time_id;
ALTER TABLE orders DROP CONSTRAINT orders_strategy_instance_id_fkey;
ALTER TABLE orders ADD CONSTRAINT orders_strategy_instance_id_fkey
    FOREIGN KEY (strategy_instance_id) REFERENCES strategy_instances(id) ON DELETE SET NULL;
DROP INDEX strategy_instances_current_name;
ALTER TABLE strategy_instances DROP COLUMN retired_at;
ALTER TABLE strategy_instances ADD CONSTRAINT strategy_instances_instance_id_key UNIQUE (instance_id);
