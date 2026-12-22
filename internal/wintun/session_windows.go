//go:build windows

package wintun

import (
	"errors"
	"fmt"
	"sync"

	"golang.org/x/sys/windows"
)

const (
	// DefaultSessionCapacity is the ring capacity used by ltmesh (4 MiB).
	DefaultSessionCapacity uint32 = 4 << 20

	minSessionCapacity = 0x20000   // 128 KiB
	maxSessionCapacity = 0x4000000 // 64 MiB
	maxPacketSize      = 0xFFFF
	readWaitTimeoutMS  = 100
)

var (
	// ErrClosed indicates that the Wintun session has been closed.
	ErrClosed = errors.New("Wintun session is closed")
	// ErrPacketTooLarge indicates that a received packet does not fit in the
	// caller's buffer or exceeds the maximum Wintun IP packet size.
	ErrPacketTooLarge = errors.New("Wintun packet does not fit in the caller buffer")
	// ErrQueueFull indicates that the Wintun send ring has no free space.
	ErrQueueFull = errors.New("Wintun send ring is full")
)

// sessionOps isolates the Wintun packet-ring calls so buffer ownership can be
// tested without loading wintun.dll or requiring Administrator privileges.
type sessionOps interface {
	end(handle uintptr)
	receive(handle uintptr) (packet uintptr, size uint32, err error)
	release(handle, packet uintptr)
	allocate(handle uintptr, size uint32) (packet uintptr, err error)
	send(handle, packet uintptr)
	copyToGo(packet uintptr, dst []byte)
	copyFromGo(packet uintptr, src []byte)
	wait(event uintptr, timeoutMS uint32) (wake bool, err error)
}

// Session owns one Wintun ring session and serializes access to its native
// session handle. The caller must close the Session before closing its Adapter.
type Session struct {
	ops       sessionOps
	handle    uintptr
	readEvent uintptr

	mu       sync.Mutex
	readCond *sync.Cond
	waiters  int
	closed   bool
}

func newSession(handle, readEvent uintptr, ops sessionOps) *Session {
	s := &Session{
		ops:       ops,
		handle:    handle,
		readEvent: readEvent,
	}
	s.readCond = sync.NewCond(&s.mu)
	return s
}

func validSessionCapacity(capacity uint32) bool {
	return capacity >= minSessionCapacity &&
		capacity <= maxSessionCapacity &&
		capacity&(capacity-1) == 0
}

// ReadPacket waits for and copies one IP packet into dst. It returns
// ErrPacketTooLarge after releasing the Wintun receive buffer if dst is too
// small. A zero-length packet is released and reported as (0, nil).
func (s *Session) ReadPacket(dst []byte) (int, error) {
	if s == nil {
		return 0, ErrClosed
	}
	if len(dst) == 0 {
		return 0, errors.New("read Wintun packet: destination buffer is empty")
	}

	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return 0, ErrClosed
		}
		packet, size, err := s.ops.receive(s.handle)
		if err == nil {
			if packet == 0 {
				s.mu.Unlock()
				return 0, fmt.Errorf("WintunReceivePacket returned a null packet (size %d)", size)
			}
			if size == 0 {
				s.ops.release(s.handle, packet)
				s.mu.Unlock()
				return 0, nil
			}
			if size > maxPacketSize {
				s.ops.release(s.handle, packet)
				s.mu.Unlock()
				return 0, fmt.Errorf("%w: %d bytes exceeds the Wintun maximum %d", ErrPacketTooLarge, size, maxPacketSize)
			}
			if uint64(size) > uint64(len(dst)) {
				s.ops.release(s.handle, packet)
				s.mu.Unlock()
				return 0, fmt.Errorf("%w: packet is %d bytes, buffer is %d bytes", ErrPacketTooLarge, size, len(dst))
			}
			s.ops.copyToGo(packet, dst[:int(size)])
			s.ops.release(s.handle, packet)
			s.mu.Unlock()
			return int(size), nil
		}
		if errors.Is(err, windows.ERROR_HANDLE_EOF) {
			s.mu.Unlock()
			return 0, fmt.Errorf("%w: Wintun adapter is terminating", ErrClosed)
		}
		if !errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			s.mu.Unlock()
			return 0, fmt.Errorf("WintunReceivePacket: %w", err)
		}
		event := s.readEvent
		s.mu.Unlock()

		if event == 0 {
			return 0, errors.New("read Wintun packet: read wait event is unavailable")
		}
		if err := s.waitForReadEvent(event); err != nil {
			return 0, err
		}
	}
}

// WritePacket copies packet into a Wintun send buffer and hands ownership to
// WintunSendPacket. A full ring is reported as ErrQueueFull, which callers may
// treat as a dropped packet instead of tearing down the link.
func (s *Session) WritePacket(packet []byte) (int, error) {
	if s == nil {
		return 0, ErrClosed
	}
	if len(packet) == 0 {
		return 0, nil
	}
	if len(packet) > maxPacketSize {
		return 0, fmt.Errorf("%w: packet is %d bytes, maximum is %d", ErrPacketTooLarge, len(packet), maxPacketSize)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, ErrClosed
	}
	nativePacket, err := s.ops.allocate(s.handle, uint32(len(packet)))
	if err != nil {
		switch {
		case errors.Is(err, windows.ERROR_BUFFER_OVERFLOW):
			return 0, fmt.Errorf("%w: %v", ErrQueueFull, err)
		case errors.Is(err, windows.ERROR_HANDLE_EOF):
			return 0, fmt.Errorf("%w: Wintun adapter is terminating", ErrClosed)
		default:
			return 0, fmt.Errorf("WintunAllocateSendPacket: %w", err)
		}
	}
	if nativePacket == 0 {
		return 0, errors.New("WintunAllocateSendPacket returned a null packet")
	}
	s.ops.copyFromGo(nativePacket, packet)
	s.ops.send(s.handle, nativePacket)
	return len(packet), nil
}

// Close ends the Wintun session. It waits for in-flight read waits to observe
// the closed state before ending the native session, so the read-wait event is
// never used after its owner session is destroyed. Close is idempotent.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	for s.waiters > 0 {
		s.readCond.Wait()
	}
	if s.handle != 0 {
		s.ops.end(s.handle)
		s.handle = 0
	}
	return nil
}

func (s *Session) waitForReadEvent(event uintptr) error {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return ErrClosed
		}
		s.waiters++
		s.mu.Unlock()

		wake, err := s.ops.wait(event, readWaitTimeoutMS)

		s.mu.Lock()
		s.waiters--
		if s.waiters == 0 {
			s.readCond.Broadcast()
		}
		closed := s.closed
		s.mu.Unlock()

		if closed {
			return ErrClosed
		}
		if err != nil {
			return fmt.Errorf("wait for Wintun read event: %w", err)
		}
		if wake {
			return nil
		}
	}
}
