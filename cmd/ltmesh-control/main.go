package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"ltmesh/internal/control"
	"ltmesh/internal/identity"
	"ltmesh/internal/version"
)

func main() {
	if err := run(); err != nil {
		log.Printf("%v", err)
		os.Exit(1)
	}
}

func run() error {
	identityPath := flag.String("identity", "control.identity", "control service Ed25519 identity file (created if missing)")
	configPath := flag.String("config", "control.json", "control service JSON configuration file")
	statePath := flag.String("state", "control-state.json", "persistent IPAM/member lease state file")
	listenAddr := flag.String("listen", "0.0.0.0:7780", "control service UDP listen address")
	adminListen := flag.String("admin-listen", "127.0.0.1:7782", "control admin HTTP listen address; empty disables admin")
	adminTokenFile := flag.String("admin-token-file", "", "control admin token file (default: control-management.token beside state)")
	advertiseControl := flag.String("advertise-control", "", "public control host:port embedded in join links (required to create invites)")
	advertiseRelay := flag.String("advertise-relay", "", "public relay host:port embedded in join links")
	advertiseRelayKey := flag.String("advertise-relay-key", "", "relay public key embedded in join links")
	advertiseRendezvous := flag.String("advertise-rendezvous", "", "public rendezvous host:port embedded in join links")
	advertiseServerKey := flag.String("advertise-server-key", "", "rendezvous public key embedded in join links")
	advertiseForceRelay := flag.Bool("advertise-force-relay", false, "require clients from join links to force relay (default: prefer direct, fall back to relay)")
	printKey := flag.Bool("print-key", false, "print public key and exit")
	versionFlag := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *versionFlag {
		fmt.Println(version.Version)
		return nil
	}

	id, err := identity.LoadOrCreate(*identityPath)
	if err != nil {
		return fmt.Errorf("load identity: %w", err)
	}
	if *printKey {
		fmt.Println(id.PublicKeyHex())
		return nil
	}
	if *configPath == "" {
		return errors.New("--config is required")
	}
	cfg, err := control.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	server, err := control.Listen(*cfg, control.Options{
		Identity:   id,
		ListenAddr: *listenAddr,
		StatePath:  *statePath,
		ConfigPath: *configPath,
	})
	if err != nil {
		return err
	}
	defer server.Close()
	var admin *control.AdminServer
	if *adminListen != "" {
		tokenFile := *adminTokenFile
		if tokenFile == "" {
			tokenFile = filepath.Join(filepath.Dir(*statePath), "control-management.token")
		}
		token, err := control.LoadOrCreateAdminToken(tokenFile)
		if err != nil {
			return err
		}
		admin, err = server.StartAdmin(control.AdminOptions{
			ListenAddr: *adminListen, Token: token,
			PublicControl: *advertiseControl,
			Relay:         *advertiseRelay, RelayKey: *advertiseRelayKey,
			Rendezvous: *advertiseRendezvous, ServerKey: *advertiseServerKey,
			ForceRelay: *advertiseForceRelay,
		})
		if err != nil {
			return err
		}
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = admin.Close(shutdownCtx)
		}()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	return server.Close()
}
