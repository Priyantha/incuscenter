// Command incuscenter runs the self-hosted vCenter-inspired multi-host Incus management server.
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"incuscenter/internal/alerts"
	"incuscenter/internal/api"
	"incuscenter/internal/auth"
	"incuscenter/internal/collector"
	"incuscenter/internal/config"
	"incuscenter/internal/crypto"
	"incuscenter/internal/db"
	"incuscenter/internal/ha"
	"incuscenter/internal/migrate"
	"incuscenter/internal/notifications"
	"incuscenter/internal/sysbackup"
	"incuscenter/web"
)

func main() {
	listenFlag := flag.String("listen", "", "HTTP listen address (overrides INCUSCENTER_LISTEN, default 127.0.0.1:8080)")
	dataDirFlag := flag.String("data-dir", "", "Directory for SQLite database and master key (overrides INCUSCENTER_DATA_DIR, default ./data)")
	dbDriverFlag := flag.String("db-driver", "", "Database backend: sqlite (default) or postgres (overrides INCUSCENTER_DB_DRIVER)")
	dbDSNFlag := flag.String("db-dsn", "", "PostgreSQL connection URI when --db-driver=postgres (overrides INCUSCENTER_DB_DSN)")
	demoFlag := flag.Bool("demo", false, "Seed simulated demo hosts on startup (overrides INCUSCENTER_DEMO, default false)")
	demoOSFlag := flag.String("demo-os", "", "Simulated OS for demo hosts: ubuntu, debian, or incusos (overrides INCUSCENTER_DEMO_OS)")
	mode := flag.String("control-plane", os.Getenv("INCUSCENTER_CONTROL_PLANE"), "standalone (default) or active_standby")
	flag.Parse()
	if *mode == "" {
		*mode = "standalone"
	}

	visited := map[string]bool{}
	flag.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})
	if visited["data-dir"] && *dataDirFlag != "" {
		_ = os.Setenv("INCUSCENTER_DATA_DIR", *dataDirFlag)
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if visited["listen"] && *listenFlag != "" {
		cfg.ListenAddr = *listenFlag
	}
	if visited["db-driver"] && *dbDriverFlag != "" {
		cfg.DBDriver = *dbDriverFlag
	}
	if visited["db-dsn"] && *dbDSNFlag != "" {
		cfg.DBDSN = *dbDSNFlag
	}
	if visited["demo"] {
		cfg.EnableDemoSeed = *demoFlag
	}
	if visited["demo-os"] && *demoOSFlag != "" {
		cfg.DemoOS = *demoOSFlag
	}

	slot, err := ha.AcquireSlot(context.Background(), *mode, cfg.DBDriver, cfg.DBPath, cfg.DBDSN)
	if err != nil {
		log.Fatal(err)
	}
	defer slot.Close()
	sqlDB, err := db.OpenWithDriver(cfg.DBDriver, cfg.DBPath, cfg.DBDSN)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer sqlDB.Close()

	vault, err := crypto.NewVault(cfg.MasterKey)
	if err != nil {
		log.Fatalf("init vault: %v", err)
	}

	authSvc := auth.NewService(sqlDB, cfg.SessionTTL, cfg.CookieSecure)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var haCoord *ha.Coordinator
	if *mode == "active_standby" {
		haCoord = ha.NewCoordinator(sqlDB, os.Getenv("INCUSCENTER_NODE_ID"), os.Getenv("INCUSCENTER_PUBLIC_URL"), api.BuildVersion, cfg.DBDriver, 15*time.Second)
		haCoord.Start(ctx)
	}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !slot.Valid() {
					log.Print("lost control-plane slot")
					stop()
					return
				}
			}
		}
	}()

	// Optional non-interactive admin bootstrap via environment variables.
	if (haCoord == nil || haCoord.IsLeader()) && cfg.BootstrapAdmin != "" && cfg.BootstrapPass != "" {
		if has, err := authSvc.HasUsers(ctx); err == nil && !has {
			if _, err := authSvc.CreateUser(ctx, cfg.BootstrapAdmin, "Administrator", cfg.BootstrapPass, auth.RoleAdmin); err != nil {
				log.Printf("bootstrap admin warning: %v", err)
			} else {
				log.Printf("bootstrapped initial admin user %q", cfg.BootstrapAdmin)
			}
		}
	}

	col := collector.NewManager(sqlDB, vault, cfg.PollInterval, cfg.MetricRetention)
	col.SetDemoOS(cfg.DemoOS)
	if (haCoord == nil || haCoord.IsLeader()) && cfg.EnableDemoSeed {
		if err := col.SeedDemoHosts(ctx); err != nil {
			log.Printf("seed demo hosts warning: %v", err)
		}
	}

	alertEval := alerts.NewEvaluator(sqlDB)
	if err := alertEval.SeedDefaultRules(ctx); err != nil {
		log.Printf("seed alert rules warning: %v", err)
	}

	replSched := migrate.NewReplicationScheduler(sqlDB, col)

	sysBackupMgr := sysbackup.NewManager(sqlDB, vault)

	apiSrv := api.NewServer(sqlDB, vault, authSvc, col, alertEval, replSched, sysBackupMgr, cfg.StaticDevOrigin, web.DistFS())
	apiSrv.SetControlSlot(slot)
	apiSrv.SetHACoordinator(haCoord)

	notifEng := apiSrv.NotifEngine()

	alertEval.SetOnAlert(func(cbCtx context.Context, ev alerts.Event) {
		cat := "alerts"
		if ev.RuleID == "rule-host-down" {
			cat = "host_health"
		}
		title := ev.RuleName
		if title == "" {
			title = "Alert " + ev.Status
		}
		if ev.Status == "resolved" {
			title = "Resolved: " + title
		}
		_ = notifEng.Notify(cbCtx, notifications.EventInput{
			Category:     cat,
			Severity:     ev.Severity,
			Title:        title,
			Message:      ev.Message,
			HostID:       ev.HostID,
			ResourceType: "alert",
			ResourceName: ev.TargetName,
		})
	})
	startWorkers := func(ctx context.Context) {
		go col.Start(ctx)
		go func() {
			ticker := time.NewTicker(cfg.PollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if snaps, err := col.GetAllSnapshots(ctx); err == nil {
						alertEval.Evaluate(ctx, snaps)
					}
				}
			}
		}()

		go replSched.Start(ctx)
		go sysBackupMgr.Start(ctx)
		go apiSrv.ReconcileInterruptedTasks(ctx)
		apiSrv.StartContinuousDRS(ctx)
		apiSrv.StartStorageDRS(ctx)
		apiSrv.StartV010AutonomousSchedulers(ctx)
		go notifEng.Start(ctx)
		go apiSrv.BillingEngine().Start(ctx, col.GetAllSnapshots)
		go apiSrv.FederationEngine().Start(ctx, apiSrv.BuildLocalManifest)
	}
	if haCoord == nil {
		startWorkers(ctx)
	} else {
		go haCoord.RunWorkers(ctx, startWorkers)
	}
	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}

	go func() {
		dbLabel := cfg.DBPath
		if cfg.DBDriver == "postgres" || cfg.DBDriver == "postgresql" || cfg.DBDriver == "pg" || cfg.DBDriver == "pgx" {
			dbLabel = "postgres:" + db.MaskDSN(cfg.DBDSN)
		}
		log.Printf("IncusCenter listening on http://%s (db=%s, demo_seed=%t, demo_os=%s)", cfg.ListenAddr, dbLabel, cfg.EnableDemoSeed, cfg.DemoOS)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down IncusCenter...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
}
