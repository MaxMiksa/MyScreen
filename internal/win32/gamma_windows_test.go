package win32

import (
	"errors"
	"slices"
	"testing"
	"unsafe"
)

func TestColorTransactionLoadsCCDOnceAndDoesNotLeakAcrossApplies(t *testing.T) {
	calls := 0
	load := func() (colorModeSnapshot, error) {
		calls++
		return colorModeSnapshot{
			foldDisplayKey("panel1"): {mode: ColorMode{SDR: calls == 1, TargetIdentity: "first"}},
			foldDisplayKey("panel2"): {mode: ColorMode{SDR: true, TargetIdentity: "second"}},
			foldDisplayKey("clone"):  {err: errors.New("cloned/ambiguous display source")},
		}, nil
	}
	var first, next ColorTransaction
	for device, id := range map[string]string{"PANEL1": "first", "PANEL2": "second"} {
		mode, err := first.mode(device, load)
		if err != nil || !mode.SDR || mode.TargetIdentity != id {
			t.Fatalf("%s = %+v, %v", device, mode, err)
		}
	}
	for _, device := range []string{"clone", "unmapped"} {
		if _, err := first.mode(device, load); err == nil {
			t.Fatalf("unsafe source %s accepted", device)
		}
	}
	if calls != 1 {
		t.Fatalf("snapshot loaded %d times for one apply", calls)
	}
	if mode, err := next.mode("panel1", load); err != nil || mode.SDR || calls != 2 {
		t.Fatalf("next apply reused stale color mode: %+v, %v; %d scans", mode, err, calls)
	}
	failure := errors.New("CCD unavailable")
	var broken ColorTransaction
	for _, device := range []string{"panel1", "panel2"} {
		if _, err := broken.mode(device, func() (colorModeSnapshot, error) {
			calls++
			return nil, failure
		}); !errors.Is(err, failure) {
			t.Fatalf("failed scan did not fail closed: %v", err)
		}
	}
	if calls != 3 {
		t.Fatalf("failed snapshot retried within the same apply: %d scans", calls)
	}
}

func TestScanCCDQueriesOnceAndKeepsPerSourceSafety(t *testing.T) {
	invalid := errors.New("invalid CCD target identity")
	sourceErr := errors.New("CCD source failed")
	sources := []string{"DISPLAY1", "DISPLAY2", "DISPLAY3", "display3", "DISPLAY4"}
	paths := make([][72]byte, len(sources))
	for i := range paths {
		paths[i][0] = byte(i)
	}
	queries, sourceReads, targetReads := 0, 0, 0
	query := func() ([][72]byte, error) { queries++; return paths, nil }
	source := func(p [72]byte) (string, error) { sourceReads++; return sources[p[0]], nil }
	target := func(p [72]byte) (ColorMode, error) {
		targetReads++
		if p[0] == 4 {
			return ColorMode{}, invalid
		}
		return ColorMode{SDR: p[0] != 1, Internal: p[0] == 0, TargetIdentity: sources[p[0]]}, nil
	}
	s, err := readColorModes("", query, source, target)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.mode("display1", nil); err != nil || !got.SDR || !got.Internal || got.TargetIdentity != "DISPLAY1" {
		t.Fatalf("SDR source = %+v, %v", got, err)
	}
	if got, err := s.mode("display2", nil); err != nil || got.SDR || got.Internal {
		t.Fatalf("HDR source = %+v, %v", got, err)
	}
	for device, want := range map[string]string{"display3": "cloned/ambiguous display source", "display4": invalid.Error(), "display5": "CCD mapping not found"} {
		if got, err := s.mode(device, nil); got != (ColorMode{}) || err == nil || err.Error() != want {
			t.Fatalf("%s = %+v, %v; want %s", device, got, err, want)
		}
	}
	if queries != 1 || sourceReads != len(paths) || targetReads != 4 {
		t.Fatalf("queries=%d, sources=%d, targets=%d", queries, sourceReads, targetReads)
	}
	s, err = readColorModes("", query, func(p [72]byte) (string, error) {
		if p[0] == 4 {
			return "", sourceErr
		}
		return source(p)
	}, target)
	if got, err := s.mode("DISPLAY1", err); got != (ColorMode{}) || !errors.Is(err, sourceErr) {
		t.Fatalf("unclassified path must invalidate the snapshot: %+v, %v", got, err)
	}
}

func TestCCDLayouts(t *testing.T) {
	if unsafe.Sizeof(sourceName{}) != 84 || unsafe.Sizeof(targetName{}) != 420 || unsafe.Sizeof(colorInfo{}) != 32 || unsafe.Sizeof(monitorInfo{}) != 104 || unsafe.Sizeof(displayDevice{}) != 840 || unsafe.Sizeof(physical{}) != 264 {
		t.Fatal("Windows interop structure layout changed")
	}
}
func TestWarmRampWindowsEnvelope(t *testing.T) {
	original := make([]uint16, 768)
	for c := 0; c < 3; c++ {
		for i := 0; i < 256; i++ {
			original[c*256+i] = uint16(i * 257)
		}
	}
	neutral, err := warmRamp(original, 6500)
	if err != nil || !slices.Equal(neutral, original) {
		t.Fatal("neutral must preserve baseline")
	}
	for _, kelvin := range []int{2700, 3200, 4500, 5600} {
		ramp, err := warmRamp(original, kelvin)
		if err != nil {
			t.Fatal(err)
		}
		for c := 0; c < 3; c++ {
			for i := 0; i < 256; i++ {
				v := int(ramp[c*256+i])
				if abs(v-i*257) > 32768 {
					t.Fatalf("outside Windows envelope: %dK", kelvin)
				}
				if i > 0 && ramp[c*256+i] < ramp[c*256+i-1] {
					t.Fatal("nonmonotonic ramp")
				}
			}
		}
		if slices.Equal(ramp, original) {
			t.Fatal("warm target must change table")
		}
	}
	if _, err := warmRamp(original[:767], 4500); err == nil {
		t.Fatal("invalid length accepted")
	}
}
