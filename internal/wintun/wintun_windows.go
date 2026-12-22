//go:build windows

package wintun

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tunnelType is the Wintun pool name used for ltmesh adapters. The adapter
// alias itself comes from the user's --tun flag.
const tunnelType = "ltmesh"

// Library is a loaded Wintun DLL and its public API entry points. ltmesh never
// ships or installs Wintun; callers provide the DLL path.
type Library struct {
	path       string
	dll        *syscall.LazyDLL
	memoryCopy *windows.LazyProc

	createAdapter           *syscall.LazyProc
	openAdapter             *syscall.LazyProc
	closeAdapter            *syscall.LazyProc
	getAdapterLUID          *syscall.LazyProc
	getRunningDriverVersion *syscall.LazyProc
	startSession            *syscall.LazyProc
	endSession              *syscall.LazyProc
	getReadWaitEvent        *syscall.LazyProc
	receivePacket           *syscall.LazyProc
	releaseReceivePacket    *syscall.LazyProc
	allocateSendPacket      *syscall.LazyProc
	sendPacket              *syscall.LazyProc
}

// Load resolves, loads, and validates the public Wintun API exported by the
// user-supplied wintun.dll. An explicit path wins; otherwise the executable
// directory is searched before %SystemRoot%\System32.
func Load(explicitPath string) (*Library, error) {
	path, err := ResolveDLLPath(explicitPath)
	if err != nil {
		return nil, err
	}
	dll := syscall.NewLazyDLL(path)
	if err := dll.Load(); err != nil {
		return nil, fmt.Errorf("load Wintun DLL %q: %w", path, err)
	}

	memoryCopy := windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlMoveMemory")
	if err := memoryCopy.Find(); err != nil {
		return nil, fmt.Errorf("resolve RtlMoveMemory: %w", err)
	}

	lib := &Library{
		path:                    path,
		dll:                     dll,
		memoryCopy:              memoryCopy,
		createAdapter:           dll.NewProc("WintunCreateAdapter"),
		openAdapter:             dll.NewProc("WintunOpenAdapter"),
		closeAdapter:            dll.NewProc("WintunCloseAdapter"),
		getAdapterLUID:          dll.NewProc("WintunGetAdapterLUID"),
		getRunningDriverVersion: dll.NewProc("WintunGetRunningDriverVersion"),
		startSession:            dll.NewProc("WintunStartSession"),
		endSession:              dll.NewProc("WintunEndSession"),
		getReadWaitEvent:        dll.NewProc("WintunGetReadWaitEvent"),
		receivePacket:           dll.NewProc("WintunReceivePacket"),
		releaseReceivePacket:    dll.NewProc("WintunReleaseReceivePacket"),
		allocateSendPacket:      dll.NewProc("WintunAllocateSendPacket"),
		sendPacket:              dll.NewProc("WintunSendPacket"),
	}
	for _, proc := range []*syscall.LazyProc{
		lib.createAdapter,
		lib.openAdapter,
		lib.closeAdapter,
		lib.getAdapterLUID,
		lib.getRunningDriverVersion,
		lib.startSession,
		lib.endSession,
		lib.getReadWaitEvent,
		lib.receivePacket,
		lib.releaseReceivePacket,
		lib.allocateSendPacket,
		lib.sendPacket,
	} {
		if err := proc.Find(); err != nil {
			return nil, fmt.Errorf("Wintun DLL %q is missing public API %s: %w", path, proc.Name, err)
		}
	}
	return lib, nil
}

// Path returns the absolute path of the loaded DLL.
func (l *Library) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// CreateAdapter creates a new adapter in the ltmesh Wintun pool. The supplied
// name is the user-visible adapter alias. A new adapter is created with a
// system-chosen GUID; existing adapters are never opened or reused.
func (l *Library) CreateAdapter(name string) (*Adapter, error) {
	return l.openOrCreateAdapter(name, true)
}

