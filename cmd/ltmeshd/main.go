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
	"time"

	"ltmesh/internal/identity"
	"ltmesh/internal/tun"
	"ltmesh/internal/tunnel"
)

func main() {
	var (
		identityPath = flag.String("identity", "identity.json", "device identity file (created if missing)")
		name         = flag.String("name", hostname(), "node display name")
		listenAddr   = flag.String("listen", "0.0.0.0:7777", "QUIC listen address for server mode")
		connectAddr  = flag.String("connect", "", "remote QUIC address; non-empty enables client mode")
		peerKeyHex   = flag.String("peer-key", "", "pinned peer Ed25519 public key (64 hex chars)")
		tunName      = flag.String("tun", "ltmesh0", "Linux TUN interface name")
		localIP      = flag.String("local-ip", "", "local virtual IPv4 address, for example 10.200.0.1")
		peerIP       = flag.String("peer-ip", "", "peer virtual IPv4 address, for example 10.200.0.2")
		mtu          = flag.Int("mtu", 1200, "TUN MTU")
		printKey     = flag.Bool("print-key", false, "print public key and exit")
	)
	flag.Parse()

	id, err := identity.LoadOrCreate(*identityPath)
	if err != nil {
		fatalf("load identity: %v", err)
	}
	if *printKey {
		fmt.Println(id.PublicKeyHex())
		return
	}
	if *peerKeyHex == "" {
		fatalf("--peer-key is required (exchange public keys with --print-key first)")
	}
	peerKey, err := identity.ParsePublicKey(*peerKeyHex)
	if err != nil {
		fatalf("invalid --peer-key: %v", err)
	}
	if *localIP == "" || *peerIP == "" {
		fatalf("--local-ip and --peer-ip are required")
	}

	dev, err := tun.Open(tun.Config{Name: *tunName, LocalIP: *localIP, PeerIP: *peerIP, MTU: *mtu})
	if err != nil {
		fatalf("open TUN: %v", err)
	}
	defer dev.Close()
	log.Printf("TUN ready name=%s local=%s peer=%s mtu=%d", dev.Name(), *localIP, *peerIP, dev.MTU())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	linkCfg := tunnel.Config{Identity: id, PeerKey: peerKey}
	var link *tunnel.Link
	if *connectAddr != "" {
		linkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		link, err = tunnel.Dial(linkCtx, *connectAddr, linkCfg)
		cancel()
		if err != nil {
			fatalf("dial: %v", err)
		}
	} else {
		ln, err := tunnel.Listen(*listenAddr, linkCfg)
		if err != nil {
			fatalf("listen: %v", err)
		}
		defer ln.Close()
		log.Printf("listening on %s publicKey=%s", ln.Addr(), id.PublicKeyHex())
		link, err = ln.Accept(ctx)
		if err != nil {
			fatalf("accept: %v", err)
		}
	}
	defer link.Close()
	log.Printf("peer connected name=%s remote=%s localKey=%s peerKey=%s", *name, link.RemoteAddr(), link.LocalKey(), link.RemoteKey())

	errCh := make(chan error, 2)
	go func() { errCh <- tunToLink(ctx, dev, link) }()
	go func() { errCh <- linkToTun(ctx, dev, link) }()

	select {
	case <-ctx.Done():
		log.Printf("shutting down")
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("forwarding stopped: %v", err)
		}
	}
}

func tunToLink(ctx context.Context, dev tun.Device, link *tunnel.Link) error {
	buf := make([]byte, dev.MTU()+256)
	for {
		n, err := dev.ReadPacket(buf)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("read TUN: %w", err)
		}
		if n == 0 {
			continue
		}
		if err := link.SendDatagram(buf[:n]); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// A single oversized/failed datagram must not kill the link.
			log.Printf("drop outgoing packet (%d bytes): %v", n, err)
		}
	}
}

func linkToTun(ctx context.Context, dev tun.Device, link *tunnel.Link) error {
	for {
		packet, err := link.ReceiveDatagram(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if len(packet) == 0 {
			continue
		}
		if _, err := dev.WritePacket(packet); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("write TUN: %w", err)
		}
	}
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "ltmesh"
	}
	return h
}

func fatalf(format string, args ...any) {
	log.Printf(format, args...)
	os.Exit(1)
}
