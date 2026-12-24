package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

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
	})
	if err != nil {
		return err
	}
	defer server.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	return server.Close()
}
