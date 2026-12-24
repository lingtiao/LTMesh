package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ltmesh/internal/identity"
	"ltmesh/internal/relay"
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
		identityPath        = flag.String("identity", "relay.identity", "relay server identity file (created if missing)")
		listenAddr          = flag.String("listen", "0.0.0.0:7779", "relay QUIC listen address")
		printKey            = flag.Bool("print-key", false, "print relay public key and exit")
		registrationTTL     = flag.Duration("registration-ttl", 90*time.Second, "node registration TTL")
		maxConnections      = flag.Int("max-connections", 1024, "maximum concurrent relay connections")
		maxRegistrations    = flag.Int("max-registrations", 4096, "maximum live node registrations")
		maxSessions         = flag.Int("max-sessions", 1024, "maximum live relay sessions")
		sessionSetupTimeout = flag.Duration("session-setup-timeout", 10*time.Second, "maximum time for target acceptance and data-stream setup")
		sessionIdleTimeout  = flag.Duration("session-idle-timeout", 2*time.Minute, "close relay sessions idle for this long")
		maxSessionBytes     = flag.Int64("max-session-bytes", 64<<20, "maximum payload bytes forwarded per relay session")
		versionFlag         = flag.Bool("version", false, "print version and exit")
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

	srv, err := relay.Listen(relay.Config{
		Identity:            id,
		ListenAddr:          *listenAddr,
		RegistrationTTL:     *registrationTTL,
		MaxConnections:      *maxConnections,
		MaxRegistrations:    *maxRegistrations,
		MaxSessions:         *maxSessions,
		SessionSetupTimeout: *sessionSetupTimeout,
		SessionIdleTimeout:  *sessionIdleTimeout,
		MaxSessionBytes:     *maxSessionBytes,
	})
	if err != nil {
		return err
	}
	defer func() {
		if err := srv.Close(); err != nil {
			log.Printf("close relay server: %v", err)
		}
	}()
	log.Printf("relay listening on %s publicKey=%s", srv.Addr(), id.PublicKeyHex())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	log.Printf("shutting down")
	return nil
}
