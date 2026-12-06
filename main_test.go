package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStartupCheckAfterReadyDoesNotBlockAndDrainsOnExit(t *testing.T) {
	var task startupCheckTask
	running, resume := make(chan struct{}), make(chan struct{})
	defer task.stop()
	defer close(resume)
	ready := make(chan bool, 1)
	go func() {
		ok, err := task.startAfter(func() (func(), error) {
			return func() {
				close(running)
				<-resume
			}, nil
		})
		ready <- ok && err == nil
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("successful initialization did not report ready")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readiness waited for startup registration")
	}
	select {
	case <-running:
	case <-time.After(2 * time.Second):
		t.Fatal("startup registration did not run")
	}
	if startupRegistrationMu.TryLock() {
		startupRegistrationMu.Unlock()
		t.Fatal("startup-setting saves could race the registration")
	}
	stopped := make(chan struct{})
	go func() { task.stop(); close(stopped) }()
	// Once stop has closed admission, it must still be waiting for the check.
	deadline := time.Now().Add(2 * time.Second)
	for {
		task.mu.Lock()
		stopping := task.stopped
		task.mu.Unlock()
		if stopping {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("shutdown did not close registration admission")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-stopped:
		t.Fatal("shutdown returned before registration finished")
	default:
	}
	resume <- struct{}{}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not drain registration")
	}
}

func TestStartupCheckNeverRunsAfterInitializationFailure(t *testing.T) {
	invalidRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(invalidRoot, "native-settings.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	coreErr := errors.New("hardware initialization failed")
	for name, init := range map[string]func() error{
		"config load": func() error { _, err := NewNativeBackend(false, invalidRoot); return err },
		"migration":   func() error { return errors.New("could not migrate profile") },
		"core init":   func() error { return coreErr },
		"IPC init":    func() error { return errors.New("IPC listener could not start") },
	} {
		t.Run(name, func(t *testing.T) {
			var task startupCheckTask
			calls := 0
			ready, err := task.startAfter(func() (func(), error) {
				// Even if a caller supplies a check, a failed initialization
				// must never execute it.
				return func() { calls++ }, init()
			})
			task.stop()
			if ready || err == nil || calls != 0 {
				t.Fatalf("ready=%v, err=%v, registration calls=%d", ready, err, calls)
			}
		})
	}
}
