package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"emosup/backend/internal/client"
	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/handler"
	"emosup/backend/internal/scheduler"
	"emosup/backend/internal/service"
	"emosup/backend/internal/store"
)

type App struct {
	server    *http.Server
	store     *store.FileStore
	tuner     *service.Tuner
	scheduler *scheduler.Manager
	upgrade   *service.UpgradeService
	restart   chan string
	addr      string
	frontend  string
	dataRoot  string
}

func New() (_ *App, err error) {
	// Production default: quiet Gin logs unless user overrides GIN_MODE.
	if strings.TrimSpace(os.Getenv("GIN_MODE")) == "" {
		gin.SetMode(gin.ReleaseMode)
	}

	dataRoot := resolveDataRoot()
	fileStore := store.NewFileStore(dataRoot)
	if err := fileStore.Init(); err != nil {
		return nil, err
	}

	defer func() {
		if err != nil {
			_ = fileStore.Close()
		}
	}()

	configService := service.NewConfigService(fileStore)
	authService := service.NewAuthService(fileStore)
	if err := authService.EnsureBootstrap(); err != nil {
		return nil, fmt.Errorf("bootstrap auth: %w", err)
	}

	openListClient := client.NewHTTPOpenListClient()
	emosClient := client.NewHTTPEmosClient()
	openListService := service.NewOpenListService(fileStore, openListClient)
	localService := service.NewLocalService(fileStore)
	emosService := service.NewEmosService(fileStore, emosClient)
	matchService := service.NewMatchService()
	scanService := service.NewScanService(fileStore, openListService, localService, emosService, matchService)

	taskService := service.NewTaskService(fileStore, openListClient)
	eventBus := eventbus.New()
	tuner := service.NewTuner(fileStore)
	downloadExecutor := service.NewDownloadExecutor(taskService, openListClient, eventBus, tuner)
	uploadExecutor := service.NewUploadExecutor(taskService, emosClient, eventBus, tuner)
	tmdbClient := client.NewTMDBClient()

	qbClient := client.NewHTTPQBittorrentClient()
	qbittorrentService := service.NewQBittorrentService(fileStore, qbClient, localService, scanService)
	cacheService := service.NewCacheService(fileStore)

	// Load full config from store (not redacted) for scheduler settings.
	cfg, err := fileStore.LoadConfig()
	if err != nil {
		return nil, err
	}

	manager := scheduler.NewManager(
		taskService,
		downloadExecutor,
		uploadExecutor,
		time.Duration(cfg.Worker.PollIntervalSeconds)*time.Second,
		cfg.Worker.MaxConcurrency,
		eventBus,
		tuner,
	)

	restart := make(chan string, 1)
	upgrade := service.NewUpgradeService(restart)
	frontendDist := findFrontendDistDir()
	router := handler.NewRouter(handler.RouterDependencies{
		Health:       handler.NewHealthHandler(),
		Auth:         handler.NewAuthHandler(authService),
		System:       handler.NewSystemHandler(manager, fileStore),
		Config:       handler.NewConfigHandler(configService),
		OpenList:     handler.NewOpenListHandler(openListService),
		Local:        handler.NewLocalHandler(localService),
		Emos:         handler.NewEmosHandler(emosService),
		Events:       handler.NewEventsHandler(eventBus),
		TMDB:         handler.NewTMDBHandler(tmdbClient, fileStore),
		Proxy:        handler.NewProxyHandler(fileStore, openListClient),
		Scan:         handler.NewScanHandler(scanService),
		Task:         handler.NewTaskHandler(taskService),
		QBittorrent:  handler.NewQBittorrentHandler(qbittorrentService),
		Cache:        handler.NewCacheHandler(cacheService),
		Upgrade:      handler.NewUpgradeHandler(upgrade),
		FrontendDist: frontendDist,
	})

	host := strings.TrimSpace(cfg.Server.Host)
	if envHost := strings.TrimSpace(os.Getenv("EMOSUP_HOST")); envHost != "" {
		host = envHost
	}
	if host == "" {
		host = "0.0.0.0"
	}

	port := cfg.Server.Port
	if envPort := os.Getenv("EMOSUP_PORT"); envPort != "" {
		if p, err := strconv.Atoi(envPort); err == nil && p > 0 {
			port = p
		}
	}

	addr := fmt.Sprintf("%s:%d", host, port)
	server := &http.Server{
		Addr:              addr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	return &App{
		server:    server,
		store:     fileStore,
		tuner:     tuner,
		scheduler: manager,
		upgrade:   upgrade,
		restart:   restart,
		addr:      addr,
		frontend:  frontendDist,
		dataRoot:  dataRoot,
	}, nil
}

// Run owns the listener, background workers and store for one server lifetime.
// A non-empty path requests an in-place exec after all resources are released.
func (a *App) Run(parent context.Context) (next string, err error) {
	defer func() { err = errors.Join(err, a.store.Close()) }()
	defer a.upgrade.Stop()
	ln, err := net.Listen("tcp", a.addr)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(parent)
	a.server.BaseContext = func(net.Listener) context.Context { return ctx }
	var workers sync.WaitGroup
	workers.Add(2)
	go func() { defer workers.Done(); a.scheduler.Start(ctx) }()
	go func() { defer workers.Done(); a.tuner.Run(ctx) }()

	served := make(chan error, 1)
	go func() { served <- a.server.Serve(ln) }()
	log.Printf("listening on http://%s  data=%s  frontend=%s", ln.Addr(), a.dataRoot, a.frontendOrNone())
	select {
	case <-parent.Done():
	case next = <-a.restart:
	case err = <-served:
	}
	cancel()
	drain, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if shutdownErr := a.server.Shutdown(drain); shutdownErr != nil {
		_ = a.server.Close()
		workers.Wait()
		return "", shutdownErr
	}
	workers.Wait()
	if err == nil {
		err = <-served
	}
	if !errors.Is(err, http.ErrServerClosed) {
		return "", err
	}
	if parent.Err() != nil {
		return "", nil
	}
	return next, nil
}

func (a *App) frontendOrNone() string {
	if strings.TrimSpace(a.frontend) == "" {
		return "(not found — API only)"
	}
	return a.frontend
}
