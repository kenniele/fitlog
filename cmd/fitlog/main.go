package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"fitlog/internal/applehealth"
	"fitlog/internal/auth"
	"fitlog/internal/bot"
	"fitlog/internal/chatgpt"
	"fitlog/internal/config"
	"fitlog/internal/controlcenter"
	"fitlog/internal/domain"
	"fitlog/internal/fatsecret"
	"fitlog/internal/mcpauth"
	"fitlog/internal/mcpserver"
	"fitlog/internal/motionlab"
	"fitlog/internal/motionreport"
	"fitlog/internal/observability"
	"fitlog/internal/obsidian"
	"fitlog/internal/providersync"
	"fitlog/internal/server"
	"fitlog/internal/storage"
	"fitlog/internal/training"
	"fitlog/internal/weightadvice"
	"fitlog/internal/whoop"
	"fitlog/migrations"
)

func main() {
	root := &cobra.Command{
		Use:   "fitlog",
		Short: "Personal Telegram assistant for health, nutrition, and reading",
	}
	root.AddCommand(serverCmd(), migrateCmd(), demoSeedCmd(), fatSecretBackfillCmd(), whoopBackfillCmd())

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func migrateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "migrate",
		Short: "Apply pending database migrations",
		RunE: func(cmd *cobra.Command, _ []string) error {
			databaseURL := os.Getenv("DATABASE_URL")
			if databaseURL == "" {
				return errors.New("DATABASE_URL is required")
			}
			if err := migrations.Up(cmd.Context(), databaseURL); err != nil {
				return fmt.Errorf("migrate: %w", err)
			}
			return nil
		},
	}
}

func demoSeedCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "demo-seed",
		Short: "Insert missing deterministic Control Center demo data",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return fmt.Errorf("config: %w", err)
			}
			ownerID, err := cfg.DashboardOwner()
			if err != nil {
				return err
			}
			loc, err := cfg.Location()
			if err != nil {
				return err
			}
			pool, err := storage.NewPool(cmd.Context(), cfg.DatabaseURL)
			if err != nil {
				return fmt.Errorf("db: %w", err)
			}
			defer pool.Close()

			result, err := controlcenter.SeedDemo(
				cmd.Context(), controlcenter.NewRepository(pool), ownerID, time.Now(), loc,
			)
			if err != nil {
				return fmt.Errorf("seed demo: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(),
				"processed %d demo days; inserted %d workouts, %d recovery, %d sleep, %d nutrition, %d body measurements\n",
				result.Days, result.WorkoutSessions, result.RecoveryEntries, result.SleepEntries,
				result.NutritionEntries, result.BodyMeasurements,
			)
			return nil
		},
	}
}

func serverCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "server",
		Short: "Run the Telegram bot + OAuth callback HTTP server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd.Context())
		},
	}
}

