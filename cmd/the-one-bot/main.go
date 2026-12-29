package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/bot"
	"github.com/vldslvshvchk/The-One-Bot/internal/config"
	"github.com/vldslvshvchk/The-One-Bot/internal/logutil"
	"github.com/vldslvshvchk/The-One-Bot/internal/modules/netwatch"
	"github.com/vldslvshvchk/The-One-Bot/internal/modules/services"
	"github.com/vldslvshvchk/The-One-Bot/internal/modules/system"
	"github.com/vldslvshvchk/The-One-Bot/internal/modules/updater"
	"github.com/vldslvshvchk/The-One-Bot/internal/modules/vpn"
	"github.com/vldslvshvchk/The-One-Bot/internal/ndmc"
	"github.com/vldslvshvchk/The-One-Bot/internal/netroute"
	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

// Version is set at build time via -ldflags "-X main.Version=...".
var Version = "dev"

func main() {
	configPath := flag.String("config", "/opt/the-one-bot/config.env", "path to config.env")
	flag.Parse()

	sub := "run"
	if flag.NArg() > 0 {
		sub = flag.Arg(0)
	}

	switch sub {
	case "version":
		fmt.Println(Version)
		return

	case "check":
		cfg, err := config.Load(*configPath)
		if err != nil {
			log.Fatalf("config error: %v", err)
		}
		if err := cfg.Validate(); err != nil {
			log.Fatalf("config invalid: %v", err)
		}
		tg, err := telegram.New(telegram.Options{
			Token:       cfg.BotToken,
			APIURL:      cfg.APIURL,
			DisableIPv6: cfg.DisableIPv6,
			ProxyURL:    cfg.ProxyURL,
			Timeout:     15 * time.Second,
		})
		if err != nil {
			log.Fatalf("telegram init error: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		label, me, err := selectWorkingRoute(ctx, tg, cfg)
		if err != nil {
			log.Fatalf("route check failed: %v", err)
		}
		fmt.Printf("OK: @%s (id=%d), route=%s, version=%s\n", me.Username, me.ID, label, Version)
		return

	case "run":
		if err := run(*configPath); err != nil {
			log.Fatalf("fatal: %v", err)
		}

	default:
		fmt.Fprintf(os.Stderr, "usage: the-one-bot [-config path] [run|check|version]\n")
		os.Exit(2)
	}
}

func selectWorkingRoute(ctx context.Context, tg *telegram.Client, cfg config.Config) (string, telegram.User, error) {
	if tg.HasProxy() {
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		me, err := tg.GetMe(probeCtx)
		if err != nil {
			return "", telegram.User{}, fmt.Errorf("proxy check failed: %w", err)
		}
		return "proxy", me, nil
	}

	candidates := netroute.DiscoverCandidates(ctx, cfg.RouteMode, cfg.FWMark, cfg.Interfaces)
	if len(candidates) == 0 {
		return "", telegram.User{}, errors.New("no outbound route candidates found")
	}

	prev := tg.CurrentRoute()
	var lastErr error
	for _, r := range candidates {
		tg.SetRoute(r)
		probeCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
		me, err := tg.GetMe(probeCtx)
		cancel()
		if err == nil {
			return r.Label(), me, nil
		}
		// Wrong token (401) still proves connectivity; do not keep cycling routes.
		var apiErr *telegram.APIError
		if errors.As(err, &apiErr) && apiErr.Code == 401 {
			return r.Label(), telegram.User{}, err
		}
		lastErr = err
		log.Printf("route probe %s failed: %v", r.Label(), err)
	}
	// Restore the previously active route when all probes fail transiently.
	tg.SetRoute(prev)
	return "", telegram.User{}, fmt.Errorf("no working Telegram route (last error: %w)", lastErr)
}

func run(configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	tg, err := telegram.New(telegram.Options{
		Token:       cfg.BotToken,
		APIURL:      cfg.APIURL,
		DisableIPv6: cfg.DisableIPv6,
		ProxyURL:    cfg.ProxyURL,
		Timeout:     45 * time.Second,
	})
	if err != nil {
		return err
	}

	ndmcClient := ndmc.New(cfg.NDMCPath)

	if rotated, err := logutil.RotateIfNeeded(cfg.LogPath, logutil.DefaultMaxBytes); err != nil {
		log.Printf("log rotate error: %v", err)
	} else if rotated {
		log.Printf("log rotated: %s", cfg.LogPath)
	}

	tzCtx, tzCancel := context.WithTimeout(context.Background(), 5*time.Second)
	loc, tzSrc := ndmcClient.DetectLocation(tzCtx)
	tzCancel()
	if loc != nil {
		time.Local = loc
	}
	log.Printf("timezone: %s (source=%s)", time.Now().Format("MST -07:00"), tzSrc)

	routerLabel := strings.TrimSpace(cfg.RouterName)
	if routerLabel == "" {
		infoCtx, infoCancel := context.WithTimeout(context.Background(), 5*time.Second)
		ver := ndmcClient.ReadVersionInfo(infoCtx)
		infoCancel()
		switch {
		case ver.Model != "":
			routerLabel = ver.Model
		case ver.Hostname != "":
			routerLabel = ver.Hostname
		}
	}

	redactToken := func(s string) string {
		if cfg.BotToken == "" {
			return s
		}
		return strings.ReplaceAll(s, cfg.BotToken, "<REDACTED>")
	}

	var modules []bot.Module
	var sysMod *system.Module
	if cfg.HasModule("system") {
		sysMod = system.New(ndmcClient, cfg.DiskPath)
		sysState, err := system.NewState(cfg.DataDir)
		if err != nil {
			return fmt.Errorf("init system state: %w", err)
		}
		sysMod.SetState(sysState)
		sysMod.SetLogSource(cfg.LogPath, redactToken)
		sysMod.SetRouteInfo(tg.RouteLabel)
		modules = append(modules, sysMod)
	}
	if cfg.HasModule("netwatch") {
		nw, err := netwatch.New(ndmcClient, netwatch.Config{
			DataDir:         cfg.DataDir,
			PollInterval:    time.Duration(cfg.NetPollInterval) * time.Second,
			OfflineDebounce: time.Duration(cfg.NetOfflineDebounce) * time.Second,
			Notify:          cfg.NetNotify,
			HistoryLimit:    cfg.NetHistoryLimit,
		})
		if err != nil {
			return fmt.Errorf("init netwatch: %w", err)
		}
		modules = append(modules, nw)
	}
	if cfg.VPNEnabled {
		vm, err := vpn.New(ndmcClient, vpn.Config{
			DataDir:      cfg.DataDir,
			PollInterval: time.Duration(cfg.VPNPollInterval) * time.Second,
			Debounce:     time.Duration(cfg.VPNDebounce) * time.Second,
		})
		if err != nil {
			return fmt.Errorf("init vpn: %w", err)
		}
		modules = append(modules, vm)
	}
	if cfg.ServicesEnabled {
		modules = append(modules, services.New(services.DefaultServices()))
	}
	if cfg.UpdateEnabled {
		up, err := updater.New(updater.Config{
			Repo:          cfg.UpdateRepo,
			CurrentVer:    Version,
			DataDir:       cfg.DataDir,
			LogPath:       cfg.LogPath,
			CheckInterval: time.Duration(cfg.UpdateCheckInterval) * time.Hour,
			DisableIPv6:   cfg.DisableIPv6,
			ProxyURL:      cfg.ProxyURL,
			GetRoute:      tg.CurrentRoute,
		})
		if err != nil {
			return fmt.Errorf("init updater: %w", err)
		}
		modules = append(modules, up)
	}

	if len(modules) == 0 {
		return fmt.Errorf("no modules enabled (check ENABLED_MODULES)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if rotated, err := logutil.RotateIfNeeded(cfg.LogPath, logutil.DefaultMaxBytes); err != nil {
					log.Printf("log rotate error: %v", err)
				} else if rotated {
					log.Printf("log rotated: %s", cfg.LogPath)
				}
			}
		}
	}()

	b := bot.New(tg, cfg.ChatID, Version, modules)
	b.SetRouterLabel(routerLabel)
	if sysMod != nil {
		sysMod.SetBackupSources(configPath, cfg.DataDir, b)
	}
	b.SetRouteSelector(func(probeCtx context.Context) (string, error) {
		label, _, err := selectWorkingRoute(probeCtx, tg, cfg)
		return label, err
	})
	return b.Run(ctx)
}
