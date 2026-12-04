-- Required by upstream default storage provider support.
-- Additive migration for the inspected casdoor/public database.
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '15s';
ALTER TABLE public.setting ADD COLUMN IF NOT EXISTS default_storage_provider varchar(100);
COMMIT;
