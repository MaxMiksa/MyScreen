//go:build windows

package win32

import (
	"errors"
	"slices"
	"testing"
)

func TestRescanBindingsFollowIdentity(t *testing.T) {
	bindings := displayBindings{
		`DISPLAY\A\ONE`:   {`\\.\DISPLAY2`},
		`DISPLAY\B\TWO`:   {`\\.\DISPLAY1`},
		`DISPLAY\C\CLONE`: {`\\.\DISPLAY3`, `\\.\DISPLAY4`},
	}
	for _, tc := range []struct{ id, device string }{
		{`display\a\one`, `\\.\DISPLAY2`},
		{`DISPLAY\B\TWO`, `\\.\DISPLAY1`},
	} {
		got, err := displayBinding(bindings, tc.id)
		if err != nil || got != tc.device {
			t.Fatalf("%s: got %q, %v; want %q", tc.id, got, err, tc.device)
		}
	}
	for _, id := range []string{`DISPLAY\C\CLONE`, `DISPLAY\OFFLINE`} {
		if got, err := displayBinding(bindings, id); err == nil || got != "" {
			t.Fatalf("unsafe binding accepted for %s: %q, %v", id, got, err)
		}
	}
}

func TestRescanTemporaryBindingDoesNotRetargetOldHandle(t *testing.T) {
	d := &Display{GDI: `\\.\DISPLAY1`, physical: physical{Handle: 123}}
	w := &Worker{}
	if err := w.restoreGammaAt(d, `\\.\DISPLAY2`); err != nil {
		t.Fatal(err)
	}
	if d.GDI != `\\.\DISPLAY1` || d.physical.Handle != 123 {
		t.Fatal("temporary gamma binding escaped into old hardware state")
	}
}

func TestTopologySignatureUsesScanIdentities(t *testing.T) {
	s := displayIdentities{displays: []displayIdentity{
		{device: `\\.\DISPLAY2`, id: `DISPLAY\B\two`, bounds: Rect{-1920, 0, 0, 1080}, flags: 4},
		{device: `\\.\DISPLAY1`, id: `DISPLAY\A\one`, bounds: Rect{0, 0, 2560, 1440}, flags: 3},
	}}
	const want = `\\.\DISPLAY1|DISPLAY\A\one|{0 0 2560 1440}|3;\\.\DISPLAY2|DISPLAY\B\two|{-1920 0 0 1080}|4`
	for range 2 {
		if got, err := s.signature(); got != want || err != nil {
			t.Fatalf("signature = %q, %v; want %q", got, err, want)
		}
		slices.Reverse(s.displays)
	}
	s.identityErr = errors.New("ambiguous identity")
	if got, err := s.signature(); got != want || !errors.Is(err, s.identityErr) {
		t.Fatalf("partial signature = %q, %v", got, err)
	}
	s.enumErr = errors.New("enumeration failed")
	if got, err := s.signature(); got != "" || !errors.Is(err, s.enumErr) {
		t.Fatalf("failed signature = %q, %v", got, err)
	}
}

func TestScanWMIQueriesOnceAndKeepsMatchRules(t *testing.T) {
	queries := 0
	levelErr := errors.New("missing brightness levels")
	s := readWMIBrightnessSnapshot(func(visit func(wmiBrightnessRecord)) error {
		queries++
		for _, row := range []wmiBrightnessRecord{
			{name: "PnP_A_00", active: true, levels: []uint8{0, 50, 100}, brightness: 50},
			{name: "PNP_A_00", brightness: 65}, // last exact reading, not an active match
			{name: "PnP_B", active: true, levels: []uint8{0, 100}, brightness: 100},
			{name: "PnP_C", active: true, levels: []uint8{0, 100}},
			{name: "PnP_C_1", active: true, levels: []uint8{0, 100}},
			{name: "PnP_D_1_extra", active: true, levels: []uint8{0, 100}},
			{name: "PnP_E_1", active: true, levelsErr: levelErr},
		} {
			visit(row)
		}
		return nil
	})
	for _, tc := range []struct {
		id, instance string
		brightness   int
	}{
		{"pnp_a", "PnP_A_00", 65},
		{"pnp_a_00", "PnP_A_00", 65},
		{"pnp_b", "PnP_B", 100},
		{"pnp_d", "", -1},
		{"pnp", "", -1},
	} {
		d := &Display{Id: tc.id, Brightness: -1}
		if err := s.match(d); err != nil || d.wmiName != tc.instance {
			t.Fatalf("%s matched %q: %v", tc.id, d.wmiName, err)
		}
		if tc.instance != "" {
			if err := s.read(d); err != nil || d.Brightness != tc.brightness || len(d.levels) < 2 {
				t.Fatalf("%s brightness = %d, levels = %v: %v", tc.id, d.Brightness, d.levels, err)
			}
		}
	}
	for id, want := range map[string]string{"pnp_c": "multiple WMI matches", "pnp_e": levelErr.Error()} {
		d := &Display{Id: id}
		if err := s.match(d); err == nil || err.Error() != want || d.wmiName == "" {
			t.Fatalf("%s must reject WMI without falling back to DDC: %q, %v", id, d.wmiName, err)
		}
	}
	if queries != 1 {
		t.Fatalf("queries = %d, want 1", queries)
	}
}

func TestScanWMIUnavailableIsNotRetriedPerDisplay(t *testing.T) {
	queries := 0
	unavailable := errors.New("WMI unavailable")
	s := readWMIBrightnessSnapshot(func(func(wmiBrightnessRecord)) error {
		queries++
		return unavailable
	})
	for _, id := range []string{"pnp_a", "pnp_b"} {
		d := &Display{Id: id}
		if err := s.match(d); !errors.Is(err, unavailable) || d.wmiName != "" {
			t.Fatalf("%s should allow DDC fallback: %q, %v", id, d.wmiName, err)
		}
	}
	if queries != 1 {
		t.Fatalf("queries = %d, want 1", queries)
	}
}
func TestWMIWriteSkipsOnlyVerifiedPhysicalLevel(t *testing.T) {
	d := &Display{Brightness: 40, wmiVerified: true, levels: []uint8{0, 40, 60, 100}}
	writes, reads := 0, 0
	physical := uint8(40)
	write := func(target uint8) error {
		writes++
		physical = target
		return nil
	}
	verify := func(target int) error {
		reads++
		if target != int(physical) {
			t.Fatalf("verify %d, wrote %d", target, physical)
		}
		d.Brightness, d.wmiVerified = target, true
		return nil
	}
	for _, logical := range []int{39, 41, 50, 58, 61} {
		if err := d.setWMIBrightness(logical, write, verify); err != nil {
			t.Fatal(err)
		}
	}
	if writes != 1 || reads != 1 || physical != 60 {
		t.Fatalf("writes=%d reads=%d physical=%d", writes, reads, physical)
	}
	// A matching numeric value from a failed readback must not suppress a retry.
	failed := func(int) error {
		d.Brightness, d.wmiVerified = 40, true
		return errors.New("verification failed after a partial read")
	}
	if err := d.setWMIBrightness(39, write, failed); err == nil || d.wmiVerified {
		t.Fatal("failed verification left a trusted value")
	}
	if err := d.setWMIBrightness(41, write, verify); err != nil || writes != 3 || reads != 2 {
		t.Fatalf("unverified target was not written and verified: writes=%d reads=%d err=%v", writes, reads, err)
	}
}
