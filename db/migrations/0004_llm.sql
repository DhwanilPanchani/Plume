-- Phase 5: A2UI briefing. The only paid component in Plume is the RunPod serverless LLM endpoint; this table is both the
-- persisted call counter that the spend guard enforces and the per-call cost audit log.
--
-- The app role can READ its tenant's rows but cannot write the table directly: every row is created/finalised by the two
-- SECURITY DEFINER functions below, which take a global advisory lock so concurrent requests cannot jointly overshoot a cap
-- (the caps are account-wide, while rows are tenant-scoped by RLS).

CREATE TABLE llm_calls (
  id           bigserial PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES tenants(id),
  at           timestamptz NOT NULL DEFAULT now(),
  actor        text NOT NULL,
  model        text NOT NULL,
  status       text NOT NULL CHECK (status IN ('reserved','ok','upstream_error','invalid_output',
                                               'blocked_disabled','blocked_daily','blocked_total','blocked_spend')),
  counted      boolean NOT NULL,           -- true = this call was allowed to reach the paid endpoint (counts toward the caps)
  duration_ms  integer,
  est_cost_usd numeric(12,6) NOT NULL DEFAULT 0,   -- ESTIMATE (duration x configured $/s); the RunPod invoice is authoritative
  request_chars integer NOT NULL DEFAULT 0,
  error        text
);
CREATE INDEX llm_calls_tenant_idx ON llm_calls (tenant_id, id DESC);
CREATE INDEX llm_calls_counted_idx ON llm_calls (at) WHERE counted;

ALTER TABLE llm_calls ENABLE ROW LEVEL SECURITY;
ALTER TABLE llm_calls FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON llm_calls
  USING (tenant_id = nullif(current_setting('plume.tenant_id', true), '')::uuid)
  WITH CHECK (tenant_id = nullif(current_setting('plume.tenant_id', true), '')::uuid);
GRANT SELECT ON llm_calls TO plume_app;

-- Decide and record in one atomic step. Returns the row id and a verdict: 'ok' (a 'reserved' row now counts against the caps, charged
-- at the pessimistic reserve_cost until finished) or 'blocked_*' (logged, NOT counted, the caller must not call the endpoint).
CREATE FUNCTION plume_llm_reserve(p_tenant uuid, p_actor text, p_model text, p_chars int, p_disabled boolean,
                                  p_max_day int, p_max_total int, p_max_usd numeric, p_reserve_cost numeric)
RETURNS TABLE (call_id bigint, verdict text)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
DECLARE v text := 'ok'; n_day int; n_total int; spent numeric; id bigint;
BEGIN
  PERFORM pg_advisory_xact_lock(7001);
  SELECT count(*) FILTER (WHERE at >= date_trunc('day', now() AT TIME ZONE 'utc') AT TIME ZONE 'utc'), count(*), coalesce(sum(est_cost_usd), 0)
    INTO n_day, n_total, spent FROM llm_calls WHERE counted;
  IF p_disabled THEN v := 'blocked_disabled';
  ELSIF n_day >= p_max_day THEN v := 'blocked_daily';
  ELSIF n_total >= p_max_total THEN v := 'blocked_total';
  ELSIF spent + p_reserve_cost > p_max_usd THEN v := 'blocked_spend';
  END IF;
  INSERT INTO llm_calls (tenant_id, actor, model, status, counted, est_cost_usd, request_chars)
    VALUES (p_tenant, p_actor, p_model, CASE WHEN v = 'ok' THEN 'reserved' ELSE v END, v = 'ok',
            CASE WHEN v = 'ok' THEN p_reserve_cost ELSE 0 END, p_chars)
    RETURNING llm_calls.id INTO id;
  RETURN QUERY SELECT id, v;
END $$;

CREATE FUNCTION plume_llm_finish(p_tenant uuid, p_id bigint, p_status text, p_ms int, p_cost numeric, p_error text)
RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path = public, pg_temp AS $$
  UPDATE llm_calls SET status = p_status, duration_ms = p_ms, est_cost_usd = p_cost, error = nullif(left(p_error, 500), '')
   WHERE id = p_id AND tenant_id = p_tenant AND status = 'reserved' AND p_status IN ('ok','upstream_error','invalid_output') $$;

CREATE FUNCTION plume_llm_usage() RETURNS TABLE (today int, total int)
LANGUAGE sql SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT (count(*) FILTER (WHERE at >= date_trunc('day', now() AT TIME ZONE 'utc') AT TIME ZONE 'utc'))::int, count(*)::int FROM llm_calls WHERE counted $$;
REVOKE ALL ON FUNCTION plume_llm_usage() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION plume_llm_usage() TO plume_app;

REVOKE ALL ON FUNCTION plume_llm_reserve(uuid,text,text,int,boolean,int,int,numeric,numeric) FROM PUBLIC;
REVOKE ALL ON FUNCTION plume_llm_finish(uuid,bigint,text,int,numeric,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION plume_llm_reserve(uuid,text,text,int,boolean,int,int,numeric,numeric) TO plume_app;
GRANT EXECUTE ON FUNCTION plume_llm_finish(uuid,bigint,text,int,numeric,text) TO plume_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO plume_app;
