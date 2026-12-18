package main

import (
	"context"
	"errors"
	"flag"
	"os"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/transport/grpc"
	"github.com/go-kratos/kratos/v2/transport/http"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/xuanyiying/smart-park/pkg/database"
	"github.com/xuanyiying/smart-park/pkg/lock"

	v1 "github.com/xuanyiying/smart-park/api/billing/v1"
	"github.com/xuanyiying/smart-park/internal/billing/biz"
	"github.com/xuanyiying/smart-park/internal/billing/data"
	"github.com/xuanyiying/smart-park/internal/billing/data/ent"
	"github.com/xuanyiying/smart-park/internal/billing/service"
	"github.com/xuanyiying/smart-park/pkg/config"
	"github.com/xuanyiying/smart-park/pkg/metrics"
	"github.com/xuanyiying/smart-park/pkg/tenant"
	"github.com/xuanyiying/smart-park/pkg/trace"
)

var (
	flagconf string
)

func init() {
	flag.StringVar(&flagconf, "conf", "../../configs/billing.yaml", "config path")
}

func newApp(logger log.Logger, gs *grpc.Server, hs *http.Server) *kratos.App {
	return kratos.New(
		kratos.Name("billing"),
		kratos.Logger(logger),
		kratos.Server(gs, hs),
	)
}

func main() {
	flag.Parse()

	logger := log.NewStdLogger(os.Stdout)
	logHelper := log.NewHelper(logger)

	// Load configuration
	cfg, err := config.Load(flagconf)
	if err != nil {
		logHelper.Errorf("failed to load config: %v", err)
		os.Exit(1)
	}

	// Initialize tracing
	traceCfg := &trace.Config{
		Enabled:     cfg.Telemetry.Enabled,
		ServiceName: cfg.Telemetry.ServiceName,
		Endpoint:    cfg.Telemetry.Endpoint,
		SampleRate:  cfg.Telemetry.SampleRate,
	}
	tracerProvider, err := trace.NewTracerProvider(traceCfg)
	if err != nil {
		logHelper.Errorf("failed to initialize tracer: %v", err)
		// Don't exit, just log the error
	} else {
		logHelper.Info("tracing initialized successfully")
		defer tracerProvider.Shutdown(context.Background())
	}

	// Connect to database with read-write separation
	dbCfg := &database.RWConfig{
		Primary: struct {
			Source string
		}{
			Source: cfg.Database.Source,
		},
		Replica: struct {
			Source string
		}{
			Source: cfg.Database.Source,
		},
	}
	dbManager, err := database.NewDBManager(dbCfg)
	if err != nil {
		logHelper.Errorf("failed to connect database: %v", err)
		os.Exit(1)
	}
	defer dbManager.Close()

	// Connect to database using ent
	dbClient, err := ent.Open("postgres", cfg.Database.Source)
	if err != nil {
		logHelper.Errorf("failed to connect database: %v", err)
		os.Exit(1)
	}
	defer dbClient.Close()

	// Scope every query and mutation to the tenant carried by the request
	// context. Without this, a repository that forgets to filter by tenant
	// silently returns and rewrites other tenants' billing rules.
	tenant.ApplyTenantScoping(dbClient, data.TenantScopes(), data.TenantTypes())

	// Run migrations
	if err := dbClient.Schema.Create(context.Background()); err != nil {
		logHelper.Errorf("failed to migrate database: %v", err)
		os.Exit(1)
	}

	// Initialize data layer
	dataLayer, cleanup, err := data.NewData(dbClient, logger)
	if err != nil {
		logHelper.Errorf("failed to initialize data layer: %v", err)
		os.Exit(1)
	}
	defer cleanup()

	// Initialize repositories
	billingRepo := data.NewBillingRuleRepo(dataLayer)
	auditRepo := data.NewAuditLogRepo(dataLayer)
	appealRepo := data.NewAppealTicketRepo(dataLayer)

	// Redis-backed distributed lock serializes the per-lot audit hash chain.
	// A Redis outage degrades gracefully: auditing is disabled rather than
	// blocking fee calculation at the exit gate.
	var auditLock lock.LockRepo
	redisClient := redis.NewClient(&redis.Options{
		Addr:     cfg.Redis.Addr,
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
	})
	if err := redisClient.Ping(context.Background()).Err(); err != nil {
		logHelper.Warnf("failed to connect Redis: audit hash chain will be disabled: %v", err)
		redisClient.Close()
	} else {
		auditLock = lock.NewRedisLockRepo(redisClient, logger, "smart-park:billing")
		defer redisClient.Close()
		logHelper.Info("redis client connected; audit hash chain enabled")
	}

	// Seed billing rules for the configured parking lot, if any.
	//
	// Rules used to be attached to a hard-coded lot id on every boot, which meant real
	// deployments silently ran on the engine's hard-coded fallback tariff. Operators opt
	// in by configuring billing.seed_lot_id; otherwise seeding is skipped.
	seedLotID := uuid.Nil
	if cfg.Billing.SeedLotID != "" {
		parsed, err := uuid.Parse(cfg.Billing.SeedLotID)
		if err != nil {
			logHelper.Errorf("invalid billing.seed_lot_id %q: %v", cfg.Billing.SeedLotID, err)
			os.Exit(1)
		}
		seedLotID = parsed
	}
	if err := billingRepo.SeedData(context.Background(), seedLotID); err != nil {
		if errors.Is(err, data.ErrSeedLotNotConfigured) {
			logHelper.Info("billing rule seeding skipped: no billing.seed_lot_id configured")
		} else {
			logHelper.Errorf("failed to seed billing rules: %v", err)
			// Don't exit, just log the error
		}
	}

	// Initialize business logic. Auditing is enabled only when Redis is
	// reachable (auditLock != nil); WithAudit otherwise leaves it disabled so
	// the core fee engine keeps working without infrastructure.
	billingUseCase := biz.NewBillingUseCase(
		billingRepo,
		logger,
		cfg.Holidays,
		biz.WithAudit(auditRepo, auditLock),
	)

	// The appeal workflow reuses the audit repository to build frozen evidence
	// packages. It is available whenever auditing is enabled.
	appealUseCase := biz.NewAppealUseCase(auditRepo, appealRepo, logger)

	// Initialize gRPC service
	billingSvc := service.NewBillingService(billingUseCase, logger, service.WithAppeal(appealUseCase))

	// Create gRPC server
	gs := grpc.NewServer(
		grpc.Address(":9002"),
	)

	// Create HTTP server
	hs := http.NewServer(
		http.Address(":8002"),
	)

	// Register services
	v1.RegisterBillingServiceServer(gs, billingSvc)
	v1.RegisterBillingServiceHTTPServer(hs, billingSvc)

	// Register Prometheus metrics endpoint
	hs.HandlePrefix("/metrics", metrics.NewHandler())

	// Start application
	app := newApp(logger, gs, hs)
	if err := app.Run(); err != nil {
		logHelper.Error(err)
	}
}
