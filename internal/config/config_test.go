package config

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
)

var dbVars = []string{"PLUME_DB_HOST", "PLUME_DB_PORT", "PLUME_DB_NAME", "PLUME_DB_ADMIN_PASSWORD", "PLUME_DB_APP_PASSWORD",
	"PLUME_DB_ADMIN_USER", "PLUME_DB_APP_USER", "PLUME_DB_SSLMODE"}

// load runs Load in an empty project dir (no .env) with only the given variables set.
func load(t *testing.T, env map[string]string) *Config {
	t.Helper()
	for _, k := range dbVars {
		t.Setenv(k, "") // an empty variable counts as unset
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	c, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// legacyDSN is the connection string exactly as it was built before the user/sslmode settings existed.
func legacyDSN(user, pw, host, port, db string) string {
	return (&url.URL{Scheme: "postgres", User: url.UserPassword(user, pw), Host: host + ":" + port, Path: "/" + db}).String()
}

func TestDefaultsReproduceTheOldBehaviourExactly(t *testing.T) {
	c := load(t, map[string]string{"PLUME_DB_ADMIN_PASSWORD": "a p@ss/w:rd", "PLUME_DB_APP_PASSWORD": "b#?pw"})
	if c.DBAdminUser != "plume_admin" || c.DBAppUser != "plume_app" || c.DBSSLMode != "prefer" {
		t.Fatalf("defaults: admin=%q app=%q sslmode=%q", c.DBAdminUser, c.DBAppUser, c.DBSSLMode)
	}
	for role, want := range map[string]string{"admin": legacyDSN("plume_admin", "a p@ss/w:rd", "127.0.0.1", "54329", "plume"), "app": legacyDSN("plume_app", "b#?pw", "127.0.0.1", "54329", "plume")} {
		got, old := c.DSN(role), want
		g, err := pgx.ParseConfig(got)
		if err != nil {
			t.Fatal(err)
		}
		o, err := pgx.ParseConfig(old)
		if err != nil {
			t.Fatal(err)
		}
		if g.Host != o.Host || g.Port != o.Port || g.User != o.User || g.Password != o.Password || g.Database != o.Database {
			t.Errorf("%s: parsed connection differs from the legacy one: %+v vs %+v", role, g.Config.Host, o.Config.Host)
		}
		if (g.TLSConfig == nil) != (o.TLSConfig == nil) || len(g.Fallbacks) != len(o.Fallbacks) {
			t.Errorf("%s: sslmode=prefer must behave exactly like pgx's default (TLS config %v/%v, fallbacks %d/%d)", role, g.TLSConfig != nil, o.TLSConfig != nil, len(g.Fallbacks), len(o.Fallbacks))
		}
	}
}

func TestEnvOverridesUserAndSSLMode(t *testing.T) {
	c := load(t, map[string]string{"PLUME_DB_ADMIN_USER": "neondb_owner", "PLUME_DB_APP_USER": "svc_app", "PLUME_DB_SSLMODE": "require",
		"PLUME_DB_HOST": "ep-x.example.neon.tech", "PLUME_DB_PORT": "5432", "PLUME_DB_NAME": "neondb", "PLUME_DB_ADMIN_PASSWORD": "A", "PLUME_DB_APP_PASSWORD": "B"})
	for role, user := range map[string]string{"admin": "neondb_owner", "app": "svc_app"} {
		cfg, err := pgx.ParseConfig(c.DSN(role))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.User != user || cfg.Host != "ep-x.example.neon.tech" || cfg.Port != 5432 || cfg.Database != "neondb" {
			t.Errorf("%s: user=%q host=%q port=%d db=%q", role, cfg.User, cfg.Host, cfg.Port, cfg.Database)
		}
		if cfg.TLSConfig == nil || len(cfg.Fallbacks) != 0 {
			t.Errorf("%s: sslmode=require must demand TLS with no plaintext fallback (TLS=%v fallbacks=%d)", role, cfg.TLSConfig != nil, len(cfg.Fallbacks))
		}
	}
	if c.DSNFor("app", "other") == c.DSN("app") {
		t.Error("DSNFor must still switch the database")
	}
	if c.AppPassword() != "B" {
		t.Error("AppPassword accessor")
	}
}

func TestDotEnvFileIsHonouredAndBadSSLModeRejected(t *testing.T) {
	for _, k := range dbVars {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("PLUME_DB_APP_USER=from_file\nPLUME_DB_SSLMODE=verify-full\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir)
	if err != nil || c.DBAppUser != "from_file" || c.DBSSLMode != "verify-full" {
		t.Fatalf(".env values: %+v err=%v", c, err)
	}
	t.Setenv("PLUME_DB_SSLMODE", "sometimes")
	if _, err := Load(dir); err == nil {
		t.Fatal("an unknown sslmode must be rejected at load time, not silently passed to the driver")
	}
}