// OpenAdapter opens an existing adapter by name. Closing an adapter obtained
// with OpenAdapter releases only this handle; it does not remove the adapter.
func (l *Library) OpenAdapter(name string) (*Adapter, error) {
	return l.openOrCreateAdapter(name, false)
}

func (l *Library) openOrCreateAdapter(name string, create bool) (*Adapter, error) {
	if l == nil {
		return nil, errors.New("Wintun library is nil")
	}
	if name == "" {
		return nil, errors.New("Wintun adapter name is empty")
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, fmt.Errorf("encode Wintun adapter name: %w", err)
	}
	var (
		handle  uintptr
		callErr error
	)
	if create {
		typePtr, err := windows.UTF16PtrFromString(tunnelType)
		if err != nil {
			return nil, fmt.Errorf("encode Wintun tunnel type: %w", err)
		}
		handle, _, callErr = l.createAdapter.Call(
			uintptr(unsafe.Pointer(namePtr)),
			uintptr(unsafe.Pointer(typePtr)),
			0, // NULL GUID: let Windows choose a fresh adapter identity.
		)
		runtime.KeepAlive(typePtr)
	} else {
		handle, _, callErr = l.openAdapter.Call(uintptr(unsafe.Pointer(namePtr)))
	}
	runtime.KeepAlive(namePtr)
	if handle == 0 {
		err := normalizeCallError(callErr)
		action := "WintunOpenAdapter"
		if create {
			action = "WintunCreateAdapter"
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) ||
			errors.Is(err, windows.ERROR_OBJECT_ALREADY_EXISTS) ||
			errors.Is(err, windows.ERROR_FILE_EXISTS) {
			return nil, fmt.Errorf("%s: an adapter named %q already exists; choose another --tun or remove only the adapter you created: %w", action, name, err)
		}
		return nil, wrapWindowsError(fmt.Sprintf("%s %q", action, name), err)
	}
	return &Adapter{
		lib:     l,
		name:    name,
		handle:  handle,
		created: create,
	}, nil
}

// RunningDriverVersion returns the raw version value reported by
// WintunGetRunningDriverVersion for the currently loaded driver.
func (l *Library) RunningDriverVersion() (uint32, error) {
	if l == nil {
		return 0, errors.New("Wintun library is nil")
	}
	version, _, callErr := l.getRunningDriverVersion.Call()
	if version == 0 {
		return 0, wrapWindowsError("WintunGetRunningDriverVersion", normalizeCallError(callErr))
	}
	return uint32(version), nil
}

// Adapter owns one Wintun adapter handle.
type Adapter struct {
	lib     *Library
	name    string
	handle  uintptr
	created bool

	mu     sync.Mutex
	closed bool
}

// Name returns the adapter alias.
func (a *Adapter) Name() string {
	if a == nil {
		return ""
	}
	return a.name
}

