-- Phase 1 schema. Tenant isolation via row-level security from day one.
-- Roles: plume_admin (owner, runs migrations), plume_app (ingest/API; NO bypassrls, subject to RLS).
CREATE EXTENSION IF NOT EXISTS postgis;

DO $$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'plume_app') THEN
    CREATE ROLE plume_app LOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
END $$;

CREATE TABLE tenants (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name       text NOT NULL UNIQUE,
  created_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO tenants (name) VALUES ('default');

CREATE TABLE sites (
  id          bigserial PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES tenants(id),
  name        text NOT NULL,
  lat         double precision NOT NULL CHECK (lat BETWEEN -90 AND 90),
  lon         double precision NOT NULL CHECK (lon BETWEEN -180 AND 180),
  geom        geography(Point, 4326) GENERATED ALWAYS AS (ST_SetSRID(ST_MakePoint(lon, lat), 4326)::geography) STORED,
  source      text NOT NULL CHECK (source IN ('airnow', 'openaq')),
  external_id text NOT NULL,                       -- AirNow AQS code / OpenAQ sensor id
  active      boolean NOT NULL DEFAULT true,
  created_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, source, external_id)
);
CREATE INDEX sites_geom_gix ON sites USING gist (geom);

CREATE TABLE observations (
  tenant_id uuid NOT NULL REFERENCES tenants(id),
  site_id   bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  ts        timestamptz NOT NULL,                  -- start of the hour, UTC (AirNow convention)
  pm25      real,                                  -- ug/m3, NULL = missing/invalid
  source    text NOT NULL,
  PRIMARY KEY (site_id, ts, source)
);
CREATE INDEX observations_ts_idx ON observations (ts);

-- Model-run bookkeeping. HRRR is public, tenant-independent reference data: no RLS here.
CREATE TABLE hrrr_runs (
  run_ts       timestamptz NOT NULL,
  lead_h       smallint NOT NULL,
  region       text NOT NULL,
  zarr_path    text,                               -- rolling cache; may be deleted by retention
  unit_scale   double precision NOT NULL,          -- multiplier applied to MASSDEN (1 or 1e9)
  corrected    boolean NOT NULL,                   -- true when the magnitude heuristic fired
  stored_max   double precision,                   -- max of raw MASSDEN as stored, evidence for the heuristic
  bytes        bigint NOT NULL DEFAULT 0,
  status       text NOT NULL CHECK (status IN ('ok', 'failed', 'quarantined')),
  detail       text,
  ingested_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (run_ts, lead_h, region)
);

CREATE TABLE hrrr_features (
  tenant_id        uuid NOT NULL REFERENCES tenants(id),
  site_id          bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  run_ts           timestamptz NOT NULL,
  lead_h           smallint NOT NULL,
  smoke_sfc        real,       -- near-surface smoke, ug/m3 (unit-normalised), nearest grid cell
  smoke_sfc_mean3  real,       -- 3x3 neighbourhood mean
  smoke_sfc_max3   real,       -- 3x3 neighbourhood max
  smoke_col        real,       -- column smoke, mg/m2
  wind_u           real,       -- 10 m, m/s
  wind_v           real,
  corrected        boolean NOT NULL,
  PRIMARY KEY (site_id, run_ts, lead_h)
);

CREATE TABLE ingest_log (        -- idempotent "have we done this unit of work" ledger (catch-up mode)
  kind       text NOT NULL,      -- 'obs-day'
  key        text NOT NULL,      -- e.g. airnow|2021-08-10
  status     text NOT NULL,
  detail     text,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (kind, key)
);

CREATE TABLE ingest_checks (     -- sentinel cross-check results, one row per batch
  id         bigserial PRIMARY KEY,
  checked_at timestamptz NOT NULL DEFAULT now(),
  batch      text NOT NULL,
  sentinel   text,
  status     text NOT NULL CHECK (status IN ('ok', 'implausible', 'unavailable')),
  detail     text
);

-- Row-level security. Policy keys on the session setting plume.tenant_id, set per transaction by the app.
-- FORCE makes the table owner subject to RLS too; only superusers / BYPASSRLS roles skip it.
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['sites', 'observations', 'hrrr_features'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format($p$CREATE POLICY tenant_isolation ON %I
        USING (tenant_id = nullif(current_setting('plume.tenant_id', true), '')::uuid)
        WITH CHECK (tenant_id = nullif(current_setting('plume.tenant_id', true), '')::uuid)$p$, t);
  END LOOP;
END $$;
-- tenants: an app session may only see its own tenant row
ALTER TABLE tenants ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenants FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_self ON tenants USING (id = nullif(current_setting('plume.tenant_id', true), '')::uuid);

GRANT USAGE ON SCHEMA public TO plume_app;
GRANT SELECT ON tenants TO plume_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON sites, observations, hrrr_features TO plume_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON hrrr_runs, ingest_log TO plume_app;
GRANT SELECT, INSERT ON ingest_checks TO plume_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO plume_app;