func run(parent context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	logger := observability.NewLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	loc, err := cfg.Location()
	if err != nil {
		return err
	}
	ownerID, err := cfg.DashboardOwner()
	if err != nil {
		return err
	}
	publicBaseURL, err := cfg.BaseURL()
	if err != nil {
		return err
	}

	ctx, cancel := signal.NotifyContext(parent, syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	// DB
	pool, err := storage.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	defer pool.Close()
	controlCenterRepo := controlcenter.NewRepository(pool)
	var mcpHandler, mcpOAuth http.Handler
	var mcpAuth *mcpauth.Server
	if cfg.MCPEnabled {
		mcpAuth, err = mcpauth.NewServer(mcpauth.Config{
			BaseURL: publicBaseURL, OwnerID: ownerID,
			ClientID: cfg.MCPClientID, ClientSecret: cfg.MCPClientSecret,
			LoginToken: cfg.MCPLoginToken, RedirectURIs: cfg.MCPRedirectURIs, HostedRedirectURIs: cfg.MCPHostedRedirectURIs,
			AllowWrites: cfg.MCPAllowWrites,
		}, pool, logger)
		if err != nil {
			return fmt.Errorf("MCP configuration: %w", err)
		}
		mcpHandler = mcpAuth.Protect(mcpserver.NewHandler(controlCenterRepo, mcpserver.Options{
			OwnerID: ownerID, Location: loc, Logger: logger, CanWrite: mcpauth.CanWrite, ResolveOwner: mcpauth.OwnerID,
			EstimatedTDEE: cfg.NutritionEstimatedTDEE,
		}))
		mcpOAuth = mcpAuth.Routes()
	}

	// Crypto + token store
	cipher, err := auth.NewCipherFromBase64(cfg.TokenEncryptionKey)
	if err != nil {
		return fmt.Errorf("cipher: %w", err)
	}
	articleCipher, err := auth.NewDerivedCipherFromBase64(cfg.TokenEncryptionKey, "obsidian-article-links")
	if err != nil {
		return fmt.Errorf("article cipher: %w", err)
	}
	tokenStore := auth.NewTokenStore(storage.NewTokensRepo(pool), cipher)

	// Whoop OAuth config
	oauthCfg := whoop.NewOAuthConfig(cfg.WhoopClientID, cfg.WhoopClientSecret, cfg.WhoopRedirectURI, nil)

	// FatSecret
	fsProvider := fatsecret.NewTokenProvider(tokenStore, cfg.FatSecretConsumerKey, cfg.FatSecretConsumerSecret,
		cfg.FatSecretAccessToken, cfg.FatSecretAccessSecret, logger)
	fsReports := fatsecret.NewUseCase(fsProvider, loc, fatsecret.ReportOptions{EstimatedTDEE: cfg.NutritionEstimatedTDEE})
	articleReports := obsidian.NewUseCase(cfg.ObsidianArticlesPath, articleCipher)

	// OAuth state store
	states := server.NewStateStore()
	fsOAuthClient := fatsecret.NewOAuthClient(cfg.FatSecretConsumerKey, cfg.FatSecretConsumerSecret,
		publicBaseURL+"/oauth/fatsecret/callback", nil)
	fsOAuth := server.NewFatSecretOAuth(fsOAuthClient, tokenStore, logger)

	// Bot
	whoopProvider := whoop.NewOAuthProvider(tokenStore, oauthCfg, logger)
	whoopGate := providersync.NewGate()
	whoopReports := providersync.SerializeWhoopReports(whoopGate, whoop.NewUseCase(whoopProvider, loc))
	trainingRepo := storage.NewTrainingRepo(pool)
	trainingReports := training.NewUseCase(trainingRepo)
	providerSync, err := providersync.NewWorker(providersync.Config{
		OwnerID: ownerID, Location: loc,
		Interval: cfg.ProviderSyncInterval, LookbackDays: cfg.ProviderSyncLookbackDays,
		FatSecretAuthorized: cfg.FatSecretStorageAuthorized,
	}, whoopProvider, fsProvider, controlCenterRepo, whoopGate, logger)
	if err != nil {
		return fmt.Errorf("provider sync: %w", err)
	}
	appleHealth := applehealth.NewStore(pool)
	deps := bot.Deps{
		AppleHealth:   appleHealth,
		Whoop:         whoopReports,
		FatSecret:     fsReports,
		Articles:      articleReports,
		PublicBaseURL: publicBaseURL,
		OAuthConfig:   oauthCfg,
		States:        states,
		FatSecretAuth: fsOAuth,
		Training:      trainingReports,
		WeightReport:  weightadvice.New(trainingRepo, controlCenterRepo, loc),
		ExportTraining: func(ctx context.Context, userID int64, format string) ([]byte, error) {
			settings, err := controlCenterRepo.Settings(ctx, userID, loc.String())
			if err != nil {
				return nil, err
			}
			exportLocation, err := time.LoadLocation(settings.Timezone)
			if err != nil {
				return nil, err
			}
			service := controlcenter.NewService(controlCenterRepo, userID, exportLocation)
			return service.ExportSessions(ctx, controlcenter.Pagination{}, format)
		},
		WorkoutChannelIDs: cfg.WorkoutChannels(),
		Location:          loc,
		Logger:            logger,
	}
	var motionReporter motionlab.ReportFunc
	if cfg.ChatGPTCredentials != "" {
		plan := chatgpt.New(cfg.ChatGPTCredentials, cfg.ChatGPTModel, ownerID)
		deps.WeightModel = plan
		motionReporter = (motionreport.Generator{OwnerID: ownerID, Plan: plan}).Generate
	}
	if mcpAuth != nil {
		deps.MCP = mcpAuth
	}
	tb, err := bot.New(cfg.TelegramBotToken, ownerID, deps) //nolint:contextcheck // telebot HandlerFunc has no inheritable context.Context; handlers create their own.
	if err != nil {
		return fmt.Errorf("bot: %w", err)
	}
	fsOAuth.SetNotifier(tb)

	// HTTP server (OAuth callback + healthz). Bot doubles as Notifier.
	cb := server.NewCallbackHandler(oauthCfg, states, tokenStore, tb, logger)
	articleHandler := obsidian.NewHandler(articleReports, logger)
	var motion *motionlab.Service
	var motionDone chan struct{}
	if root := os.Getenv("MOTION_LAB_ROOT"); root != "" {
		motion, err = motionlab.New(pool, root, motionReporter)
		if err != nil {
			return fmt.Errorf("motion lab: %w", err)
		}
		motionDone = make(chan struct{})
		go func() { defer close(motionDone); motion.Run(ctx) }()
	}
	// Share the refresh gate with sync and Telegram: WHOOP rotates its refresh token.
	coachActivities := func(ctx context.Context, window domain.TimeRange) ([]domain.Workout, error) {
		var workouts []domain.Workout
		err := whoopGate.Do(ctx, func() error {
			client, err := whoopProvider.Client(ctx)
			if err != nil {
				return err
			}
			workouts, err = client.Workouts(ctx, window, 25)
			return err
		})
		return workouts, err
	}
	controlCenterAPI := controlcenter.NewHandler(
		controlCenterRepo, ownerID, cfg.DashboardToken, loc,
		controlcenter.WithEstimatedTDEE(cfg.NutritionEstimatedTDEE),
		controlcenter.WithAppleHealth(appleHealth), controlcenter.WithMotionLab(motion),
		controlcenter.WithCoachSources(fsProvider.FoodEntriesForDay, coachActivities),
	)
	httpSrv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           server.RouterWithMCP(cb, fsOAuth, pool, articleHandler, controlCenterAPI, mcpHandler, mcpOAuth),
		ReadHeaderTimeout: 5 * time.Second,
	}

	// Start HTTP server.
	httpErr := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", cfg.HTTPAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			httpErr <- err
		}
		close(httpErr)
	}()

	// Run provider synchronization independently from Telegram polling. The
	// shared WHOOP gate above protects rotating refresh tokens.
	providerSyncDone := make(chan struct{})
	go func() {
		defer close(providerSyncDone)
		providerSync.Run(ctx)
	}()

	// Start bot (blocks until ctx cancel).
	botDone := make(chan struct{})
	go func() {
		defer close(botDone)
		logger.Info("telebot starting")
		tb.Start(ctx)
		logger.Info("telebot stopped")
	}()

	// Wait for shutdown signal or fatal HTTP error.
	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-httpErr:
		if err != nil {
			logger.Error("http server failed", "err", err)
		}
		cancel()
	}

	// Bot stops on ctx cancel; wait for it.
	<-botDone
	<-providerSyncDone
	if motionDone != nil {
		<-motionDone
	}

	// HTTP graceful shutdown.
	// Graceful shutdown needs a fresh ctx: the parent is already cancelled here.
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutCancel()
	if err := httpSrv.Shutdown(shutCtx); err != nil { //nolint:contextcheck // intentional fresh ctx, see above.
		logger.Warn("http shutdown", "err", err)
	}

	logger.Info("bye")
	return nil
}
