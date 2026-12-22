//go:build windows

package wintun

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestResolveDLLPathExplicit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wintun.dll")
	if err := os.WriteFile(path, []byte("test placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := resolveDLLPath(path, filepath.Join(dir, "exe"), filepath.Join(dir, "system"))
	if err != nil {
		t.Fatal(err)
	}
	if got != path {
		t.Fatalf("explicit path = %q, want %q", got, path)
	}
}

func TestResolveDLLPathRejectsBadExplicitPath(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.dll")
	if _, err := resolveDLLPath(missing, dir, dir); err == nil || !strings.Contains(err.Error(), "--wintun-dll") {
		t.Fatalf("missing explicit DLL error = %v", err)
	}
	if _, err := resolveDLLPath(dir, dir, dir); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("directory explicit DLL error = %v", err)
	}
}

func TestResolveDLLPathSearchOrder(t *testing.T) {
	dir := t.TempDir()
	exeDir := filepath.Join(dir, "exe")
	systemDir := filepath.Join(dir, "system")
	if err := os.MkdirAll(exeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(systemDir, 0o700); err != nil {
		t.Fatal(err)
	}
	exeDLL := filepath.Join(exeDir, DefaultDLLName)
	systemDLL := filepath.Join(systemDir, DefaultDLLName)
	if err := os.WriteFile(systemDLL, []byte("system placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := resolveDLLPath("", exeDir, systemDir)
	if err != nil {
		t.Fatal(err)
	}
	if got != systemDLL {
		t.Fatalf("system fallback = %q, want %q", got, systemDLL)
	}

	if err := os.WriteFile(exeDLL, []byte("exe placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = resolveDLLPath("", exeDir, systemDir)
	if err != nil {
		t.Fatal(err)
	}
	if got != exeDLL {
		t.Fatalf("executable-directory preference = %q, want %q", got, exeDLL)
	}
}

func TestResolveDLLPathNotFound(t *testing.T) {
	dir := t.TempDir()
	exeDir := filepath.Join(dir, "exe")
	systemDir := filepath.Join(dir, "system")
	if err := os.MkdirAll(exeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(systemDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := resolveDLLPath("", exeDir, systemDir)
	if err == nil {
		t.Fatal("missing DLL was accepted")
	}
	msg := err.Error()
	if !strings.Contains(msg, exeDir) || !strings.Contains(msg, systemDir) || !strings.Contains(msg, "--wintun-dll") {
		t.Fatalf("not-found error lacks search details: %v", err)
	}
}

func TestLoadMissingDLL(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing-wintun.dll")); err == nil {
		t.Fatal("missing DLL loaded successfully")
	}
}

func TestValidSessionCapacity(t *testing.T) {
	for _, tc := range []struct {
		capacity uint32
		want     bool
	}{
		{0, false},
		{minSessionCapacity - 1, false},
		{minSessionCapacity, true},
		{DefaultSessionCapacity, true},
		{DefaultSessionCapacity + 1, false},
		{maxSessionCapacity, true},
		{maxSessionCapacity * 2, false},
	} {
		if got := validSessionCapacity(tc.capacity); got != tc.want {
			t.Errorf("validSessionCapacity(%d) = %v, want %v", tc.capacity, got, tc.want)
		}
	}
}

type fakePacket struct {
	ptr  uintptr
	data []byte
	size uint32
	err  error
	null bool
}

type fakeOps struct {
	mu sync.Mutex

	queue    []fakePacket
	inflight map[uintptr][]byte
	nextPtr  uintptr

	releases     []uintptr
	releaseByPtr map[uintptr]int
	ended        int
	receiveCalls int

	waitEvent   uintptr
	waitCalls   int
	waitWake    bool
	waitErr     error
	pushOnWait  []byte
	hasPushWait bool

	allocateErr   error
	allocs        map[uintptr][]byte
	sendBuffers   [][]byte
	nextAllocPtr  uintptr
	allocateCalls int
	sent          [][]byte
}

func newFakeOps() *fakeOps {
	return &fakeOps{
		inflight:     make(map[uintptr][]byte),
		releaseByPtr: make(map[uintptr]int),
		allocs:       make(map[uintptr][]byte),
		nextPtr:      0x1000,
		nextAllocPtr: 0x8000,
	}
}

func (f *fakeOps) enqueuePacket(data []byte, size uint32) uintptr {
	ptr := f.nextPtr
	f.nextPtr += 0x100
	f.queue = append(f.queue, fakePacket{ptr: ptr, data: data, size: size})
	f.inflight[ptr] = data
	return ptr
}

func (f *fakeOps) enqueueError(err error) {
	f.queue = append(f.queue, fakePacket{err: err})
}

func (f *fakeOps) enqueueNull() {
	f.queue = append(f.queue, fakePacket{null: true})
}

func (f *fakeOps) end(handle uintptr) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended++
}

func (f *fakeOps) receive(handle uintptr) (uintptr, uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.receiveCalls++
	if len(f.queue) == 0 {
		return 0, 0, windows.ERROR_NO_MORE_ITEMS
	}
	packet := f.queue[0]
	f.queue = f.queue[1:]
	if packet.err != nil {
		return 0, 0, packet.err
	}
	if packet.null {
		return 0, packet.size, nil
	}
	return packet.ptr, packet.size, nil
}

func (f *fakeOps) release(handle, packet uintptr) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases = append(f.releases, packet)
	f.releaseByPtr[packet]++
	delete(f.inflight, packet)
}

func (f *fakeOps) allocate(handle uintptr, size uint32) (uintptr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allocateCalls++
	if f.allocateErr != nil {
		return 0, f.allocateErr
	}
	ptr := f.nextAllocPtr
	f.nextAllocPtr += 0x100
	f.allocs[ptr] = make([]byte, size)
	return ptr, nil
}

func (f *fakeOps) send(handle, packet uintptr) {
	f.mu.Lock()
	defer f.mu.Unlock()
	buf, ok := f.allocs[packet]
	if !ok {
		panic("send without allocation")
	}
	f.sent = append(f.sent, append([]byte(nil), buf...))
	delete(f.allocs, packet)
}

func (f *fakeOps) copyToGo(packet uintptr, dst []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copy(dst, f.inflight[packet])
}

func (f *fakeOps) copyFromGo(packet uintptr, src []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copy(f.allocs[packet], src)
}

func (f *fakeOps) wait(event uintptr, timeoutMS uint32) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waitCalls++
	f.waitEvent = event
	if f.hasPushWait {
		f.hasPushWait = false
		data := f.pushOnWait
		f.pushOnWait = nil
		f.enqueuePacket(data, uint32(len(data)))
	}
	return f.waitWake, f.waitErr
}

func (f *fakeOps) outstandingReceive() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.inflight)
}

func (f *fakeOps) outstandingSend() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.allocs)
}

