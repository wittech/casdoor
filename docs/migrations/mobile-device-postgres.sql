-- Apply once before enabling mobileAccessRedisEnabled or maxActiveTokensPerDevice.
-- Existing mobile sessions receive empty device metadata; users sign in again to
-- obtain a Redis-backed access record.
BEGIN;
ALTER TABLE public.mobile_session ADD COLUMN IF NOT EXISTS device_id varchar(100);
ALTER TABLE public.mobile_session ADD COLUMN IF NOT EXISTS device_type varchar(20);
COMMIT;
