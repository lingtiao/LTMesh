package main

import (
	"context"
	"encoding/hex"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
	"ltmesh/internal/manage"
)

func runManage(configPath, identityPath string, id *identity.Identity, wintunDLL, listenAddr, stateDir, tokenFile, logFile string, autoStart, autoRestart, apiOnly bool) error {
	secret := hex.EncodeToString(id.Private)
	ring := manage.NewLogRing(2000, secret)
	sinks := []io.Writer{os.Stderr, ring}
	if logFile != "" {
		file, err := manage.OpenRotatingLog(logFile, 2<<20, 2, secret)
		if err != nil {
			return err
		}
		defer file.Close()
		sinks = append(sinks, file)
	}
	log.SetOutput(io.MultiWriter(sinks...))

	manager, err := manage.NewManager(manage.Options{
		Identity: id, IdentityPath: identityPath, ConfigPath: configPath,
		StateDir: stateDir, ListenAddr: listenAddr, TokenFile: tokenFile,
		WintunDLL: wintunDLL, Logs: ring, AutoStart: autoStart, AutoRestart: autoRestart, DisableWebUI: apiOnly,
		StartCore: func(ctx context.Context, cfg *config.Config, id *identity.Identity, dll string, report func(manage.CoreStatus)) error {
			return runCoreWithStatus(ctx, cfg, id, dll, report)
		},
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return manager.Run(ctx)
}
