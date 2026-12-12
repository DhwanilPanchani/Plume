// Package config loads settings from .env (gitignored) and the process environment. Secrets are never printed.
package config

import (
	"bufio"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Root                   string
	AirNowKey              string
	OpenAQKey              string
	DBHost, DBPort, DBName string
	DBAdminUser, DBAppUser string // login role names (defaults plume_admin / plume_app)
	DBSSLMode              string // libpq sslmode (default "prefer", pgx's own default; use "require" for hosted Postgres)
	adminPW, appPW         string
	ZarrRoot               string // rolling raster cache (local disk only)
	RawDir                 string
	RetentionDays          int
	Python                 string
	Worker                 string
	MaxDownloadMB          int
	Region                 string
	DemoAssets             string                     // baked demo raster/wind assets (static, read-only; NOT the rolling Zarr cache)
	get                    func(k, def string) string // .env + environment lookup (for optional feature settings; never log values)
}

// Get returns a setting from the environment or .env. Used for optional, non-core settings such as the LLM briefing.
func (c *Config) Get(k, def string) string {
	if c.get == nil {
		return def
	}
	return c.get(k, def)
}

func parseEnvFile(path string) map[string]string {
	m := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if k, v, ok := strings.Cut(l, "="); ok {
			m[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return m
}

// Load reads <root>/.env; real environment variables take precedence.
func Load(root string) (*Config, error) {
	file := parseEnvFile(filepath.Join(root, ".env"))
	get := func(k, def string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		if v, ok := file[k]; ok && v != "" {
			return v
		}
		return def
	}
	days, err := strconv.Atoi(get("PLUME_RETENTION_DAYS", "30"))
	if err != nil || days < 1 {
		return nil, fmt.Errorf("PLUME_RETENTION_DAYS must be a positive integer")
	}
	mb, _ := strconv.Atoi(get("PLUME_MAX_DOWNLOAD_MB", "2000")) // global per-invocation download budget (HRRR + observations); never unbounded
	if mb <= 0 {
		mb = 2000
	}
	sslmode := get("PLUME_DB_SSLMODE", "prefer")
	switch sslmode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return nil, fmt.Errorf("PLUME_DB_SSLMODE %q is not one of disable|allow|prefer|require|verify-ca|verify-full", sslmode)
	}
	return &Config{
		DBAdminUser: get("PLUME_DB_ADMIN_USER", "plume_admin"), DBAppUser: get("PLUME_DB_APP_USER", "plume_app"), DBSSLMode: sslmode,
		Root: root, AirNowKey: get("AIRNOW_API_KEY", ""), OpenAQKey: get("OPENAQ_API_KEY", ""),
		DBHost: get("PLUME_DB_HOST", "127.0.0.1"), DBPort: get("PLUME_DB_PORT", "54329"), DBName: get("PLUME_DB_NAME", "plume"),
		adminPW: get("PLUME_DB_ADMIN_PASSWORD", ""), appPW: get("PLUME_DB_APP_PASSWORD", ""),
		ZarrRoot: get("PLUME_ZARR_ROOT", filepath.Join(root, "data", "zarr", "hrrr")), RawDir: filepath.Join(root, "data", "hrrr_raw"),
		RetentionDays: days, MaxDownloadMB: mb, Region: get("PLUME_REGION", "CA-OR-WA"), DemoAssets: get("PLUME_DEMO_ASSETS", filepath.Join(root, "data", "demo_assets")),
		Python: get("PLUME_PYTHON", filepath.Join(root, ".venv", "bin", "python")),
		Worker: get("PLUME_WORKER", filepath.Join(root, "worker", "hrrr_worker.py")), get: get,
	}, nil
}

// DSN returns a connection string for role "admin" (PLUME_DB_ADMIN_USER, default plume_admin: migrations only) or "app"
// (PLUME_DB_APP_USER, default plume_app: subject to RLS). The result contains a password: never log it.
func (c *Config) DSN(role string) string {
	user, pw, db := c.DBAppUser, c.appPW, c.DBName
	if role == "admin" {
		user, pw = c.DBAdminUser, c.adminPW
	}
	return (&url.URL{Scheme: "postgres", User: url.UserPassword(user, pw), Host: c.DBHost + ":" + c.DBPort, Path: "/" + db, RawQuery: "sslmode=" + c.DBSSLMode}).String()
}

// AppPassword is the app role's password (for `ingest migrate` to set it); never log it.
func (c *Config) AppPassword() string { return c.appPW }

// DSNFor is DSN against another database name (used by tests to create scratch databases).
func (c *Config) DSNFor(role, db string) string {
	cc := *c
	cc.DBName = db
	return cc.DSN(role)
}
