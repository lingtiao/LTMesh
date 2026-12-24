//go:build android || (linux && androidtest)

package tun

import (
	"net"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestValidateAndroidBuilderConfig(t *testing.T) {
	routes, mtu, err := ValidateAndroidBuilderConfig("10.200.0.10", []string{"10.200.0.11"}, []string{"192.168.2.0/24", "10.200.0.11/32"}, 1200)
	if err != nil {
		t.Fatal(err)
	}
	if mtu != 1200 || len(routes) != 2 || routes[0] != "10.200.0.11/32" || routes[1] != "192.168.2.0/24" {
		t.Fatalf("routes=%v mtu=%d", routes, mtu)
	}
	if _, _, err := ValidateAndroidBuilderConfig("10.200.0.10", nil, []string{"0.0.0.0/0"}, 1200); err == nil {
		t.Fatal("default route accepted")
	}
	if _, _, err := ValidateAndroidBuilderConfig("10.200.0.10", []string{"not-an-ip"}, nil, 1200); err == nil {
		t.Fatal("invalid peer IP accepted")
	}
}

func TestAndroidFDPacketReadWriteClose(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Skipf("socketpair unavailable: %v", err)
	}
	defer unix.Close(fds[1])
	dev, err := OpenAndroidFD(fds[0], 1200)
	if err != nil {
		t.Fatal(err)
	}
	packet := []byte{0x45, 0, 0, 20, 0, 0, 0, 0, 64, 17, 0, 0, 10, 200, 0, 10, 10, 200, 0, 11}
	if _, err := unix.Write(fds[1], packet); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := dev.ReadPacket(buf)
	if err != nil || n != len(packet) || string(buf[:n]) != string(packet) {
		t.Fatalf("read n=%d err=%v", n, err)
	}
	if _, err := dev.WritePacket(packet); err != nil {
		t.Fatal(err)
	}
	n, err = unix.Read(fds[1], buf)
	if err != nil || n != len(packet) {
		t.Fatalf("peer read n=%d err=%v", n, err)
	}
	if err := dev.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := dev.ReadPacket(buf); err != os.ErrClosed {
		t.Fatalf("read after close error = %v", err)
	}
}

func TestAndroidLocalIPRejectsInvalid(t *testing.T) {
	if _, _, err := ValidateAndroidBuilderConfig("", nil, nil, 1200); err == nil {
		t.Fatal("empty local IP accepted")
	}
	if net.ParseIP("10.200.0.10").To4() == nil {
		t.Fatal("fixture is not IPv4")
	}
}
