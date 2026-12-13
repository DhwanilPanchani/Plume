// Command api serves the tenant REST API and manages API keys.
//
//	api serve [--addr 127.0.0.1:8090]
//	api keys create --tenant NAME --name LABEL     (prints the key ONCE; only its hash is stored)
//	api keys list   --tenant NAME
//	api keys revoke --tenant NAME --id N
//	api redeliver --tenant NAME --alert N          (retry a permanently failed webhook delivery; SSRF-guarded, audited)
//
// Tenants are created with `bin/ingest tenants add --name N`.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"time"

	"plume/internal/alerts"
	"plume/internal/api"
	"plume/internal/config"
	"plume/internal/llm"
	"plume/internal/store"
)

func logf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "%s "+format+"\n", append([]any{time.Now().UTC().Format("15:04:05")}, a...)...)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: api serve | api keys create|list|revoke (see file header)")
	}
	cmd, sub := args[0], ""
	args = args[1:]
	if cmd == "keys" && len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	root, _ := os.Getwd()
	rootF, addr := fs.String("root", root, "project root"), fs.String("addr", "127.0.0.1:8090", "listen address (keep it on localhost or behind a TLS proxy); if unset and $PORT is set (Render etc.), listens on 0.0.0.0:$PORT")
	alertF := fs.Int64("alert", 0, "alert id (redeliver)")
	tenantF, name, id := fs.String("tenant", "default", "tenant name or uuid"), fs.String("name", "", "key label"), fs.Int64("id", 0, "key id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*rootF)
	if err != nil {
		return err
	}
	*addr = listenAddr(*addr, flagSet(fs, "addr"), os.Getenv("PORT"))
	st, err := store.New(ctx, cfg.DSN("app"))
	if err != nil {
		return fmt.Errorf("connect app role: %w", err)
	}
	defer st.Pool.Close()

	switch cmd {
	case "redeliver":
		n := *alertF
		if n == 0 && fs.NArg() == 1 {
			n, _ = strconv.ParseInt(fs.Arg(0), 10, 64)
		}
		if n <= 0 {
			return errors.New("usage: api redeliver --tenant NAME --alert N")
		}
		tenant, err := resolveTenant(ctx, cfg, *tenantF)
		if err != nil {
			return err
		}
		eng := &alerts.Engine{St: st, Log: logf, HTTP: alerts.NewClient(os.Getenv("PLUME_WEBHOOK_ALLOW_PRIVATE") == "1")}
		status, err := eng.Redeliver(ctx, tenant, n, "cli")
		if err != nil {
			return err
		}
		fmt.Printf("alert %d: delivery status %s\n", n, status)
		if status != "delivered" {
			return fmt.Errorf("redelivery did not succeed (status %s); see `GET /v1/alerts` delivery_error and the audit log", status)
		}
		return nil
	case "serve":
		cl, set := llm.NewFromConfig(cfg)
		svc := &llm.Service{St: st, Set: set, Log: logf, Name: set.Model}
		if cl != nil { // a nil *Client must not become a non-nil interface
			svc.LLM = cl
		}
		logf("briefing: configured=%v kill_switch=%v caps: %d/day %d total ~$%.2f (spend guard is enforced in Postgres)", cl != nil, set.Disabled, set.MaxPerDay, set.MaxTotal, set.MaxUSD)
		// WriteTimeout leaves room for one LLM call (cold start included) plus the DB work
		srv := &http.Server{Addr: *addr, Handler: (&api.Server{St: st, Briefing: svc, AssetsDir: cfg.DemoAssets, Log: logf, Recorded: &llm.Recorded{St: st, Log: logf, Tenants: llm.ParseRecordedTenants(cfg.Get("PLUME_RECORDED_BRIEFING_TENANTS", "demo"))}, CORSOrigin: cfg.Get("PLUME_CORS_ORIGIN", "*")}).Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: set.Timeout + 30*time.Second}
		go func() {
			<-ctx.Done()
			sc, c := context.WithTimeout(context.Background(), 5*time.Second)
			defer c()
			_ = srv.Shutdown(sc)
		}()
		logf("api listening on %s (Authorization: Bearer <key>; no TLS here: keep on localhost or put a TLS proxy in front)", *addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case "keys":
		tenant, err := resolveTenant(ctx, cfg, *tenantF)
		if err != nil {
			return err
		}
		switch sub {
		case "create":
			if *name == "" {
				return errors.New("keys create needs --name")
			}
			key, k, err := st.CreateKey(ctx, tenant, *name, "cli")
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "created key id=%d name=%q. Store it now: it cannot be shown again.\n", k.ID, k.Name)
			fmt.Println(key)
		case "list":
			ks, err := st.ListKeys(ctx, tenant)
			if err != nil {
				return err
			}
			for _, k := range ks {
				state := "active"
				if k.RevokedAt != nil {
					state = "revoked"
				}
				fmt.Printf("%d\t%s\t%s...\t%s\t%s\n", k.ID, k.Name, k.Prefix, k.CreatedAt.UTC().Format(time.RFC3339), state)
			}
		case "revoke":
			if *id == 0 {
				return errors.New("keys revoke needs --id")
			}
			return st.RevokeKey(ctx, tenant, *id, "cli")
		default:
			return errors.New("usage: api keys create|list|revoke --tenant NAME")
		}
		return nil
	}
	return fmt.Errorf("unknown command %q", cmd)
}

// flagSet reports whether the flag was given explicitly on the command line.
func flagSet(fs *flag.FlagSet, name string) (set bool) {
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return
}

// listenAddr: an explicit --addr always wins; otherwise a platform-assigned $PORT means "all interfaces on that port" (the
// platform's proxy terminates TLS); otherwise the local-dev default.
func listenAddr(flagVal string, explicit bool, port string) string {
	if explicit || port == "" {
		return flagVal
	}
	return "0.0.0.0:" + port
}

func resolveTenant(ctx context.Context, cfg *config.Config, name string) (string, error) {
	conn, err := store.Connect(ctx, cfg.DSN("admin")) // tenant directory lookup needs to see all tenants
	if err != nil {
		return "", err
	}
	defer conn.Close(ctx)
	var id string
	if err := conn.QueryRow(ctx, `SELECT id::text FROM tenants WHERE name=$1 OR id::text=$1`, name).Scan(&id); err != nil {
		return "", fmt.Errorf("tenant %q not found (create it with: bin/ingest tenants add --name %s)", name, name)
	}
	return id, nil
}