// LUID returns the Windows interface locally unique identifier of the adapter.
func (a *Adapter) LUID() (uint64, error) {
	if a == nil {
		return 0, errors.New("Wintun adapter is nil")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.handle == 0 {
		return 0, errors.New("Wintun adapter is closed")
	}
	var luid uint64
	_, _, _ = a.lib.getAdapterLUID.Call(a.handle, uintptr(unsafe.Pointer(&luid)))
	runtime.KeepAlive(&luid)
	if luid == 0 {
		return 0, errors.New("WintunGetAdapterLUID returned an invalid zero LUID")
	}
	return luid, nil
}

// StartSession starts a Wintun packet-ring session. Capacity 0 selects
// DefaultSessionCapacity. The caller must Close the returned Session before
// closing the Adapter.
func (a *Adapter) StartSession(capacity uint32) (*Session, error) {
	if a == nil {
		return nil, errors.New("Wintun adapter is nil")
	}
	if capacity == 0 {
		capacity = DefaultSessionCapacity
	}
	if !validSessionCapacity(capacity) {
		return nil, fmt.Errorf("invalid Wintun ring capacity %d: must be a power of two between %d and %d", capacity, minSessionCapacity, maxSessionCapacity)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.handle == 0 {
		return nil, errors.New("Wintun adapter is closed")
	}
	session, _, callErr := a.lib.startSession.Call(a.handle, uintptr(capacity))
	if session == 0 {
		return nil, wrapWindowsError("WintunStartSession", normalizeCallError(callErr))
	}
	event, _, eventErr := a.lib.getReadWaitEvent.Call(session)
	if event == 0 {
		_, _, _ = a.lib.endSession.Call(session)
		return nil, wrapWindowsError("WintunGetReadWaitEvent", normalizeCallError(eventErr))
	}
	return newSession(session, event, nativeSessionOps{lib: a.lib}), nil
}

// Close releases the adapter handle. Wintun removes the adapter only when the
// handle came from CreateAdapter and no other handle remains open. ltmesh never
// calls WintunDeleteDriver, because the driver may be shared with other apps.
func (a *Adapter) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	if a.handle != 0 {
		_, _, _ = a.lib.closeAdapter.Call(a.handle)
		a.handle = 0
	}
	return nil
}

type nativeSessionOps struct {
	lib *Library
}

func (o nativeSessionOps) end(handle uintptr) {
	_, _, _ = o.lib.endSession.Call(handle)
}

func (o nativeSessionOps) receive(handle uintptr) (uintptr, uint32, error) {
	var size uint32
	packet, _, callErr := o.lib.receivePacket.Call(handle, uintptr(unsafe.Pointer(&size)))
	runtime.KeepAlive(&size)
	if packet == 0 {
		return 0, 0, normalizeCallError(callErr)
	}
	return packet, size, nil
}

func (o nativeSessionOps) release(handle, packet uintptr) {
	_, _, _ = o.lib.releaseReceivePacket.Call(handle, packet)
}

func (o nativeSessionOps) allocate(handle uintptr, size uint32) (uintptr, error) {
	packet, _, callErr := o.lib.allocateSendPacket.Call(handle, uintptr(size))
	if packet == 0 {
		return 0, normalizeCallError(callErr)
	}
	return packet, nil
}

func (o nativeSessionOps) send(handle, packet uintptr) {
	_, _, _ = o.lib.sendPacket.Call(handle, packet)
}

func (o nativeSessionOps) copyToGo(packet uintptr, dst []byte) {
	if len(dst) == 0 {
		return
	}
	_, _, _ = o.lib.memoryCopy.Call(uintptr(unsafe.Pointer(&dst[0])), packet, uintptr(len(dst)))
	runtime.KeepAlive(dst)
}

func (o nativeSessionOps) copyFromGo(packet uintptr, src []byte) {
	if len(src) == 0 {
		return
	}
	_, _, _ = o.lib.memoryCopy.Call(packet, uintptr(unsafe.Pointer(&src[0])), uintptr(len(src)))
	runtime.KeepAlive(src)
}

func (o nativeSessionOps) wait(event uintptr, timeoutMS uint32) (bool, error) {
	result, err := windows.WaitForSingleObject(windows.Handle(event), timeoutMS)
	if err != nil {
		return false, err
	}
	switch result {
	case 0:
		return true, nil
	case uint32(windows.WAIT_TIMEOUT):
		return false, nil
	default:
		return false, fmt.Errorf("unexpected WaitForSingleObject result 0x%x", result)
	}
}

func normalizeCallError(err error) error {
	if err == nil {
		return errors.New("unknown Windows error")
	}
	if errno, ok := err.(syscall.Errno); ok && errno == 0 {
		return errors.New("unknown Windows error")
	}
	return err
}

func wrapWindowsError(action string, err error) error {
	err = normalizeCallError(err)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("%s: %w (access denied; run ltmeshd as Administrator / 'Run as administrator' / 以管理员身份运行)", action, err)
	}
	return fmt.Errorf("%s: %w", action, err)
}
