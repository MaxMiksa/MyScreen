package main

import (
	"bytes"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"myscreen/internal/domain"
	"myscreen/internal/win32"
)

func TestMaintenanceDeadlines(t *testing.T) {
	start := time.Now()
	var deadlines maintenanceDeadlines
	deadlines.due(start, false, false)
	for step := 1; step <= 120; step++ {
		now := start.Add(time.Duration(step) * 50 * time.Millisecond)
		plan, topology, color := deadlines.due(now, false, false)
		if plan != (step%20 == 0) || topology != (step%40 == 0) || color != (step%60 == 0) {
			t.Fatalf("50 ms tick %d: plan=%v topology=%v color=%v", step, plan, topology, color)
		}
	}
	now := start.Add(6050 * time.Millisecond)
	plan, topology, color := deadlines.due(now, true, false)
	if !plan || topology || color || deadlines.delay(now, true) != 50*time.Millisecond || deadlines.delay(now, false) != time.Second {
		t.Fatal("explicit update should not force topology/color maintenance or change idle/active cadence")
	}
}

func TestLegacyCoreScanCache(t *testing.T) {
	start := time.Now()
	scans := 0
	running := false
	scan := func() bool { scans++; return running }
	var cache coreScanCache
	if cache.refresh(start, true, scan) || scans != 1 {
		t.Fatal("initial scan did not run")
	}
	running = true
	for i := 1; i < 30; i++ {
		if cache.refresh(start.Add(time.Duration(i)*time.Second), false, scan) || scans != 1 {
			t.Fatal("ordinary apply rescanned before the interval")
		}
	}
	if !cache.refresh(start.Add(30*time.Second), false, scan) || scans != 2 {
		t.Fatal("periodic scan did not detect conflict")
	}
	running = false
	now := start.Add(31 * time.Second)
	if !cache.refresh(now, false, scan) || scans != 2 {
		t.Fatal("known conflict must block every write until refreshed")
	}
	if cache.refresh(now, true, scan) || scans != 3 {
		t.Fatal("explicit rescan did not bypass the cache")
	}
}

func TestNativeSnapshotWhileBackendLocked(t *testing.T) {
	now := time.Now()
	n := &NativeBackend{worker: &win32.Worker{}, writes: true, settings: domain.DefaultSettings()}
	n.publishSnapshot(now)
	initial := n.published.Load()
	n.publishSnapshot(now)
	if n.published.Load() != initial {
		t.Fatal("unchanged maintenance republished snapshot")
	}
	b := &Backend{mode: "native", native: n}
	d := newDispatcher(b.Request, nil, true)
	defer d.close()
	n.mu.Lock()
	b.mu.Lock()
	reply := make(chan Reply, 1)
	go func() {
		err := d.enqueue(Request{Action: "snapshot", SinceVersion: &initial.version}, "delta", func(r Reply) { reply <- r })
		if err != nil {
			reply <- makeReply("delta", nil, err)
		}
	}()
	select {
	case got := <-reply:
		data, err := json.Marshal(got)
		if err != nil || string(data) != `{"Id":"delta","Snapshot":{"unchanged":true,"stateVersion":1}}` {
			t.Errorf("unexpected wire reply %s (%v)", data, err)
		}
	case <-time.After(time.Second):
		t.Error("snapshot blocked on a backend mutex")
	}
	b.mu.Unlock()
	n.warning = "readback error"
	n.settings.LinkWeights["display"] = 0.5
	n.publishSnapshot(now)
	n.mu.Unlock()
	for _, since := range []*uint64{nil, &initial.version} {
		full, err := n.Request(Request{Action: "snapshot", SinceVersion: since})
		var decoded struct {
			domain.Snapshot
			Version uint64 `json:"stateVersion"`
		}
		if err != nil || json.Unmarshal(full, &decoded) != nil || decoded.Version != 2 || decoded.Warning == nil || *decoded.Warning != n.warning || decoded.Settings.LinkWeights["display"] != 0.5 {
			t.Fatalf("full snapshot missing updated state: %s (%v)", full, err)
		}
	}
	if bytes.Contains(initial.full, []byte("readback error")) || bytes.Contains(initial.full, []byte(`"display":0.5`)) {
		t.Fatal("earlier snapshot mutated after publication")
	}
}

func TestNativeSnapshotConcurrentPublication(t *testing.T) {
	n := &NativeBackend{worker: &win32.Worker{}, writes: true}
	now := time.Now()
	n.publishSnapshot(now)
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			var version uint64
			for range 100 {
				data, err := n.Request(Request{Action: "snapshot", SinceVersion: &version})
				var result struct {
					Version   uint64 `json:"stateVersion"`
					Unchanged bool   `json:"unchanged"`
					Settings  *domain.Settings
				}
				if err != nil || json.Unmarshal(data, &result) != nil || result.Version < version ||
					(result.Unchanged && result.Version != version) ||
					(!result.Unchanged && (result.Settings == nil || uint64(result.Settings.Revision)+1 != result.Version)) {
					t.Errorf("inconsistent publication: %s (%v)", data, err)
					return
				}
				version = result.Version
			}
		})
	}
	for range 100 {
		n.mu.Lock()
		n.settings.Revision++
		n.publishSnapshot(now)
		n.mu.Unlock()
	}
	readers.Wait()
}
