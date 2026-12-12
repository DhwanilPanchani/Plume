-- Phase 3: API keys, webhook config, alert rules, alerts (log of record) and audit log. All tenant-scoped with RLS from the start.

-- API keys: only a SHA-256 of the key is stored (keys are 256-bit random, so an unsalted fast hash is adequate).
CREATE TABLE api_keys (
  id          bigserial PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES tenants(id),
  name        text NOT NULL,
  prefix      text NOT NULL,                 -- first chars of the key, to recognise it in listings
  key_hash    text NOT NULL UNIQUE,
  created_at  timestamptz NOT NULL DEFAULT now(),
  revoked_at  timestamptz
);

CREATE TABLE webhooks (
  tenant_id   uuid PRIMARY KEY REFERENCES tenants(id),
  url         text NOT NULL,
  secret      text NOT NULL,                 -- HMAC-SHA256 signing key for deliveries (needed in clear to sign)
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE alert_rules (
  id             bigserial PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES tenants(id),
  site_id        bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  name           text NOT NULL,
  threshold      real NOT NULL,              -- PM2.5 ug/m3; must be a threshold the forecaster emits (35.5, 55.5)
  lead_h         smallint NOT NULL CHECK (lead_h IN (1, 3, 6, 12)),
  min_prob       real NOT NULL CHECK (min_prob > 0 AND min_prob <= 1),
  rearm_hours    integer NOT NULL DEFAULT 12 CHECK (rearm_hours >= 1),   -- re-notify at most this often while the condition persists
  enabled        boolean NOT NULL DEFAULT true,
  -- dedup state, owned by the alert engine
  firing         boolean NOT NULL DEFAULT false,
  last_fired_at  timestamptz,
  last_eval_issue timestamptz,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alert_rules_site_idx ON alert_rules (site_id);

CREATE TABLE alerts (
  id           bigserial PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES tenants(id),
  rule_id      bigint NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
  site_id      bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  issue_ts     timestamptz NOT NULL,
  valid_ts     timestamptz NOT NULL,
  lead_h       smallint NOT NULL,
  threshold    real NOT NULL,
  prob         real NOT NULL,
  min_prob     real NOT NULL,
  model_version text,
  payload      jsonb NOT NULL,
  status       text NOT NULL CHECK (status IN ('pending', 'delivered', 'failed', 'no_webhook')),
  attempts     integer NOT NULL DEFAULT 0,
  last_error   text,
  fired_at     timestamptz NOT NULL DEFAULT now(),
  delivered_at timestamptz
);
CREATE INDEX alerts_tenant_idx ON alerts (tenant_id, fired_at DESC);

CREATE TABLE audit_log (
  id          bigserial PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES tenants(id),
  at          timestamptz NOT NULL DEFAULT now(),
  actor       text NOT NULL,                 -- "key:<id>:<name>" (one API key = one actor), or "system"/"cli"
  action      text NOT NULL,
  entity      text NOT NULL,
  entity_id   text,
  detail      jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX audit_tenant_idx ON audit_log (tenant_id, id DESC);

DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['api_keys', 'webhooks', 'alert_rules', 'alerts', 'audit_log'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format($p$CREATE POLICY tenant_isolation ON %I
        USING (tenant_id = nullif(current_setting('plume.tenant_id', true), '')::uuid)
        WITH CHECK (tenant_id = nullif(current_setting('plume.tenant_id', true), '')::uuid)$p$, t);
  END LOOP;
END $$;

GRANT SELECT, INSERT, UPDATE, DELETE ON webhooks, alert_rules, alerts TO plume_app;
GRANT SELECT, INSERT, UPDATE ON api_keys TO plume_app;      -- no DELETE: keys are revoked, not erased
GRANT SELECT, INSERT ON audit_log TO plume_app;             -- append-only for the application role
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO plume_app;

-- The API must resolve a key to its tenant BEFORE it knows the tenant, so it cannot go through RLS. This narrow SECURITY DEFINER
-- function (runs as the migration owner) is the only way the app role reads across tenants, and it returns one row for one hash.
CREATE FUNCTION plume_auth_key(h text) RETURNS TABLE (key_id bigint, tenant_id uuid, key_name text)
LANGUAGE sql SECURITY DEFINER SET search_path = public, pg_temp AS
$$ SELECT id, tenant_id, name FROM api_keys WHERE key_hash = h AND revoked_at IS NULL $$;
REVOKE ALL ON FUNCTION plume_auth_key(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION plume_auth_key(text) TO plume_app;
