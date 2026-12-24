package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"ltmesh/internal/identity"
	"ltmesh/internal/rendezvous"
	"ltmesh/internal/version"
)

func main() {
	if err := run(); err != nil {
		log.Printf("%v", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		identityPath = flag.String("identity", "server.identity", "rendezvous server identity file (created if missing)")
		listenAddr   = flag.String("listen", "0.0.0.0:7778", "rendezvous QUIC listen address")
		printKey     = flag.Bool("print-key", false, "print server public key and exit")
		versionFlag  = flag.Bool("version", false, "print version and exit")
	)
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

	srv, err := rendezvous.Listen(rendezvous.Config{
		Identity:   id,
		ListenAddr: *listenAddr,
	})
	if err != nil {
		return err
	}
	defer func() {
		if err := srv.Close(); err != nil {
			log.Printf("close rendezvous server: %v", err)
		}
	}()
	log.Printf("rendezvous listening on %s publicKey=%s", srv.Addr(), id.PublicKeyHex())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	log.Printf("shutting down")
	return nil
}
