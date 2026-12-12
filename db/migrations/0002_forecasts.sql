-- Phase 2: stored forecasts (for later scoring) and backtest bookkeeping. Both tenant-scoped with RLS from the start.
CREATE TABLE backtest_runs (
  id            bigserial PRIMARY KEY,
  tenant_id     uuid NOT NULL REFERENCES tenants(id),
  name          text NOT NULL,
  model_version text NOT NULL,
  window_start  timestamptz NOT NULL,
  window_end    timestamptz NOT NULL,
  params        jsonb NOT NULL DEFAULT '{}',
  metrics       jsonb,
  status        text NOT NULL CHECK (status IN ('running', 'ok', 'failed')),
  notes         text,
  created_at    timestamptz NOT NULL DEFAULT now(),
  finished_at   timestamptz
);

CREATE TABLE forecasts (
  id               bigserial PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES tenants(id),
  site_id          bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  issue_ts         timestamptz NOT NULL,         -- HRRR cycle the forecast is anchored on (obs features use stamps <= issue_ts-1h)
  lead_h           smallint NOT NULL,
  valid_ts         timestamptz NOT NULL,
  model_version    text NOT NULL,
  backtest_run_id  bigint REFERENCES backtest_runs(id) ON DELETE CASCADE,   -- NULL = live service forecast
  quantile_levels  real[] NOT NULL,
  quantiles        real[] NOT NULL,              -- ug/m3, conformal-calibrated (what the API returns)
  quantiles_raw    real[] NOT NULL,              -- ug/m3, before calibration (for before/after scoring)
  exceedance       jsonb NOT NULL,               -- {"35.5": p, "55.5": p}, from calibrated quantiles
  exceedance_raw   jsonb NOT NULL,
  obs_last         real,                         -- last observed PM2.5 used (persistence reference)
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX forecasts_uniq ON forecasts (tenant_id, site_id, issue_ts, lead_h, model_version, (coalesce(backtest_run_id, 0)));
CREATE INDEX forecasts_valid_idx ON forecasts (site_id, valid_ts);

DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['backtest_runs', 'forecasts'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format($p$CREATE POLICY tenant_isolation ON %I
        USING (tenant_id = nullif(current_setting('plume.tenant_id', true), '')::uuid)
        WITH CHECK (tenant_id = nullif(current_setting('plume.tenant_id', true), '')::uuid)$p$, t);
  END LOOP;
END $$;
GRANT SELECT, INSERT, UPDATE, DELETE ON backtest_runs, forecasts TO plume_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO plume_app;
