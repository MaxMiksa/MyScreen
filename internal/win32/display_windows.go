//go:build windows

package win32

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"
)

var user32 = windows.NewLazySystemDLL("user32.dll")
var dxva = windows.NewLazySystemDLL("dxva2.dll")
var kernel = windows.NewLazySystemDLL("kernel32.dll")
var gdi = windows.NewLazySystemDLL("gdi32.dll")

// Go's Windows callback trampolines cannot be freed. Reuse one across scans.
var monitorEnumerations sync.Map
var monitorEnumToken atomic.Uintptr
var monitorCallback = syscall.NewCallback(func(handle, dc, rect, token uintptr) uintptr {
	if value, ok := monitorEnumerations.Load(token); ok {
		return value.(func(uintptr) uintptr)(handle)
	}
	return 0
})

func enumerateMonitors(visit func(uintptr) uintptr) error {
	token := monitorEnumToken.Add(1)
	monitorEnumerations.Store(token, visit)
	defer monitorEnumerations.Delete(token)
	ok, _, err := user32.NewProc("EnumDisplayMonitors").Call(0, 0, monitorCallback, token)
	if ok == 0 {
		return err
	}
	return nil
}

type Rect struct{ Left, Top, Right, Bottom int32 }
type monitorInfo struct {
	Size          uint32
	Monitor, Work Rect
	Flags         uint32
	Device        [32]uint16
}
type displayDevice struct {
	Size        uint32
	Name        [32]uint16
	Description [128]uint16
	Flags       uint32
	ID          [128]uint16
	Key         [128]uint16
}
type physical struct {
	Handle      uintptr
	Description [128]uint16
}
type Display struct {
	Id               string
	Name             string
	GDI              string
	Primary          bool
	Bounds           Rect
	DPI              uint32
	Brightness       int
	Method           string
	Error            string
	Gamma            []uint16
	ColorMode        ColorMode
	ColorError       string
	color            *GammaOwner
	physical         physical
	minimum, maximum uint32
	wmiName          string
	levels           []uint8
	wmiVerified      bool
}
type Result struct {
	Displays []*Display
	Error    error
}
type job struct {
	fn   func() error
	done chan error
}

// Worker owns every DDC handle and COM reference on one locked OS thread.
// Calls do not have a fake cancellation timeout: Close queues behind all work.
type Worker struct {
	mu          sync.RWMutex
	closed      bool
	queue       chan job
	done        chan struct{}
	Displays    []*Display
	service     *ole.IDispatch
	locator     *ole.IDispatch
	err         error
	Trace       func(string, map[string]any)
	TraceID     string
	JournalPath string
	ownership   windows.Handle
	topology    atomic.Pointer[string]
}

func Console() bool {
	r, _, _ := kernel.NewProc("WTSGetActiveConsoleSessionId").Call()
	var session uint32
	err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session)
	return err == nil && uint32(r) != ^uint32(0) && session == uint32(r)
}
func EnableDPI() { user32.NewProc("SetProcessDpiAwarenessContext").Call(^uintptr(3)) }

func CursorPosition() (int32, int32) {
	var point struct{ X, Y int32 }
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&point)))
	return point.X, point.Y
}

