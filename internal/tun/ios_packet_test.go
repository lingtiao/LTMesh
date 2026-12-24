//go:build linux && iostest

package tun

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func newIOSPacketPair(t *testing.T) (Device, int) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatalf("Socketpair: %v", err)
	}
	dev, err := OpenIOSPacketFD(fds[0], 1200)
	if err != nil {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
		t.Fatalf("OpenIOSPacketFD: %v", err)
	}
	t.Cleanup(func() {
		_ = dev.Close()
		_ = unix.Close(fds[1])
	})
	return dev, fds[1]
}

func TestIOSPacketReadWrite(t *testing.T) {
	dev, peer := newIOSPacketPair(t)
	packet := []byte{0x45, 0x00, 0x00, 0x14, 0x01, 0x02, 0x03, 0x04}
	if _, err := unix.Write(peer, packet); err != nil {
		t.Fatalf("write peer: %v", err)
	}
	buf := make([]byte, 2048)
	n, err := dev.ReadPacket(buf)
	if err != nil {
		t.Fatalf("ReadPacket: %v", err)
	}
	if !bytes.Equal(buf[:n], packet) {
		t.Fatalf("read = %x, want %x", buf[:n], packet)
	}
	if _, err := dev.WritePacket(packet); err != nil {
		t.Fatalf("WritePacket: %v", err)
	}
	n, err = unix.Read(peer, buf)
	if err != nil {
		t.Fatalf("read peer: %v", err)
	}
	if !bytes.Equal(buf[:n], packet) {
		t.Fatalf("peer read = %x, want %x", buf[:n], packet)
	}
}

func TestIOSPacketNonBlockingPollAndClose(t *testing.T) {
	dev, peer := newIOSPacketPair(t)
	buf := make([]byte, 2048)
	done := make(chan error, 1)
	go func() {
		_, err := dev.ReadPacket(buf)
		done <- err
	}()
	// With no peer data the non-blocking reader must poll, then deliver the
	// packet that arrives shortly after.
	time.Sleep(30 * time.Millisecond)
	packet := []byte{0x45, 0x00, 0x00, 0x00}
	if _, err := unix.Write(peer, packet); err != nil {
		t.Fatalf("write peer: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ReadPacket: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadPacket did not observe delayed packet")
	}
	if err := dev.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := dev.ReadPacket(buf); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("ReadPacket after Close = %v, want os.ErrClosed", err)
	}
	if err := dev.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestValidateIOSBuilderConfig(t *testing.T) {
	routes, mtu, err := ValidateIOSBuilderConfig(
		"10.200.0.10",
		[]string{"10.200.0.11"},
		[]string{"192.168.50.0/24"},
		1200,
	)
	if err != nil {
		t.Fatalf("ValidateIOSBuilderConfig: %v", err)
	}
	if mtu != 1200 {
		t.Fatalf("mtu = %d, want 1200", mtu)
	}
	want := map[string]bool{"10.200.0.11/32": true, "192.168.50.0/24": true}
	if len(routes) != len(want) {
		t.Fatalf("routes = %v, want %v", routes, want)
	}
	for _, route := range routes {
		if !want[route] {
			t.Fatalf("unexpected route %q in %v", route, routes)
		}
	}
	if _, _, err := ValidateIOSBuilderConfig("10.200.0.10", []string{"10.200.0.11"}, []string{"0.0.0.0/0"}, 1200); err == nil {
		t.Fatal("default route was accepted")
	}
}
