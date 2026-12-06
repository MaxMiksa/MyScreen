//go:build windows

package audio

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestSystemRelativeStepUsesOneEndpointLeaseInWorker(t *testing.T) {
	c, err := startController(func() (*worker, func(), error) {
		return &worker{}, func() {}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	for _, changeAt := range []int{0, 1, 2} {
		opens, reads, writes, checks, releases := 0, 0, 0, 0, 0
		value := 97.0
		delta := 4.0
		state, err := c.call(func(*worker) (State, error) {
			open := func() (systemEndpoint, error) {
				opens++
				return systemEndpoint{
					id: "default", name: "speakers",
					read: func(s *State) error {
						reads++
						s.Percent, s.Muted = value, true
						return nil
					},
					write: func(percent float64, _ unsafe.Pointer) error {
						writes++
						value = percent
						return nil
					},
					close: func() { releases++ },
				}, nil
			}
			check := func(id string) error {
				checks++
				if id != "default" || checks == changeAt {
					return ErrDeviceChanged
				}
				return nil
			}
			return transactSystemVolume(open, check, allow, nil, nil, &delta)
		})
		if opens != 1 || releases != 1 || !state.Muted || state.Name != "speakers" {
			t.Fatalf("not one endpoint lease: opens=%d releases=%d state=%+v", opens, releases, state)
		}
		if changeAt == 1 {
			if !errors.Is(err, ErrDeviceChanged) || errors.Is(err, ErrPartialWrite) || checks != 1 || writes != 0 || reads != 1 {
				t.Fatalf("prewrite endpoint change: checks=%d writes=%d reads=%d error=%v", checks, writes, reads, err)
			}
		} else if checks != 2 || writes != 1 || reads != 2 || state.Percent != 100 ||
			changeAt == 0 && err != nil || changeAt == 2 && (!errors.Is(err, ErrPartialWrite) || !errors.Is(err, ErrDeviceChanged)) {
			t.Fatalf("changeAt=%d checks=%d writes=%d reads=%d state=%+v error=%v", changeAt, checks, writes, reads, state, err)
		}
	}
}

func TestWorkerSerializesAndPinsCOMLifetime(t *testing.T) {
	var owner uint32
	var cleaned atomic.Bool
	c, err := startController(func() (*worker, func(), error) {
		owner = windows.GetCurrentThreadId()
		return &worker{}, func() {
			if windows.GetCurrentThreadId() != owner {
				t.Error("cleanup moved OS threads")
			}
			cleaned.Store(true)
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	var active, calls atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.call(func(*worker) (State, error) {
				if windows.GetCurrentThreadId() != owner {
					t.Error("job moved OS threads")
				}
				if active.Add(1) != 1 {
					t.Error("overlapping jobs")
				}
				runtime.Gosched()
				calls.Add(1)
				active.Add(-1)
				return State{}, nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 40 || !cleaned.Load() {
		t.Fatal("jobs or cleanup missing")
	}
	if _, err := c.call(nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed call: %v", err)
	}
}

func TestCloseCancelsQueueAndDrainsInFlightBeforeCleanup(t *testing.T) {
	cleaned := make(chan struct{})
	c, err := startController(func() (*worker, func(), error) { return &worker{}, func() { close(cleaned) }, nil })
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		_, err := c.call(func(*worker) (State, error) { close(started); <-release; return State{}, ErrClosed })
		first <- err
	}()
	<-started
	queued := job{reply: make(chan result, 1), run: func(*worker) (State, error) { t.Error("queued job ran after Close"); return State{}, nil }}
	c.mu.Lock()
	c.jobs <- queued
	c.mu.Unlock()
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	deadline := time.Now().Add(3 * time.Second)
	for !c.stopping.Load() && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	stopping := c.stopping.Load()
	select {
	case <-cleaned:
		t.Error("released resources while native call was in flight")
	default:
	}
	close(release)
	if !stopping {
		t.Error("Close did not reject new work promptly")
	}
	if err := <-first; !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	if err := (<-queued.reply).err; !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	if err := <-closed; err != nil {
		t.Error(err)
	}
	select {
	case <-cleaned:
	default:
		t.Error("Close returned before cleanup")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestInitializationFailure(t *testing.T) {
	want := errors.New("COM initialization failure")
	c, err := startController(func() (*worker, func(), error) { return nil, nil, want })
	if c != nil || !errors.Is(err, want) {
		t.Fatalf("%v, %v", c, err)
	}
}

func TestNativeLayoutsAndHRESULT(t *testing.T) {
	if runtime.GOARCH == "amd64" && (unsafe.Sizeof(propVariant{}) != 24 || unsafe.Offsetof(propVariant{}.String) != 8 || unsafe.Sizeof(propertyKey{}) != 20) {
		t.Fatal("CoreAudio property ABI changed")
	}
	if hresult("S_FALSE", 1) != nil || hresult("failure", 0x80004005) == nil {
		t.Fatal("incorrect HRESULT success handling")
	}
}

// Explicit read-only smoke test. Never creates streams or calls any setter.
func TestNativeReadOnly(t *testing.T) {
	if os.Getenv("MYSCREEN_AUDIO_READONLY") != "1" {
		t.Skip("opt-in native read-only probe")
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	state, err := c.SystemVolume()
	if err != nil {
		t.Fatal(err)
	}
	if err := validatePercent(state.Percent); err != nil || state.Name == "" {
		t.Fatalf("invalid state: %+v, %v", state, err)
	}
	t.Logf("read-only endpoint: %+v", state)
	if _, err := c.ApplicationVolume(0); !errors.Is(err, ErrNoTarget) {
		t.Fatalf("invalid window must be rejected: %v", err)
	}
	app, err := c.ApplicationVolume(ForegroundWindow())
	if err != nil && !errors.Is(err, ErrNoSessions) && !errors.Is(err, ErrNoTarget) && !errors.Is(err, ErrStaleTarget) {
		t.Fatalf("read-only application discovery: %v", err)
	}
	t.Logf("read-only foreground: %+v, %v", app, err)
}
