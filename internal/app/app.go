package app

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/drpcorg/nodecore/internal/outbox"
	"github.com/drpcorg/nodecore/internal/server/grpc_server"
	"github.com/drpcorg/nodecore/internal/server/health_server"
	"github.com/drpcorg/nodecore/internal/server/http_server"
	"github.com/drpcorg/nodecore/internal/server/server_ctx"

	"github.com/drpcorg/nodecore/internal/auth"
	"github.com/drpcorg/nodecore/internal/caches"
	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/dimensions"
	"github.com/drpcorg/nodecore/internal/integration"
	"github.com/drpcorg/nodecore/internal/quorum"
	"github.com/drpcorg/nodecore/internal/ratelimiter"
	"github.com/drpcorg/nodecore/internal/rating"
	"github.com/drpcorg/nodecore/internal/reload"
	"github.com/drpcorg/nodecore/internal/stats"
	"github.com/drpcorg/nodecore/internal/storages"
	"github.com/drpcorg/nodecore/internal/upstreams"
	"github.com/drpcorg/nodecore/internal/upstreams/compatible_clients"
	"github.com/drpcorg/nodecore/internal/upstreams/flow/subengine"
	"github.com/drpcorg/nodecore/pkg/pyroscope"
	"github.com/drpcorg/nodecore/pkg/utils"
	echoprometheus "github.com/labstack/echo-prometheus"
	"github.com/labstack/echo/v5"
	"github.com/rs/zerolog/log"
)

type App struct {
	ctx context.Context

	appConfig          *config.AppConfig
	statsService       stats.StatsService
	authProcessor      auth.AuthProcessor
	ratingRegistry     *rating.RatingRegistry
	cacheProcessor     caches.CacheProcessor
	outboxStorage      outbox.Storer
	upstreamSupervisor upstreams.UpstreamSupervisor
	reloader           *reload.Reloader
	hups               <-chan os.Signal

	httpServer   *http_server.EchoServer
	healthServer *http_server.EchoServer
	grpcServer   *grpc_server.GrpcServer
}

func NewApp(ctx context.Context, appConfig *config.AppConfig, hups <-chan os.Signal) (*App, error) {
	integrationResolver := integration.NewIntegrationResolver(appConfig.IntegrationConfig)

	authProcessor, err := auth.NewAuthProcessor(ctx, appConfig.AuthConfig, integrationResolver)
	if err != nil {
		return nil, fmt.Errorf("unable to create the auth processor: %w", err)
	}
	storageRegistry, err := storages.NewStorageRegistry(appConfig.AppStorages)
	if err != nil {
		return nil, fmt.Errorf("unable to create the storage registry: %w", err)
	}
	dimensionTracker := dimensions.NewGenericDimensionTracker()
	statsService := stats.NewStatsService(ctx, appConfig.StatsConfig, integrationResolver)
	rateLimitBudgetRegistry, err := ratelimiter.NewRateLimitBudgetRegistry(appConfig.RateLimit, storageRegistry)
	if err != nil {
		return nil, fmt.Errorf("unable to create the rate limit budget registry: %w", err)
	}
	compatibleClients, err := newCompatibleClients(ctx, appConfig.UpstreamConfig.CompatibleClients)
	if err != nil {
		return nil, err
	}
	upstreamFactory := upstreams.NewGenericUpstreamFactory(
		dimensionTracker,
		statsService,
		rateLimitBudgetRegistry,
		appConfig.ServerConfig.TorUrl,
		compatibleClients,
		appConfig.UpstreamConfig.Mode.IsProvider(),
	)
	upstreamSupervisor := upstreams.NewGenericUpstreamSupervisor(
		ctx,
		appConfig.UpstreamConfig,
		dimensionTracker,
		upstreamFactory,
	)
	configReloader := reload.NewReloader(config.ConfigPath(), appConfig, upstreamSupervisor)
	ratingRegistry := rating.NewRatingRegistry(upstreamSupervisor, dimensionTracker, appConfig.UpstreamConfig.ScorePolicyConfig)
	cacheProcessor, err := caches.NewGenericCacheProcessor(upstreamSupervisor, appConfig.CacheConfig, storageRegistry)
	if err != nil {
		return nil, fmt.Errorf("unable to create the cache processor: %w", err)
	}

	quorumRegistry, err := quorum.DefaultRegistry()
	if err != nil {
		return nil, fmt.Errorf("unable to load quorum provider keys: %w", err)
	}

	subEngineRegistry := subengine.NewRegistry(ctx)

	appCtx := server_ctx.NewApplicationServerContext(
		upstreamSupervisor,
		cacheProcessor,
		ratingRegistry,
		authProcessor,
		appConfig,
		storageRegistry,
		statsService,
		dimensionTracker,
		quorumRegistry,
		subEngineRegistry,
	)

	grpcServer, err := grpc_server.NewGrpcServer(appCtx)
	if err != nil {
		return nil, fmt.Errorf("unable to create grpc server: %w", err)
	}
	httpServer := http_server.NewEchoServer(http_server.NewHttpServer(appCtx), http_server.WithClientLimits(ctx))
	healthServer := http_server.NewEchoServer(health_server.NewHealthServer(upstreamSupervisor))

	outboxStorage, err := outbox.NewOutboxStorage(appConfig.StatsConfig, storageRegistry)
	if err != nil {
		return nil, fmt.Errorf("unable to create the outbox storage: %w", err)
	}
	return &App{
		ctx:                ctx,
		appConfig:          appConfig,
		ratingRegistry:     ratingRegistry,
		cacheProcessor:     cacheProcessor,
		authProcessor:      authProcessor,
		statsService:       statsService,
		upstreamSupervisor: upstreamSupervisor,
		reloader:           configReloader,
		hups:               hups,
		httpServer:         httpServer,
		healthServer:       healthServer,
		grpcServer:         grpcServer,
		outboxStorage:      outboxStorage,
	}, nil
}

