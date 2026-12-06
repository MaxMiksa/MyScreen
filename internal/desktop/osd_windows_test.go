package desktop

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestOSDNonblockingCoalescingAndCOMRebuild(t *testing.T) {
	var q osdQueue
	shown := make(chan bool, 8)
	reported := make(chan error, 2)
	block := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(block) }) }
	t.Cleanup(func() { unblock(); q.close() })
	failure := errors.New("flyout disconnected")
	opens, releases, shows := 0, 0, 0
	var threads []uint32
	recordThread := func() { threads = append(threads, windows.GetCurrentThreadId()) }
	start := func() {
		q.run(func() (func(bool) error, func(), error) {
			recordThread()
			opens++
			return func(brightness bool) error {
				recordThread()
				shows++
				shown <- brightness
				if shows == 1 {
					<-block
				}
				if shows == 2 {
					return failure
				}
				return nil
			}, func() { recordThread(); releases++ }, nil
		}, func(r osdRequest) bool { return r.generation == 1 }, func(err error) { reported <- err })
	}
	assertShown := func(want bool) {
		t.Helper()
		select {
		case got := <-shown:
			if got != want {
				t.Fatalf("show brightness = %t, want %t", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("pending flyout did not drain")
		}
	}
	if err := q.enqueue(osdRequest{false, 1}, start); err != nil {
		t.Fatal(err)
	}
	assertShown(false)
	submitted := make(chan error, 1)
	go func() {
		for _, r := range []osdRequest{{false, 0}, {true, 0}, {true, 1}, {false, 1}} {
			if err := q.enqueue(r, start); err != nil {
				submitted <- err
				return
			}
		}
		submitted <- nil
	}()
	select {
	case err := <-submitted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("submission blocked on the active flyout call")
	}
	unblock()
	assertShown(true)
	assertShown(false)
	if err := q.enqueue(osdRequest{true, 1}, start); err != nil {
		t.Fatal(err)
	}
	assertShown(true)
	q.close()
	if shows != 4 || opens != 2 || releases != 2 {
		t.Fatalf("shows=%d opens=%d releases=%d", shows, opens, releases)
	}
	if slices.ContainsFunc(threads, func(id uint32) bool { return id != threads[0] }) {
		t.Fatalf("COM work escaped its owning thread: %v", threads)
	}
	select {
	case err := <-reported:
		if !errors.Is(err, failure) {
			t.Fatal(err)
		}
	default:
		t.Fatal("asynchronous COM failure not reported")
	}
	if err := q.enqueue(osdRequest{true, 1}, start); !errors.Is(err, ErrClosed) {
		t.Fatalf("enqueue after close = %v", err)
	}
}
