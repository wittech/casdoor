-- Aligned with the inspected casdoor database: public schema, no table prefix.
-- Existing tables and data are not changed. Review before applying.
-- casdoor_user_id references public."user".id (varchar(100)), NOT user_id (bigint).
-- No FK to user.id: its uniqueness is organization-scoped and enforced by a
-- partial (owner,id) index, which is not a valid unconditional FK target.
BEGIN;
CREATE TABLE IF NOT EXISTS public.mobile_session (
    id varchar(100) PRIMARY KEY,
    token_name varchar(100),
    token_owner varchar(100),
    refresh_hash varchar(100),
    client_id varchar(100),
    casdoor_user_id varchar(100),
    auth_time bigint,
    auth_method varchar(30),
    state varchar(20),
    device_id varchar(100),
    device_type varchar(20)
);
CREATE UNIQUE INDEX IF NOT EXISTS "UQE_mobile_session_token_name" ON public.mobile_session(token_name);
CREATE UNIQUE INDEX IF NOT EXISTS "UQE_mobile_session_refresh_hash" ON public.mobile_session(refresh_hash);
CREATE INDEX IF NOT EXISTS "IDX_mobile_session_client_id" ON public.mobile_session(client_id);
CREATE TABLE IF NOT EXISTS public.mobile_wechat_binding (
    id varchar(100) PRIMARY KEY,
    organization varchar(100),
    app_id varchar(200),
    open_id varchar(200),
    union_id varchar(200),
    casdoor_user_id varchar(100),
    created_at bigint
);
CREATE INDEX IF NOT EXISTS "IDX_mobile_wechat_binding_organization" ON public.mobile_wechat_binding(organization);
CREATE INDEX IF NOT EXISTS "IDX_mobile_wechat_binding_casdoor_user_id" ON public.mobile_wechat_binding(casdoor_user_id);
CREATE TABLE IF NOT EXISTS public.mobile_binding_ticket (
    id varchar(100) PRIMARY KEY,
    client_id varchar(100),
    organization varchar(100),
    platform varchar(20),
    provider_id varchar(201),
    app_id varchar(200),
    open_id varchar(200),
    union_id varchar(200),
    expires_at bigint,
    used boolean
);
CREATE INDEX IF NOT EXISTS "IDX_mobile_binding_ticket_expires_at" ON public.mobile_binding_ticket(expires_at);
CREATE TABLE IF NOT EXISTS public.mobile_rate_limit (
    id varchar(100) PRIMARY KEY,
    attempts integer,
    expires_at bigint
);
CREATE INDEX IF NOT EXISTS "IDX_mobile_rate_limit_expires_at" ON public.mobile_rate_limit(expires_at);
COMMIT;