func TestSessionReadPacketReleasesRingBuffers(t *testing.T) {
	t.Run("normal", func(t *testing.T) {
		ops := newFakeOps()
		ptr := ops.enqueuePacket([]byte("hello"), 5)
		s := newSession(0x10, 0x20, ops)
		dst := make([]byte, 32)
		n, err := s.ReadPacket(dst)
		if err != nil {
			t.Fatal(err)
		}
		if n != 5 || string(dst[:n]) != "hello" {
			t.Fatalf("ReadPacket = %d %q", n, dst[:n])
		}
		if ops.outstandingReceive() != 0 {
			t.Fatal("receive buffer was not released")
		}
		if len(ops.releases) != 1 || ops.releases[0] != ptr {
			t.Fatalf("releases = %#v, want [%#x]", ops.releases, ptr)
		}
	})

	t.Run("short buffer", func(t *testing.T) {
		ops := newFakeOps()
		ptr := ops.enqueuePacket(make([]byte, 64), 64)
		s := newSession(0x10, 0x20, ops)
		n, err := s.ReadPacket(make([]byte, 8))
		if !errors.Is(err, ErrPacketTooLarge) {
			t.Fatalf("ReadPacket error = %v, want ErrPacketTooLarge", err)
		}
		if n != 0 {
			t.Fatalf("n = %d, want 0", n)
		}
		if ops.outstandingReceive() != 0 {
			t.Fatal("short-buffer packet was not released")
		}
		if ops.releaseByPtr[ptr] != 1 {
			t.Fatalf("release count = %d, want 1", ops.releaseByPtr[ptr])
		}
	})

	t.Run("zero-length packet", func(t *testing.T) {
		ops := newFakeOps()
		ptr := ops.enqueuePacket(nil, 0)
		s := newSession(0x10, 0x20, ops)
		n, err := s.ReadPacket(make([]byte, 8))
		if err != nil || n != 0 {
			t.Fatalf("ReadPacket = (%d, %v), want (0, nil)", n, err)
		}
		if ops.releaseByPtr[ptr] != 1 || ops.outstandingReceive() != 0 {
			t.Fatal("zero-length packet was not released")
		}
	})

	t.Run("wait event then packet", func(t *testing.T) {
		ops := newFakeOps()
		ops.waitWake = true
		ops.hasPushWait = true
		ops.pushOnWait = []byte("wake")
		s := newSession(0x10, 0x20, ops)
		dst := make([]byte, 8)
		n, err := s.ReadPacket(dst)
		if err != nil {
			t.Fatal(err)
		}
		if n != 4 || string(dst[:n]) != "wake" {
			t.Fatalf("ReadPacket = %d %q", n, dst[:n])
		}
		if ops.waitCalls == 0 || ops.waitEvent != 0x20 {
			t.Fatalf("wait calls=%d event=%#x", ops.waitCalls, ops.waitEvent)
		}
		if ops.outstandingReceive() != 0 {
			t.Fatal("woken packet was not released")
		}
	})

	t.Run("handle EOF", func(t *testing.T) {
		ops := newFakeOps()
		ops.enqueueError(windows.ERROR_HANDLE_EOF)
		s := newSession(0x10, 0x20, ops)
		if _, err := s.ReadPacket(make([]byte, 8)); !errors.Is(err, ErrClosed) {
			t.Fatalf("ReadPacket error = %v, want ErrClosed", err)
		}
	})

	t.Run("null packet", func(t *testing.T) {
		ops := newFakeOps()
		ops.enqueueNull()
		s := newSession(0x10, 0x20, ops)
		if _, err := s.ReadPacket(make([]byte, 8)); err == nil {
			t.Fatal("null packet was accepted")
		}
	})

	t.Run("receive error", func(t *testing.T) {
		ops := newFakeOps()
		ops.enqueueError(windows.ERROR_INVALID_DATA)
		s := newSession(0x10, 0x20, ops)
		if _, err := s.ReadPacket(make([]byte, 8)); err == nil {
			t.Fatal("receive error was ignored")
		}
	})
}