// newCompatibleClients builds the process-wide client-version registry: rules seeded
// from the embedded file and refreshed from the configured url, plus the policy for
// nodes whose client cannot be probed. Nil when the check is disabled.
func newCompatibleClients(ctx context.Context, cfg *config.CompatibleClientsConfig) (*compatible_clients.Registry, error) {
	if !cfg.IsEnabled() {
		return nil, nil
	}
	seed, err := compatible_clients.Embedded()
	if err != nil {
		return nil, fmt.Errorf("unable to load the embedded compatible clients: %w", err)
	}
	rules := utils.NewReloadable(ctx, seed, cfg.Url, utils.YAML, cfg.RefreshInterval)
	return compatible_clients.NewRegistry(rules, cfg.AllowsUndetected()), nil
}

func (a *App) Start() {
	var shuttingDown atomic.Bool

	go func() {
		// the first apply is the startup one: the reloader only starts listening once it is
		// done, so a reload can never be applied first and then undone by the startup list
		a.upstreamSupervisor.StartUpstreams()
		a.reloader.Run(a.ctx, a.hups)
	}()
	go a.ratingRegistry.Start()
	a.statsService.Start(a.outboxStorage)

	go func() {
		if a.appConfig.ServerConfig.PprofPort != 0 {
			pprofServer := http.Server{
				Addr: fmt.Sprintf("localhost:%d", a.appConfig.ServerConfig.PprofPort),
			}
			log.Info().Msgf("starting pprof server on port %d", a.appConfig.ServerConfig.PprofPort)
			pprofErr := pprofServer.ListenAndServe()
			if pprofErr != nil {
				log.Error().Err(pprofErr).Msg("pprof server couldn't start")
			}
		} else {
			log.Warn().Msg("pprof server is disabled")
		}
	}()

	if a.appConfig.ServerConfig.PyroscopeConfig.Enabled {
		err := pyroscope.InitPyroscope(fmt.Sprintf("%s-namespace", config.AppName), config.AppName, a.appConfig.ServerConfig.PyroscopeConfig)
		if err != nil {
			log.Error().Err(err).Msg("error during pyroscope initialization")
		}
	}

	go func() {
		if a.appConfig.ServerConfig.MetricsPort != 0 {
			metricsEcho := echo.New()
			metricsEcho.Use(echoprometheus.NewMiddleware(config.AppName))
			metricsEcho.GET("/metrics", echoprometheus.NewHandler())

			metricsServer := http_server.NewEchoServer(metricsEcho)
			log.Info().Msgf("starting metrics server on port %d", a.appConfig.ServerConfig.MetricsPort)
			if metricsServerErr := metricsServer.Start(fmt.Sprintf(":%d", a.appConfig.ServerConfig.MetricsPort), nil); metricsServerErr != nil {
				log.Panic().Err(metricsServerErr).Msg("metrics server couldn't start")
			}
		} else {
			log.Warn().Msg("metrics server is disabled")
		}
	}()

	go func() {
		if a.appConfig.ServerConfig.HealthPort != 0 {
			log.Info().Msgf("starting health server on port %d", a.appConfig.ServerConfig.HealthPort)
			if healthServerErr := a.healthServer.Start(fmt.Sprintf(":%d", a.appConfig.ServerConfig.HealthPort), nil); healthServerErr != nil {
				if !shuttingDown.Load() {
					log.Panic().Err(healthServerErr).Msg("health server couldn't start")
				}
			}
		} else {
			log.Warn().Msg("health server is disabled")
		}
	}()

	go func() {
		log.Info().Msgf("starting http server on port %d", a.appConfig.ServerConfig.Port)
		if httpServerErr := a.httpServer.Start(fmt.Sprintf(":%d", a.appConfig.ServerConfig.Port), a.appConfig.ServerConfig.TlsConfig); httpServerErr != nil {
			if !shuttingDown.Load() {
				log.Panic().Err(httpServerErr).Msg("http server couldn't start")
			}
		}
	}()

	go func() {
		if a.grpcServer != nil {
			if grpcServerErr := a.grpcServer.Start(a.ctx); grpcServerErr != nil {
				log.Panic().Err(grpcServerErr).Msg("grpc server couldn't start")
			}
		} else {
			log.Warn().Msg("grpc server is disabled")
		}
	}()

	<-a.ctx.Done()
	shuttingDown.Store(true)
	log.Info().Msg("nodecore is shutting down")

	shutDownCtx, shutDownCtxCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutDownCtxCancel()

	err := a.httpServer.Shutdown(shutDownCtx)
	if err != nil {
		log.Error().Err(err).Msg("http server couldn't stop gracefully")
	} else {
		log.Info().Msg("http server stopped gracefully")
	}
	err = a.healthServer.Shutdown(shutDownCtx)
	if err != nil {
		log.Error().Err(err).Msg("health server couldn't stop gracefully")
	} else {
		log.Info().Msg("health server stopped gracefully")
	}

	err = a.statsService.Stop(shutDownCtx)
	if err != nil {
		log.Error().Err(err).Msg("stats service couldn't stop gracefully")
	}
}
