package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"media-indexer/internal/anilist"
	"media-indexer/internal/config"
	"media-indexer/internal/db"
	"media-indexer/internal/provider"
	"media-indexer/internal/scanner"
	"media-indexer/internal/tmdb"
	"media-indexer/internal/web"
)

func openBrowser(targetURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
	case "darwin":
		cmd = exec.Command("open", targetURL)
	default:
		cmd = exec.Command("xdg-open", targetURL)
	}
	_ = cmd.Start()
}

func main() {
	configPath := flag.String("config", config.DefaultConfigPath, "Pfad zur Konfigurationsdatei")
	noBrowser := flag.Bool("no-browser", false, "Browser beim Start nicht automatisch öffnen")
	multiUser := flag.Bool("multi-user", false, "Multi-User-Modus mit Profil-Wechsler aktivieren")
	flag.Parse()

	cfg, exists, err := config.Load(*configPath)
	if err != nil {
		fmt.Printf("Warnung: Konfiguration konnte nicht geladen werden (%v). Öffne Setup in der Weboberfläche.\n", err)
		cfg = config.Config{}
	}

	var (
		mediaRepo *db.MediaRepository
		libRepo   *db.LibraryRepository
	)
	if exists && cfg.IsConfigured() {
		sqlDB, dbErr := db.Open(cfg.DBPath)
		if dbErr != nil {
			fmt.Printf("Warnung: Datenbank '%s' konnte nicht geöffnet werden (%v). Bitte in der Weboberfläche korrigieren.\n", cfg.DBPath, dbErr)
		} else {
			mediaRepo = db.NewMediaRepository(sqlDB)
			libRepo = db.NewLibraryRepository(sqlDB)
		}
	}

	registry := provider.NewRegistry(
		provider.NewAniListProvider(anilist.NewClient()),
		provider.NewTMDBProvider(tmdb.NewClient()),
		provider.NewLocalVideoProvider(),
		provider.NewLocalGalleryProvider(),
		provider.NewLocalGameProvider(),
	)

	var webSrv *web.Server
	scanSvc := scanner.NewService(registry, mediaRepo, libRepo, func() config.Config {
		if webSrv != nil {
			return webSrv.ConfigSnapshot()
		}
		return cfg
	})

	webSrv, err = web.NewServer(*configPath, cfg, mediaRepo, libRepo, registry, scanSvc, web.ServerOptions{
		MultiUser: *multiUser,
	})
	if err != nil {
		fmt.Printf("Fehler beim Initialisieren der Weboberfläche: %v\n", err)
		if mediaRepo != nil {
			_ = mediaRepo.Close()
		}
		os.Exit(1)
	}
	defer func() {
		_ = webSrv.Close()
	}()

	listenAddr := cfg.EffectiveListenAddr()
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		fmt.Printf("Fehler: Konnte Port %s nicht öffnen (%v). Läuft das Programm bereits?\n", listenAddr, err)
		os.Exit(1)
	}

	httpSrv := &http.Server{Handler: webSrv.Handler()}
	go func() {
		if serveErr := httpSrv.Serve(listener); serveErr != nil && serveErr != http.ErrServerClosed {
			fmt.Printf("Serverfehler: %v\n", serveErr)
		}
	}()

	targetURL := "http://" + listener.Addr().String()
	modeLabel := "Single-User"
	if *multiUser {
		modeLabel = "Multi-User"
	}
	fmt.Printf("Media Indexer bereit unter %s (Konfiguration: %s, Modus: %s)\n", targetURL, *configPath, modeLabel)
	if !*noBrowser {
		openBrowser(targetURL)
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	select {
	case <-webSrv.ShutdownChan():
	case <-sigChan:
		fmt.Println("\nShutdown-Signal empfangen...")
	}

	scanSvc.CancelScan()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
	fmt.Println("Media Indexer beendet.")
}