func TestSessionCloseIsIdempotent(t *testing.T) {
	ops := newFakeOps()
	s := newSession(0x10, 0x20, ops)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if ops.ended != 1 {
		t.Fatalf("end calls = %d, want 1", ops.ended)
	}
	if _, err := s.ReadPacket(make([]byte, 8)); !errors.Is(err, ErrClosed) {
		t.Fatalf("ReadPacket after close = %v, want ErrClosed", err)
	}
	if _, err := s.WritePacket([]byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("WritePacket after close = %v, want ErrClosed", err)
	}
}

func TestSessionReadStopsOnClose(t *testing.T) {
	ops := newFakeOps()
	s := newSession(0x10, 0x20, ops)
	done := make(chan error, 1)
	go func() {
		_, err := s.ReadPacket(make([]byte, 8))
		done <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		ops.mu.Lock()
		calls := ops.waitCalls
		ops.mu.Unlock()
		if calls > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("read loop did not wait for the read event")
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("ReadPacket = %v, want ErrClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadPacket did not stop after Close")
	}
	if ops.ended != 1 {
		t.Fatalf("end calls = %d, want 1", ops.ended)
	}
}

func TestSessionWritePacketTransfersBuffersToSend(t *testing.T) {
	ops := newFakeOps()
	s := newSession(0x10, 0x20, ops)
	n, err := s.WritePacket([]byte("packet"))
	if err != nil {
		t.Fatal(err)
	}
	if n != 6 {
		t.Fatalf("n = %d, want 6", n)
	}
	if ops.outstandingSend() != 0 {
		t.Fatal("send buffer was not transferred by WintunSendPacket")
	}
	if len(ops.sent) != 1 || string(ops.sent[0]) != "packet" {
		t.Fatalf("sent = %q", ops.sent)
	}
	if ops.allocateCalls != 1 {
		t.Fatalf("allocate calls = %d, want 1", ops.allocateCalls)
	}
}

func TestSessionWritePacketQueueFull(t *testing.T) {
	ops := newFakeOps()
	ops.allocateErr = windows.ERROR_BUFFER_OVERFLOW
	s := newSession(0x10, 0x20, ops)
	n, err := s.WritePacket([]byte("packet"))
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("WritePacket error = %v, want ErrQueueFull", err)
	}
	if n != 0 {
		t.Fatalf("n = %d, want 0", n)
	}
	if len(ops.sent) != 0 || ops.outstandingSend() != 0 {
		t.Fatal("failed allocation left a send buffer")
	}
}

func TestSessionWritePacketRejectsOversized(t *testing.T) {
	ops := newFakeOps()
	s := newSession(0x10, 0x20, ops)
	if _, err := s.WritePacket(make([]byte, maxPacketSize+1)); !errors.Is(err, ErrPacketTooLarge) {
		t.Fatalf("WritePacket error = %v, want ErrPacketTooLarge", err)
	}
	if ops.allocateCalls != 0 {
		t.Fatal("oversized packet reached WintunAllocateSendPacket")
	}
}
