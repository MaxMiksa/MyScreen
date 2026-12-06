//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32           = windows.NewLazySystemDLL("ole32.dll")
	immersiveShell  = mustGUID("{C2F03A33-21F5-47FA-B4BB-156362A2F239}")
	serviceProvider = mustGUID("{6D5140C1-7436-11CE-8034-00AA006009FA}")
	flyoutDisplay   = mustGUID("{41F9D2FB-7834-4AB6-8B1B-73E74064B465}")
)

func mustGUID(value string) windows.GUID {
	g, err := windows.GUIDFromString(value)
	if err != nil {
		panic(err)
	}
	return g
}

type comInterface struct{ VTable *[4]uintptr }

func (p *comInterface) release() {
	syscall.SyscallN(p.VTable[2], uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
}
func hresult(name string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s: HRESULT 0x%08X", name, uint32(hr))
	}
	return nil
}

type osdRequest struct {
	brightness bool
	generation uint64
}

type osdQueue struct {
	mu      sync.Mutex
	pending [2]osdRequest
	count   int
	wake    chan struct{}
	done    chan struct{}
	closed  bool
}

// NativeOSD posts best-effort shell feedback. Native errors go to Errors(),
// never back through the gesture/hardware chain.
func (c *Controller) NativeOSD(brightness bool) error {
	if c.closing.Load() {
		return ErrClosed
	}
	return c.osd.enqueue(osdRequest{brightness, c.generation.Load()}, func() {
		c.osd.run(openShellOSD, func(r osdRequest) bool {
			return !c.closing.Load() && r.generation == c.generation.Load()
		}, c.report)
	})
}

func (q *osdQueue) enqueue(r osdRequest, start func()) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return ErrClosed
	}
	if q.wake == nil {
		q.wake, q.done = make(chan struct{}, 1), make(chan struct{})
		go start()
	}
	for i := 0; i < q.count; i++ {
		if q.pending[i].brightness == r.brightness {
			copy(q.pending[i:], q.pending[i+1:q.count])
			q.count--
			break
		}
	}
	q.pending[q.count] = r
	q.count++
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return nil
}

func (q *osdQueue) pop() (osdRequest, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.count == 0 {
		return osdRequest{}, false
	}
	r := q.pending[0]
	q.pending[0] = q.pending[1]
	q.count--
	return r, true
}

func (q *osdQueue) close() {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		q.count = 0 // Pending flyouts are obsolete after unhook/exit starts.
		if q.wake != nil {
			close(q.wake)
		}
	}
	done := q.done
	q.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Shell COM runs separately from the low-level input/window thread. Close waits
// for real completion; a COM timeout would not imply that the call was canceled.
func (q *osdQueue) run(open func() (func(bool) error, func(), error), valid func(osdRequest) bool, report func(error)) {
	runtime.LockOSThread()
	defer close(q.done)
	defer runtime.UnlockOSThread()
	var show func(bool) error
	var release func()
	reset := func() {
		if release != nil {
			release()
		}
		show, release = nil, nil
	}
	defer reset()
	for range q.wake {
		for {
			r, ok := q.pop()
			if !ok {
				break
			}
			if !valid(r) {
				continue
			}
			if show == nil {
				var err error
				show, release, err = open()
				if err != nil {
					reset()
					report(err)
					continue
				}
			}
			// The shell may have blocked in initialization while configuration
			// changed. Don't show a stale request after returning from COM.
			if valid(r) {
				if err := show(r.brightness); err != nil {
					if !errors.Is(err, ErrNotConsole) {
						reset()
					}
					report(err)
				}
			}
		}
	}
}

func openShellOSD() (func(bool) error, func(), error) {
	if !isConsole() {
		return nil, nil, ErrNotConsole
	}
	hr, _, _ := ole32.NewProc("CoInitializeEx").Call(0, 0) // MTA, matching the C# background worker.
	if err := hresult("CoInitializeEx", hr); err != nil {
		return nil, nil, err
	}
	var flyout *comInterface
	release := func() {
		if flyout != nil {
			flyout.release()
		}
		ole32.NewProc("CoUninitialize").Call()
	}
	var provider *comInterface
	hr, _, _ = ole32.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&immersiveShell)), 0, 4, uintptr(unsafe.Pointer(&serviceProvider)), uintptr(unsafe.Pointer(&provider)))
	if provider != nil {
		defer provider.release()
	}
	if err := hresult("ImmersiveShell", hr); err != nil {
		return nil, release, err
	}
	if provider == nil {
		return nil, release, errors.New("ImmersiveShell returned no service provider")
	}
	hr, _, _ = syscall.SyscallN(provider.VTable[3], uintptr(unsafe.Pointer(provider)), uintptr(unsafe.Pointer(&flyoutDisplay)), uintptr(unsafe.Pointer(&flyoutDisplay)), uintptr(unsafe.Pointer(&flyout)))
	runtime.KeepAlive(provider)
	if err := hresult("IFlyoutDisplay QueryService", hr); err != nil {
		return nil, release, err
	}
	if flyout == nil {
		return nil, release, errors.New("shell returned no flyout display")
	}
	return func(brightness bool) error {
		if !isConsole() {
			return ErrNotConsole
		}
		kind := uintptr(0)
		if brightness {
			kind = 3
		}
		hr, _, _ := syscall.SyscallN(flyout.VTable[3], uintptr(unsafe.Pointer(flyout)), kind, 0)
		runtime.KeepAlive(flyout)
		return hresult("IFlyoutDisplay.ShowFlyout", hr)
	}, release, nil
}