// Wails sizes include the native frame; the reused React design uses client DIP.
func ClientOuterSize(hwnd uintptr, width, height int) (int, int) {
	var outer, client Rect
	user32.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&outer)))
	user32.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&client)))
	dpi, _, _ := user32.NewProc("GetDpiForWindow").Call(hwnd)
	if dpi == 0 {
		dpi = 96
	}
	horizontal := float64(outer.Right-outer.Left-client.Right+client.Left) * 96 / float64(dpi)
	vertical := float64(outer.Bottom-outer.Top-client.Bottom+client.Top) * 96 / float64(dpi)
	return width + int(horizontal+0.5), height + int(vertical+0.5)
}
func Identity(device string) (string, error) {
	name, _ := windows.UTF16PtrFromString(device)
	result := ""
	for i := uint32(0); ; i++ {
		var d displayDevice
		d.Size = uint32(unsafe.Sizeof(d))
		ok, _, _ := user32.NewProc("EnumDisplayDevicesW").Call(uintptr(unsafe.Pointer(name)), uintptr(i), uintptr(unsafe.Pointer(&d)), 1)
		if ok == 0 {
			break
		}
		if d.Flags&1 == 0 {
			continue
		}
		parts := strings.Split(windows.UTF16ToString(d.ID[:]), "#")
		if len(parts) != 4 || !strings.EqualFold(parts[0], `\\?\DISPLAY`) || result != "" {
			return "", errors.New("ambiguous display identity")
		}
		result = `DISPLAY\` + parts[1] + `\` + parts[2]
	}
	if result == "" {
		return "", errors.New("missing display identity")
	}
	return result, nil
}
func (d *Display) ensure() error {
	if !Console() {
		return errors.New("not physical console session")
	}
	id, err := Identity(d.GDI)
	if err != nil || !strings.EqualFold(id, d.Id) {
		return errors.New("physical display mapping changed; rescan required")
	}
	return nil
}
func NewWorker() (*Worker, error) {
	if !Console() {
		return nil, errors.New("only physical console session may enumerate hardware")
	}
	w := &Worker{queue: make(chan job, 32), done: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(w.done)
		defer func() {
			if w.ownership != 0 {
				windows.ReleaseMutex(w.ownership)
				windows.CloseHandle(w.ownership)
			}
		}()
		err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
		if err != nil {
			ready <- err
			return
		}
		defer ole.CoUninitialize()
		unknown, err := oleutil.CreateObject("WbemScripting.SWbemLocator")
		if err == nil {
			w.locator, err = unknown.QueryInterface(ole.IID_IDispatch)
			unknown.Release()
		}
		if err == nil {
			var v *ole.VARIANT
			v, err = oleutil.CallMethod(w.locator, "ConnectServer", ".", `root\wmi`)
			if err == nil {
				w.service = v.ToIDispatch()
			}
		}
		if w.service != nil {
			defer w.service.Release()
		}
		if w.locator != nil {
			defer w.locator.Release()
		}
		w.err = err
		err = w.scan(enumerateDisplayIdentities())
		ready <- err
		if err != nil {
			w.release()
			return
		}
		for j := range w.queue {
			j.done <- j.fn()
		}
		w.release()
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return w, nil
}
func (w *Worker) Call(fn func() error) error {
	w.mu.RLock()
	if w.closed {
		w.mu.RUnlock()
		return errors.New("hardware worker stopped")
	}
	j := job{fn: fn, done: make(chan error, 1)}
	select {
	case w.queue <- j:
	case <-w.done:
		w.mu.RUnlock()
		return errors.New("hardware worker stopped")
	}
	w.mu.RUnlock()
	select {
	case err := <-j.done:
		return err
	case <-w.done:
		return errors.New("hardware worker stopped")
	}
}
func (w *Worker) Close() {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()
	<-w.done
}

// Shares the existing C# entry's exclusion name. While Go owns the handle,
// launching that original entry cannot create a second hardware core.
func (w *Worker) AcquireHardware() error {
	return w.Call(func() error {
		name, err := windows.UTF16PtrFromString(`Local\MonitorsFocus.` + os.Getenv("USERNAME"))
		if err != nil {
			return err
		}
		handle, err := windows.CreateMutex(nil, true, name)
		if err != nil {
			if handle != 0 {
				windows.CloseHandle(handle)
			}
			return fmt.Errorf("hardware ownership unavailable: %w", err)
		}
		w.ownership = handle
		return nil
	})
}
func (w *Worker) callNamed(name string, fields map[string]any, fn func() error) error {
	queued := time.Now()
	traceID := w.TraceID
	sink := w.Trace
	return w.Call(func() error {
		start := time.Now()
		fields["traceId"] = traceID
		fields["operation"] = name
		fields["queueMs"] = start.Sub(queued).Milliseconds()
		if sink != nil {
			sink("hardware-start", fields)
		}
		err := fn()
		result := map[string]any{}
		for k, v := range fields {
			result[k] = v
		}
		result["elapsedMs"] = time.Since(start).Milliseconds()
		if err != nil {
			result["error"] = err.Error()
		}
		if sink != nil {
			sink("hardware-end", result)
		}
		return err
	})
}

// Re-scan in the owning worker after every outstanding command has drained.
// Restore only owned, still-identified tables; errors are retained for the caller.
func (w *Worker) Rescan() error {
	return w.RescanWithNormalBacklights(nil)
}

// RescanWithNormalBacklights withdraws specified compensation before restoring
// owned gamma. The controller only supplies targets with applied compensation.
func (w *Worker) RescanWithNormalBacklights(normal map[string]int) error {
	return w.callNamed("rescan", map[string]any{}, func() error {
		if !Console() {
			return errors.New("not physical console session")
		}
		identities := enumerateDisplayIdentities()
		if err := identities.strictError(); err != nil {
			return err
		}
		var handles map[string]uintptr
		if len(normal) > 0 {
			handles = make(map[string]uintptr, len(identities.displays))
			for _, monitor := range identities.displays {
				handles[monitor.device] = monitor.handle
			}
		}
		var bindings displayBindings
		var failures []error
		for _, d := range w.Displays {
			if d.color == nil {
				continue
			}
			if bindings == nil {
				// GDI numbers may have changed. Resolve owners by PnP ID.
				bindings = identities.bindings()
			}
			device, err := displayBinding(bindings, d.Id)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if target, ok := normal[d.Id]; ok {
				if err := w.withdrawRescanBacklight(d, device, handles[device], target); err != nil {
					failures = append(failures, err)
					continue // Never restore gamma with compensation still active.
				}
			}
			if err := w.restoreGammaAt(d, device); err != nil {
				failures = append(failures, err)
			}
		}
		// Keep the old identities and color owners on any restoration failure.
		// A new scan must never adopt an unrestored warm table as its baseline.
		if len(failures) != 0 {
			return errors.Join(failures...)
		}
		if bindings != nil {
			// Do not reuse pre-restore handles if restoring gamma took time.
			identities = enumerateDisplayIdentities()
		}
		w.release()
		w.Displays = nil
		return w.scan(identities)
	})
}

func (w *Worker) withdrawRescanBacklight(d *Display, device string, handle uintptr, target int) error {
	if strings.EqualFold(d.GDI, device) {
		return w.setBrightness(d, target)
	}
	// WMI is addressed by InstanceName. A DDC handle, on the other hand,
	// must never be moved to another GDI binding; open a fresh one instead.
	rebound := *d
	rebound.GDI = device
	rebound.physical = physical{}
	if rebound.wmiName == "" {
		if handle == 0 || rebound.Method != "DDC/CI" {
			return errors.New("cannot rebind compensated physical monitor")
		}
		info, ok := readMonitorInfo(handle)
		if !ok || !strings.EqualFold(windows.UTF16ToString(info.Device[:]), device) {
			return errors.New("display mapping changed while withdrawing compensation")
		}
		if err := rebound.ensure(); err != nil {
			return err
		}
		if !acquirePhysical(handle, &rebound.physical) {
			return errors.New("cannot identify DDC handle while withdrawing compensation")
		}
		defer dxva.NewProc("DestroyPhysicalMonitor").Call(rebound.physical.Handle)
		if err := w.read(&rebound); err != nil {
			return err
		}
		if rebound.Brightness <= target {
			return nil
		}
	}
	return w.setBrightness(&rebound, target)
}

// TopologySignature is from the most recent successful scan, without I/O.
func (w *Worker) TopologySignature() string {
	if signature := w.topology.Load(); signature != nil {
		return *signature
	}
	return ""
}

func (w *Worker) restoreGammaAt(d *Display, device string) error {
	// Temporarily rebind only for gamma. On failure, the old DDC handle must
	// remain paired with its old GDI name so subsequent writes still fail closed.
	previous := d.GDI
	d.GDI = device
	defer func() { d.GDI = previous }()
	return w.restoreGamma(d)
}

type displayBindings map[string][]string

func displayBinding(bindings displayBindings, id string) (string, error) {
	devices := bindings[strings.ToUpper(id)]
	if len(devices) != 1 {
		return "", fmt.Errorf("display offline or ambiguous during rescan: %s", id)
	}
	return devices[0], nil
}

type displayIdentity struct {
	handle     uintptr
	device, id string
	bounds     Rect
	flags      uint32
}

type displayIdentities struct {
	displays                      []displayIdentity
	enumErr, infoErr, identityErr error
}

func (s displayIdentities) strictError() error {
	return errors.Join(s.enumErr, s.infoErr, s.identityErr)
}

func (s displayIdentities) bindings() displayBindings {
	bindings := displayBindings{}
	for _, d := range s.displays {
		key := strings.ToUpper(d.id)
		bindings[key] = append(bindings[key], d.device)
	}
	return bindings
}

func readMonitorInfo(handle uintptr) (monitorInfo, bool) {
	var info monitorInfo
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, _ := user32.NewProc("GetMonitorInfoW").Call(handle, uintptr(unsafe.Pointer(&info)))
	return info, ok != 0
}

// Read topology without touching brightness, gamma or physical DDC handles.
func enumerateDisplayIdentities() displayIdentities {
	var result displayIdentities
	result.enumErr = enumerateMonitors(func(handle uintptr) uintptr {
		info, ok := readMonitorInfo(handle)
		if !ok {
			result.infoErr = errors.New("GetMonitorInfo failed during rescan")
			return 1
		}
		device := windows.UTF16ToString(info.Device[:])
		id, err := Identity(device)
		if err != nil {
			result.identityErr = err
			return 1
		}
		result.displays = append(result.displays, displayIdentity{handle, device, id, info.Monitor, info.Flags})
		return 1
	})
	return result
}

// Only identity/topology reads: no DDC transaction, COM call or hardware write.
func DisplaySignature() (string, error) {
	return enumerateDisplayIdentities().signature()
}

func (s displayIdentities) signature() (string, error) {
	if s.enumErr != nil {
		return "", s.enumErr
	}
	rows := make([]string, 0, len(s.displays))
	for _, d := range s.displays {
		rows = append(rows, fmt.Sprintf("%s|%s|%v|%d", d.device, d.id, d.bounds, d.flags))
	}
	sort.Strings(rows)
	return strings.Join(rows, ";"), s.identityErr
}
func (w *Worker) release() {
	for _, d := range w.Displays {
		if d.physical.Handle != 0 {
			dxva.NewProc("DestroyPhysicalMonitor").Call(d.physical.Handle)
			d.physical.Handle = 0
		}
	}
}

func acquirePhysical(handle uintptr, monitor *physical) bool {
	var count uint32
	ok, _, _ := dxva.NewProc("GetNumberOfPhysicalMonitorsFromHMONITOR").Call(handle, uintptr(unsafe.Pointer(&count)))
	if ok == 0 || count != 1 {
		return false
	}
	ok, _, _ = dxva.NewProc("GetPhysicalMonitorsFromHMONITOR").Call(handle, 1, uintptr(unsafe.Pointer(monitor)))
	return ok != 0
}

func (w *Worker) scan(identities displayIdentities) error {
	if identities.enumErr != nil {
		return identities.enumErr
	}
	if len(identities.displays) == 0 {
		return fmt.Errorf("no identified displays: %v", identities.identityErr)
	}
	brightness := readWMIBrightnessSnapshot(w.eachBrightnessRecord)
	colors, colorErr := readColorModes("", queryActivePaths, readSourceName, readTargetColor)
	for _, monitor := range identities.displays {
		handle, device := monitor.handle, monitor.device
		d := &Display{Id: monitor.id, GDI: device, Name: device, Primary: monitor.flags&1 != 0, Bounds: monitor.bounds, DPI: 96, Brightness: -1, Method: "none"}
		var desc displayDevice
		desc.Size = uint32(unsafe.Sizeof(desc))
		p, _ := windows.UTF16PtrFromString(device)
		user32.NewProc("EnumDisplayDevicesW").Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&desc)), 0)
		d.Name = windows.UTF16ToString(desc.Description[:])
		shcore := windows.NewLazySystemDLL("shcore.dll")
		var x, y uint32
		hr, _, _ := shcore.NewProc("GetDpiForMonitor").Call(handle, 0, uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y)))
		if hr == 0 {
			d.DPI = x
		}
		ambiguousWMI := false
		if err := brightness.match(d); err != nil {
			d.Error = err.Error()
			ambiguousWMI = d.wmiName != ""
		}
		if ambiguousWMI {
			d.wmiName = ""
		} else if d.wmiName != "" {
			d.Method = "WMI"
		} else if acquirePhysical(handle, &d.physical) {
			d.Method = "DDC/CI"
			if description := windows.UTF16ToString(d.physical.Description[:]); strings.TrimSpace(description) != "" {
				d.Name = description
			}
		}
		if d.Method != "none" {
			// Keep the live console/PnP recheck before accepting a brightness
			// reading or using the physical handle acquired above.
			err := d.ensure()
			if err == nil {
				if d.Method == "WMI" {
					err = brightness.read(d)
				} else {
					err = readDDCBrightness(d)
				}
			}
			if err != nil {
				d.Error = err.Error()
			} else {
				d.Error = ""
			}
		}
		d.Gamma, _ = ReadGamma(device)
		mode, err := colors.mode(device, colorErr)
		d.ColorMode = mode
		if err != nil {
			d.ColorError = err.Error()
		} else if !strings.EqualFold(d.ColorMode.TargetIdentity, d.Id) {
			d.ColorError = "CCD target mismatch"
		} else {
			if d.ColorMode.Friendly != "" {
				d.Name = d.ColorMode.Friendly
			}
			if d.ColorMode.Internal {
				d.Name = "笔记本屏幕"
			}
		}
		w.Displays = append(w.Displays, d)
	}
	signature, _ := identities.signature()
	w.topology.Store(&signature)
	return nil
}
func (w *Worker) eachWMI(query string, fn func(*ole.IDispatch) error) error {
	if w.service == nil {
		return fmt.Errorf("WMI unavailable: %v", w.err)
	}
	v, err := oleutil.CallMethod(w.service, "ExecQuery", query)
	if err != nil {
		return err
	}
	defer v.Clear()
	collection := v.ToIDispatch()
	return oleutil.ForEach(collection, func(value *ole.VARIANT) error { return fn(value.ToIDispatch()) })
}
func property(d *ole.IDispatch, name string) (*ole.VARIANT, error) {
	if d == nil {
		return nil, errors.New("WMI returned no dispatch object")
	}
	return oleutil.GetProperty(d, name)
}
func textProperty(d *ole.IDispatch, name string) string {
	v, err := property(d, name)
	if err != nil {
		return ""
	}
	defer v.Clear()
	return v.ToString()
}
func numberProperty(d *ole.IDispatch, name string) int {
	v, err := property(d, name)
	if err != nil {
		return -1
	}
	defer v.Clear()
	switch n := v.Value().(type) {
	case uint8:
		return int(n)
	case int32:
		return int(n)
	case uint32:
		return int(n)
	case int16:
		return int(n)
	}
	return -1
}

// Canonicalize by Unicode simple folding, the same equivalence as EqualFold.
func foldDisplayKey(value string) string {
	return strings.Map(func(r rune) rune {
		key := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			key = min(key, next)
		}
		return key
	}, value)
}

type wmiBrightnessRecord struct {
	name       string
	active     bool
	activeErr  error
	levels     []uint8
	levelsErr  error
	brightness int
}

type wmiBrightnessSnapshot struct {
	active     map[string][]wmiBrightnessRecord
	brightness map[string]int
	matchErr   error
	queryErr   error
}

func readWMIBrightnessSnapshot(each func(func(wmiBrightnessRecord)) error) wmiBrightnessSnapshot {
	s := wmiBrightnessSnapshot{active: map[string][]wmiBrightnessRecord{}, brightness: map[string]int{}}
	s.queryErr = each(func(record wmiBrightnessRecord) {
		key := foldDisplayKey(record.name)
		// The previous read used the last exact InstanceName, including inactive
		// entries; only capability matching is restricted to active records.
		s.brightness[key] = record.brightness
		if s.matchErr != nil {
			return
		}
		if record.activeErr != nil {
			s.matchErr = record.activeErr
		} else if record.active {
			s.active[key] = append(s.active[key], record)
			// A provider may append one underscore and an ASCII numeric suffix.
			if i := strings.LastIndexByte(key, '_'); i >= 0 && i+1 < len(key) && strings.Trim(key[i+1:], "0123456789") == "" {
				s.active[key[:i]] = append(s.active[key[:i]], record)
			}
		}
	})
	return s
}

func (w *Worker) eachBrightnessRecord(visit func(wmiBrightnessRecord)) error {
	return w.eachWMI("SELECT * FROM WmiMonitorBrightness", func(item *ole.IDispatch) error {
		record := wmiBrightnessRecord{name: textProperty(item, "InstanceName"), brightness: numberProperty(item, "CurrentBrightness")}
		active, err := property(item, "Active")
		record.activeErr = err
		if err == nil {
			record.active = active.Value() == true
			active.Clear()
			if record.active {
				record.levels, record.levelsErr = brightnessLevels(item)
			}
		}
		visit(record)
		return nil
	})
}

func brightnessLevels(item *ole.IDispatch) ([]uint8, error) {
	levels, err := property(item, "Level")
	if err != nil {
		return nil, err
	}
	defer levels.Clear()
	array := levels.ToArray()
	if array == nil {
		return nil, errors.New("missing brightness levels")
	}
	var result []uint8
	for _, value := range array.ToValueArray() {
		switch n := value.(type) {
		case uint8:
			result = append(result, n)
		case int32:
			result = append(result, uint8(n))
		}
	}
	if len(result) == 0 {
		return nil, errors.New("empty brightness levels")
	}
	return result, nil
}

func (s wmiBrightnessSnapshot) match(d *Display) error {
	for _, record := range s.active[foldDisplayKey(d.Id)] {
		// Preserve the original byte-length guard for a suffixed match
		// (simple-fold equivalents can have different UTF-8 lengths).
		if !strings.EqualFold(d.Id, record.name) &&
			(len(record.name) <= len(d.Id)+1 || !strings.EqualFold(record.name[:len(d.Id)+1], d.Id+"_")) {
			continue
		}
		if d.wmiName != "" {
			return errors.New("multiple WMI matches")
		}
		d.wmiName, d.levels = record.name, record.levels
		if record.levelsErr != nil {
			return record.levelsErr
		}
	}
	if s.matchErr != nil {
		return s.matchErr
	}
	return s.queryErr
}

func (s wmiBrightnessSnapshot) read(d *Display) error {
	d.wmiVerified = false
	if s.queryErr != nil {
		return s.queryErr
	}
	value, ok := s.brightness[foldDisplayKey(d.wmiName)]
	if !ok || value < 0 {
		return errors.New("matched WMI brightness disappeared")
	}
	d.Brightness = value
	d.wmiVerified = true
	return nil
}

func (w *Worker) read(d *Display) error {
	d.wmiVerified = false
	if err := d.ensure(); err != nil {
		return err
	}
	if d.wmiName != "" {
		found := false
		err := w.eachWMI("SELECT * FROM WmiMonitorBrightness", func(item *ole.IDispatch) error {
			if strings.EqualFold(textProperty(item, "InstanceName"), d.wmiName) {
				d.Brightness = numberProperty(item, "CurrentBrightness")
				found = true
			}
			return nil
		})
		if err != nil {
			return err
		}
		if !found || d.Brightness < 0 {
			return errors.New("matched WMI brightness disappeared")
		}
		d.wmiVerified = true
		return nil
	}
	return readDDCBrightness(d)
}

func readDDCBrightness(d *Display) error {
	var current uint32
	for attempt := 0; attempt < 3; attempt++ {
		ok, _, _ := dxva.NewProc("GetMonitorBrightness").Call(d.physical.Handle, uintptr(unsafe.Pointer(&d.minimum)), uintptr(unsafe.Pointer(&current)), uintptr(unsafe.Pointer(&d.maximum)))
		if ok != 0 && d.maximum > d.minimum {
			d.Brightness = int((float64(current-d.minimum) * 100 / float64(d.maximum-d.minimum)) + 0.5)
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("DDC brightness read failed")
}
func (w *Worker) Refresh() error {
	return w.Call(func() error {
		for _, d := range w.Displays {
			if d.Method == "none" {
				continue
			}
			if err := w.read(d); err != nil {
				d.Error = err.Error()
			} else {
				d.Error = ""
			}
		}
		return nil
	})
}
func (w *Worker) Set(id string, value int) error {
	return w.callNamed("brightness", map[string]any{"deviceId": id, "target": value}, func() error {
		if value < 0 || value > 100 {
			return errors.New("invalid brightness")
		}
		var d *Display
		for _, candidate := range w.Displays {
			if candidate.Id == id {
				d = candidate
			}
		}
		if d == nil {
			return errors.New("display not identified")
		}
		return w.setBrightness(d, value)
	})
}

// Only call from the worker thread, with an identified physical binding.
func (w *Worker) setBrightness(d *Display, value int) error {
	if value < 0 || value > 100 {
		return errors.New("invalid brightness")
	}
	if err := d.ensure(); err != nil {
		d.wmiVerified = false
		return err
	}
	if d.wmiName != "" {
		return d.setWMIBrightness(value, func(target uint8) error {
			found := false
			err := w.eachWMI("SELECT * FROM WmiMonitorBrightnessMethods", func(item *ole.IDispatch) error {
				if !strings.EqualFold(textProperty(item, "InstanceName"), d.wmiName) {
					return nil
				}
				found = true
				if err := d.ensure(); err != nil {
					return err
				}
				return invokeBrightness(item, target)
			})
			if err != nil {
				return err
			}
			if !found {
				return errors.New("matched WMI method missing")
			}
			return nil
		}, func(expected int) error {
			return w.verifyBrightness(d, expected)
		})
	} else if d.Method == "DDC/CI" {
		value := d.minimum + uint32(float64(d.maximum-d.minimum)*float64(value)/100+0.5)
		success := false
		for attempt := 0; attempt < 3; attempt++ {
			if err := d.ensure(); err != nil {
				return err
			}
			ok, _, _ := dxva.NewProc("SetMonitorBrightness").Call(d.physical.Handle, uintptr(value))
			if ok != 0 {
				success = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !success {
			return errors.New("DDC brightness write failed")
		}
	} else {
		return errors.New("brightness unsupported")
	}
	return w.verifyBrightness(d, value)
}

func (w *Worker) verifyBrightness(d *Display, expected int) error {
	for attempt := 0; attempt < 10; attempt++ {
		if err := w.read(d); err != nil {
			return err
		}
		if d.Brightness == expected {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return fmt.Errorf("brightness readback mismatch: target %d, actual %d", expected, d.Brightness)
}

func (d *Display) setWMIBrightness(value int, write func(uint8) error, verify func(int) error) error {
	if len(d.levels) == 0 {
		return errors.New("missing WMI brightness levels")
	}
	target := d.levels[0]
	for _, level := range d.levels[1:] {
		if abs(int(level)-value) < abs(int(target)-value) {
			target = level
		}
	}
	if d.wmiVerified && d.Brightness == int(target) {
		return nil
	}
	d.wmiVerified = false
	if err := write(target); err != nil {
		return err
	}
	if err := verify(int(target)); err != nil {
		d.wmiVerified = false
		return err
	}
	return nil
}

// SWbem numeric arguments use VT_I4. This provider can return VT_EMPTY on
// success, so Worker.Set separately requires the actual WMI brightness readback.
func invokeBrightness(item *ole.IDispatch, target uint8) error {
	result, err := oleutil.CallMethod(item, "WmiSetBrightness", int32(1), int32(target))
	if err != nil {
		return err
	}
	defer result.Clear()
	if result.VT == ole.VT_EMPTY || result.VT == ole.VT_NULL {
		return nil
	}
	if result.Value() != int32(0) && result.Value() != uint32(0) {
		return fmt.Errorf("WMI returned %v (VT=%d)", result.Value(), result.VT)
	}
	return nil
}
func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
func ReadGamma(device string) ([]uint16, error) {
	dc, err := openGammaDC(device)
	if err != nil {
		return nil, err
	}
	defer dc.close()
	return dc.read()
}
func ExistingCore() bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return true
	}
	defer windows.CloseHandle(snap)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	err = windows.Process32First(snap, &p)
	for err == nil {
		if strings.EqualFold(windows.UTF16ToString(p.ExeFile[:]), "MonitorsFocus.exe") {
			return true
		}
		err = windows.Process32Next(snap, &p)
	}
	// An incomplete process enumeration is not evidence of exclusive ownership.
	return !errors.Is(err, windows.ERROR_NO_MORE_FILES)
}
