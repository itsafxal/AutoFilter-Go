package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strconv"
	"syscall"

	"github.com/itsafxal/AutoFilter-Go/internal/app"
	"github.com/itsafxal/AutoFilter-Go/internal/config"
	"github.com/itsafxal/AutoFilter-Go/internal/logging"
	adminPlugin "github.com/itsafxal/AutoFilter-Go/plugins/admin"
	"github.com/itsafxal/AutoFilter-Go/plugins/autodelete"
	"github.com/itsafxal/AutoFilter-Go/plugins/autofilter"
	batchPlugin "github.com/itsafxal/AutoFilter-Go/plugins/batch"
	"github.com/itsafxal/AutoFilter-Go/plugins/botstats"
	broadcastPlugin "github.com/itsafxal/AutoFilter-Go/plugins/broadcast"
	"github.com/itsafxal/AutoFilter-Go/plugins/caption"
	"github.com/itsafxal/AutoFilter-Go/plugins/channel"
	"github.com/itsafxal/AutoFilter-Go/plugins/cmds"
	"github.com/itsafxal/AutoFilter-Go/plugins/delivery"
	"github.com/itsafxal/AutoFilter-Go/plugins/fsub"
	"github.com/itsafxal/AutoFilter-Go/plugins/gfilter"
	"github.com/itsafxal/AutoFilter-Go/plugins/index"
	"github.com/itsafxal/AutoFilter-Go/plugins/info"
	"github.com/itsafxal/AutoFilter-Go/plugins/latest"
	"github.com/itsafxal/AutoFilter-Go/plugins/lifecycle"
	linkPlugin "github.com/itsafxal/AutoFilter-Go/plugins/link"
	"github.com/itsafxal/AutoFilter-Go/plugins/ping"
	settingsPlugin "github.com/itsafxal/AutoFilter-Go/plugins/settings"
	"github.com/itsafxal/AutoFilter-Go/plugins/start"
	streamPlugin "github.com/itsafxal/AutoFilter-Go/plugins/stream"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
		os.Exit(1)
	}
}

func initRuntimeTuning(logger *slog.Logger) {
	// 1. GC tuning: trigger collection at 60% heap growth if GOGC is not explicitly defined
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(60)
	}

	// 2. Memory limit: default to 512 MiB if GOMEMLIMIT is not explicitly set
	if os.Getenv("GOMEMLIMIT") == "" {
		memLimitMB := 512
		if raw := os.Getenv("MAX_MEMORY_MB"); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				memLimitMB = parsed
			}
		}
		debug.SetMemoryLimit(int64(memLimitMB) * 1024 * 1024)
		if logger != nil {
			logger.Info("configured runtime memory limit for low-spec VPS protection",
				"limit_mb", memLimitMB,
				"gogc", 60,
			)
		}
	}

	// 3. CPU concurrency: throttle max CPU cores if specified
	if rawCPU := os.Getenv("MAX_CPU_CORES"); rawCPU != "" {
		if cores, err := strconv.Atoi(rawCPU); err == nil && cores > 0 {
			runtime.GOMAXPROCS(cores)
			if logger != nil {
				logger.Info("configured runtime CPU core limit", "max_cores", cores)
			}
		}
	}
}

func run() error {
	// 1. Initial logger for bootstrapping
	bootstrapLogger := logging.NewLogger(config.LogLevelInfo, os.Stdout)
	initRuntimeTuning(bootstrapLogger)
	bootstrapLogger.Info("starting bot application initialization...")

	// 2. Load and validate environment configuration
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return fmt.Errorf("configuration validation failure: %w", err)
	}

	// 3. Configure application logger with validated log level
	logger := logging.NewLogger(cfg.LogLevel, os.Stdout)
	logger.Info("configuration loaded successfully",
		"owner_id", cfg.OwnerID,
		"admins_count", len(cfg.Admins),
		"log_level", string(cfg.LogLevel),
		"bot_token", cfg.MaskedToken(),
		"app_id", cfg.AppID,
		"app_hash", cfg.MaskedAppHash(),
	)

	// 4. Initialize application container
	application, err := app.New(cfg, logger)
	if err != nil {
		return fmt.Errorf("application initialization failure: %w", err)
	}

	// 5. Explicit compile-time plugin registration
	logger.Info("registering core plugins...")
	err = application.RegisterPlugins(
		start.New(application.AppContext),
		cmds.New(application.AppContext),
		ping.New(application.AppContext),
		info.New(application.AppContext),
		delivery.New(application.AppContext),
		autofilter.New(application.AppContext),
		fsub.New(application.AppContext, application.FSubService),
		caption.New(application.AppContext),
		latest.New(application.AppContext),
		autodelete.New(application.AppContext, application.AutoDeleteService),
		streamPlugin.New(application.AppContext),
		channel.New(application.AppContext),
		index.New(application.AppContext),
		botstats.New(application.AppContext),
		gfilter.New(application.AppContext),
		batchPlugin.New(application.AppContext),
		broadcastPlugin.New(application.AppContext, application.BroadcastService),
		lifecycle.New(application.AppContext),
		settingsPlugin.New(application.AppContext),
		adminPlugin.New(application.AppContext),
		linkPlugin.New(application.AppContext),
	)
	if err != nil {
		return fmt.Errorf("plugin registration failure: %w", err)
	}

	// 6. Setup signal notification context for graceful shutdown
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	// 7. Run application
	logger.Info("application ready, starting services...")
	if err := application.Run(ctx); err != nil {
		return fmt.Errorf("application runtime error: %w", err)
	}

	logger.Info("application stopped cleanly")
	return nil
}
