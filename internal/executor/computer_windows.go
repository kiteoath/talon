//go:build windows

package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// errDesktopLocked is the contract's DESKTOP_LOCKED error. The error text is
// written verbatim into the executor's {"error":"..."} envelope.
var errDesktopLocked = errors.New("DESKTOP_LOCKED")

// SendInput and the small user32 helpers that are specific to input injection
// live here. The screenshot implementation already owns GetSystemMetrics,
// OpenInputDesktop and the DPI-awareness setup; reusing those procs keeps one
// definition of the screen geometry in this package.
var (
	computerUser32 = windows.NewLazySystemDLL("user32.dll")

	procSendInput                 = computerUser32.NewProc("SendInput")
	procGetUserObjectInformationW = computerUser32.NewProc("GetUserObjectInformationW")
	procGetProcessWindowStation   = computerUser32.NewProc("GetProcessWindowStation")
	procVkKeyScanW                = computerUser32.NewProc("VkKeyScanW")
	procMapVirtualKeyW            = computerUser32.NewProc("MapVirtualKeyW")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseMove        = 0x0001
	mouseLeftDown    = 0x0002
	mouseLeftUp      = 0x0004
	mouseRightDown   = 0x0008
	mouseRightUp     = 0x0010
	mouseMiddleDown  = 0x0020
	mouseMiddleUp    = 0x0040
	mouseWheel       = 0x0800
	mouseVirtualDesk = 0x4000
	mouseAbsolute    = 0x8000

	keyExtended = 0x0001
	keyUp       = 0x0002
	keyUnicode  = 0x0004

	// GetSystemMetrics indexes for the virtual desktop. The screenshot path
	// uses SM_CXSCREEN/SM_CYSCREEN (primary monitor); computer.act must span
	// all monitors, so it uses the virtual-screen metrics instead.
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79

	desktopReadObjects = 0x0001
	uoiName            = 2
)

// virtualKey is a Windows virtual-key code.
type virtualKey uint16

const (
	vkBack     virtualKey = 0x08
	vkTab      virtualKey = 0x09
	vkReturn   virtualKey = 0x0D
	vkMenu     virtualKey = 0x12
	vkEscape   virtualKey = 0x1B
	vkSpace    virtualKey = 0x20
	vkPrior    virtualKey = 0x21
	vkNext     virtualKey = 0x22
	vkEnd      virtualKey = 0x23
	vkHome     virtualKey = 0x24
	vkLeft     virtualKey = 0x25
	vkUp       virtualKey = 0x26
	vkRight    virtualKey = 0x27
	vkDown     virtualKey = 0x28
	vkInsert   virtualKey = 0x2D
	vkDelete   virtualKey = 0x2E
	vkLWin     virtualKey = 0x5B
	vkF1       virtualKey = 0x70
	vkLShift   virtualKey = 0xA0
	vkLControl virtualKey = 0xA2
)

// The INPUT structure is a tagged union. MOUSEINPUT is the largest member:
// 24 bytes on 32-bit and 32 bytes on 64-bit (dwExtraInfo is pointer-sized and
// 8-byte aligned). Carrying a MOUSEINPUT gives the union the right size and
// alignment; keyboard records are written over the beginning of that field.
// The resulting INPUT is 28 bytes on 32-bit and 40 on 64-bit, which is exactly
// what SendInput's cbSize parameter expects.
type mouseInput struct {
	dx        int32
	dy        int32
	mouseData uint32
	flags     uint32
	time      uint32
	extraInfo uintptr
}

type keybdInput struct {
	vk        uint16
	scan      uint16
	flags     uint32
	time      uint32
	extraInfo uintptr
}

type input struct {
	typ   uint32
	mouse mouseInput
}

type screenRect struct {
	width  int
	height int
}

type screenSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type computerActParams struct {
	Action     string  `json:"action"`
	X          *int    `json:"x"`
	Y          *int    `json:"y"`
	Button     string  `json:"button"`
	Count      *int    `json:"count"`
	Text       *string `json:"text"`
	Keys       *string `json:"keys"`
	Delta      *int    `json:"delta"`
	FromX      *int    `json:"from_x"`
	FromY      *int    `json:"from_y"`
	ToX        *int    `json:"to_x"`
	ToY        *int    `json:"to_y"`
	DurationMS *int    `json:"duration_ms"`

	// Additive cua-driver addressing fields. They are ignored by the legacy
	// coordinate/key/type/scroll/drag paths.
	Window         *string `json:"window"`
	Element        *string `json:"element"`
	ElementIndex   *int    `json:"element_index"`
	SnapshotID     *string `json:"snapshot_id"`
	Match          string  `json:"match"`
	Role           *string `json:"role"`
	Query          string  `json:"query"`
	MaxElements    *int    `json:"max_elements"`
	WithScreenshot bool    `json:"with_screenshot"`
	TimeoutMS      *int    `json:"timeout_ms"`
}

type computerActResult struct {
	OK     bool       `json:"ok"`
	Action string     `json:"action"`
	Screen screenSize `json:"screen"`
}

// computerInputMu keeps one action's modifier state, drag, and typing from
// interleaving with another concurrent invocation. SendInput itself is safe,
// but a key held by one action must not be seen by the other.
var computerInputMu sync.Mutex

// inputDesktopProbe is a variable so the locked path can be tested without
// locking the developer's workstation. Production code always uses
// checkInputDesktop.
var inputDesktopProbe = checkInputDesktop

func invalidParams(format string, args ...any) error {
	if len(args) == 0 {
		return errors.New("invalid params: " + format)
	}
	return fmt.Errorf("invalid params: "+format, args...)
}

// checkInputDesktop implements the contract's lock check: the input desktop
// must exist, must not be a secure/logon desktop, and the process must be on
// WinSta0 (the interactive window station) rather than a service window
// station. OpenInputDesktop alone can succeed on the Winlogon desktop for some
// callers, so the desktop name check is deliberate.
func checkInputDesktop() error {
	h, _, _ := procOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if h == 0 {
		return errDesktopLocked
	}
	defer func() { _, _, _ = procCloseDesktop.Call(h) }()

	if desktopLockedName(userObjectName(h)) {
		return errDesktopLocked
	}
	if !interactiveWindowStation() {
		return errDesktopLocked
	}
	return nil
}

func desktopLockedName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "winlogon", "screen-saver", "screensaver", "disconnect":
		return true
	}
	return false
}

// interactiveWindowStation reports whether the process is attached to
// WinSta0, the only window station that can receive user input.
func interactiveWindowStation() bool {
	h, _, _ := procGetProcessWindowStation.Call()
	if h == 0 {
		// Do not turn an information failure into a false DESKTOP_LOCKED;
		// OpenInputDesktop and the desktop-name check already ran.
		return true
	}
	name := userObjectName(h)
	if name == "" {
		return true
	}
	return strings.EqualFold(name, "WinSta0")
}

func userObjectName(h uintptr) string {
	var buf [256]uint16
	var needed uint32
	r, _, _ := procGetUserObjectInformationW.Call(
		h,
		uoiName,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)),
	)
	if r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

func virtualScreenRect() (screenRect, error) {
	ensureDPIAware()
	metric := func(index uintptr) int {
		v, _, _ := procGetSystemMetrics.Call(index)
		return int(int32(v))
	}
	r := screenRect{
		width:  metric(smCXVirtualScreen),
		height: metric(smCYVirtualScreen),
	}
	if r.width <= 0 || r.height <= 0 {
		return screenRect{}, fmt.Errorf("bad virtual screen metrics: %dx%d", r.width, r.height)
	}
	return r, nil
}

func (r screenRect) contains(x, y int) bool {
	return x >= 0 && y >= 0 && x < r.width && y < r.height
}

func (r screenRect) size() screenSize {
	return screenSize{Width: r.width, Height: r.height}
}

// absoluteCoordinate maps a virtual-desktop top-left-relative pixel to the
// 0..65535 range used by MOUSEEVENTF_ABSOLUTE. Using width-1 means the last
// pixel maps to 65535 rather than being rounded onto the monitor edge.
func absoluteCoordinate(pos, size int) uint32 {
	if size <= 1 {
		return 0
	}
	denom := int64(size - 1)
	n := (int64(pos)*65535 + denom/2) / denom
	if n < 0 {
		n = 0
	}
	if n > 65535 {
		n = 65535
	}
	return uint32(n)
}

func makeMoveInput(x, y int, rect screenRect) input {
	return input{
		typ: inputMouse,
		mouse: mouseInput{
			dx:    int32(absoluteCoordinate(x, rect.width)),
			dy:    int32(absoluteCoordinate(y, rect.height)),
			flags: mouseMove | mouseAbsolute | mouseVirtualDesk,
		},
	}
}

func makeMouseInput(flags uint32, data uint32) input {
	return input{
		typ:   inputMouse,
		mouse: mouseInput{flags: flags, mouseData: data},
	}
}

func makeKeyInput(vk, scan uint16, flags uint32) input {
	in := input{typ: inputKeyboard}
	kb := keybdInput{vk: vk, scan: scan, flags: flags}
	*(*keybdInput)(unsafe.Pointer(&in.mouse)) = kb
	return in
}

func keyEvent(vk virtualKey, up, extended bool) input {
	scan, _, _ := procMapVirtualKeyW.Call(uintptr(vk), 0) // MAPVK_VK_TO_VSC
	flags := uint32(0)
	if extended {
		flags |= keyExtended
	}
	if up {
		flags |= keyUp
	}
	return makeKeyInput(uint16(vk), uint16(scan), flags)
}

func unicodeEvent(unit uint16, up bool) input {
	flags := uint32(keyUnicode)
	if up {
		flags |= keyUp
	}
	return makeKeyInput(0, unit, flags)
}

func sendInputs(events []input) error {
	if len(events) == 0 {
		return nil
	}
	// Guard the hand-built layout against an unexpected architecture. A wrong
	// cbSize makes SendInput reject every event with ERROR_INVALID_PARAMETER.
	want := uintptr(28)
	if unsafe.Sizeof(uintptr(0)) == 8 {
		want = 40
	}
	if got := unsafe.Sizeof(input{}); got != want {
		return fmt.Errorf("unsupported INPUT layout: got %d bytes, want %d", got, want)
	}

	r, _, callErr := procSendInput.Call(
		uintptr(len(events)),
		uintptr(unsafe.Pointer(&events[0])),
		unsafe.Sizeof(input{}),
	)
	if int(r) == len(events) {
		return nil
	}
	return fmt.Errorf("SendInput injected %d of %d events (input may be blocked by an elevated window): %v",
		int(r), len(events), callErr)
}

// computerAct implements the Windows side of computer.act.
func computerAct(ctx context.Context, raw json.RawMessage) (any, error) {
	var p computerActParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, invalidParams("cannot decode params: %v", err)
		}
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		return nil, invalidParams("action is required")
	}

	// Additive plugin path (tree / element click). It must run before the
	// input-desktop probe because cua-driver performs its own background
	// action and does not depend on this process's SendInput desktop.
	if result, handled, err := cuaAction(ctx, action, &p); handled {
		return result, err
	}

	execute, err := buildComputerAction(action, &p)
	if err != nil {
		return nil, err
	}

	computerInputMu.Lock()
	defer computerInputMu.Unlock()

	// Contract: every action checks the input desktop before it executes.
	if err := inputDesktopProbe(); err != nil {
		return nil, err
	}
	rect, err := virtualScreenRect()
	if err != nil {
		return nil, err
	}
	if err := execute(rect); err != nil {
		return nil, err
	}
	return computerActResult{OK: true, Action: action, Screen: rect.size()}, nil
}

func buildComputerAction(action string, p *computerActParams) (func(screenRect) error, error) {
	switch action {
	case "click":
		if p.X == nil || p.Y == nil {
			return nil, invalidParams("click requires x and y")
		}
		button := strings.ToLower(strings.TrimSpace(p.Button))
		if button == "" {
			button = "left"
		}
		down, up, ok := mouseButtonFlags(button)
		if !ok {
			return nil, invalidParams("button must be left, right or middle, got %q", p.Button)
		}
		count := 1
		if p.Count != nil {
			count = *p.Count
		}
		if count != 1 && count != 2 {
			return nil, invalidParams("count must be 1 or 2, got %d", count)
		}
		x, y := *p.X, *p.Y
		return func(rect screenRect) error {
			if !rect.contains(x, y) {
				return invalidParams("click coordinates (%d,%d) outside virtual screen %dx%d", x, y, rect.width, rect.height)
			}
			return doClick(x, y, rect, down, up, count)
		}, nil

	case "type":
		if p.Text == nil {
			return nil, invalidParams("type requires text")
		}
		text := *p.Text
		return func(screenRect) error {
			return doType(text)
		}, nil

	case "key":
		if p.Keys == nil || strings.TrimSpace(*p.Keys) == "" {
			return nil, invalidParams("key requires keys")
		}
		chord, err := parseKeyChord(*p.Keys)
		if err != nil {
			return nil, err
		}
		return func(screenRect) error {
			return doKey(chord)
		}, nil

	case "scroll":
		if p.Delta == nil {
			return nil, invalidParams("scroll requires delta")
		}
		delta := *p.Delta
		if delta == 0 {
			return nil, invalidParams("delta must not be 0")
		}
		if int64(delta)*120 > math.MaxInt32 || int64(delta)*120 < math.MinInt32 {
			return nil, invalidParams("delta %d is too large", delta)
		}
		if (p.X == nil) != (p.Y == nil) {
			return nil, invalidParams("scroll x and y must be supplied together or both omitted")
		}
		var x, y *int
		if p.X != nil {
			x, y = p.X, p.Y
		}
		return func(rect screenRect) error {
			if x != nil && !rect.contains(*x, *y) {
				return invalidParams("scroll coordinates (%d,%d) outside virtual screen %dx%d", *x, *y, rect.width, rect.height)
			}
			return doScroll(x, y, rect, delta)
		}, nil

	case "drag":
		if p.FromX == nil || p.FromY == nil || p.ToX == nil || p.ToY == nil {
			return nil, invalidParams("drag requires from_x, from_y, to_x and to_y")
		}
		duration := 300
		if p.DurationMS != nil {
			duration = *p.DurationMS
		}
		if duration < 0 {
			return nil, invalidParams("duration_ms must be >= 0, got %d", duration)
		}
		if duration == 0 {
			duration = 300
		}
		fx, fy, tx, ty := *p.FromX, *p.FromY, *p.ToX, *p.ToY
		return func(rect screenRect) error {
			if !rect.contains(fx, fy) {
				return invalidParams("drag start (%d,%d) outside virtual screen %dx%d", fx, fy, rect.width, rect.height)
			}
			if !rect.contains(tx, ty) {
				return invalidParams("drag end (%d,%d) outside virtual screen %dx%d", tx, ty, rect.width, rect.height)
			}
			return doDrag(fx, fy, tx, ty, rect, duration)
		}, nil

	default:
		return nil, invalidParams("unknown action %q", action)
	}
}

func mouseButtonFlags(button string) (down, up uint32, ok bool) {
	switch button {
	case "left":
		return mouseLeftDown, mouseLeftUp, true
	case "right":
		return mouseRightDown, mouseRightUp, true
	case "middle":
		return mouseMiddleDown, mouseMiddleUp, true
	default:
		return 0, 0, false
	}
}

func doClick(x, y int, rect screenRect, down, up uint32, count int) error {
	events := make([]input, 0, 1+count*2)
	events = append(events, makeMoveInput(x, y, rect))
	for i := 0; i < count; i++ {
		events = append(events, makeMouseInput(down, 0), makeMouseInput(up, 0))
	}
	return sendInputs(events)
}

func doType(text string) error {
	if text == "" {
		return nil
	}
	events := make([]input, 0, len(text)*2)
	for _, r := range text {
		switch r {
		case '\r':
			// A Windows text box gets CRLF through VK_RETURN; a bare CR adds
			// nothing useful.
			continue
		case '\n':
			events = append(events, keyEvent(vkReturn, false, false), keyEvent(vkReturn, true, false))
		case '\t':
			events = append(events, keyEvent(vkTab, false, false), keyEvent(vkTab, true, false))
		default:
			// KEYEVENTF_UNICODE takes UTF-16 code units, not runes. A
			// non-BMP rune becomes two units (surrogate pair).
			for _, unit := range utf16.Encode([]rune{r}) {
				events = append(events, unicodeEvent(unit, false), unicodeEvent(unit, true))
			}
		}
	}
	return sendInputs(events)
}

type keyChord struct {
	mods     []virtualKey
	key      virtualKey
	extended bool
}

func parseKeyChord(s string) (keyChord, error) {
	parts := strings.Split(s, "+")
	chord := keyChord{}
	seenMods := make(map[virtualKey]bool)
	haveKey := false
	shiftRequested := false

	addMod := func(vk virtualKey) {
		if !seenMods[vk] {
			seenMods[vk] = true
			chord.mods = append(chord.mods, vk)
		}
	}

	for _, raw := range parts {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			return keyChord{}, invalidParams("empty component in key %q (use shift+= for '+')", s)
		}
		if vk, ok := modifierKey(name); ok {
			addMod(vk)
			if vk == vkLShift {
				shiftRequested = true
			}
			continue
		}
		if haveKey {
			return keyChord{}, invalidParams("key %q contains more than one non-modifier key", s)
		}
		vk, extended, needShift, ok := keyForName(name)
		if !ok {
			return keyChord{}, invalidParams("unknown key %q", raw)
		}
		chord.key = vk
		chord.extended = extended
		haveKey = true
		if needShift && !shiftRequested {
			addMod(vkLShift)
		}
	}
	if !haveKey {
		return keyChord{}, invalidParams("key %q has no non-modifier key", s)
	}
	return chord, nil
}

func modifierKey(name string) (virtualKey, bool) {
	switch name {
	case "ctrl", "control":
		return vkLControl, true
	case "alt":
		return vkMenu, true
	case "shift":
		return vkLShift, true
	case "win", "windows", "super", "meta":
		return vkLWin, true
	}
	return 0, false
}

func keyForName(name string) (vk virtualKey, extended, needShift, ok bool) {
	switch name {
	case "enter", "return":
		return vkReturn, false, false, true
	case "esc", "escape":
		return vkEscape, false, false, true
	case "tab":
		return vkTab, false, false, true
	case "space", "spacebar":
		return vkSpace, false, false, true
	case "backspace", "back":
		return vkBack, false, false, true
	case "delete", "del":
		return vkDelete, true, false, true
	case "insert", "ins":
		return vkInsert, true, false, true
	case "up":
		return vkUp, true, false, true
	case "down":
		return vkDown, true, false, true
	case "left":
		return vkLeft, true, false, true
	case "right":
		return vkRight, true, false, true
	case "home":
		return vkHome, true, false, true
	case "end":
		return vkEnd, true, false, true
	case "pageup", "pgup":
		return vkPrior, true, false, true
	case "pagedown", "pgdn":
		return vkNext, true, false, true
	}
	if len(name) == 2 && name[0] == 'f' && name[1] >= '1' && name[1] <= '9' {
		n := name[1] - '1'
		if n >= 0 && n <= 8 {
			return vkF1 + virtualKey(n), false, false, true
		}
	}
	if len(name) == 3 && name[0] == 'f' && name[1] == '1' && name[2] >= '0' && name[2] <= '2' {
		return vkF1 + virtualKey(9+(name[2]-'0')), false, false, true
	}

	rs := []rune(name)
	if len(rs) != 1 || rs[0] < 0x20 || rs[0] > 0x7E {
		return 0, false, false, false
	}
	res, _, _ := procVkKeyScanW.Call(uintptr(rs[0]))
	short := int16(res)
	if short == -1 {
		return 0, false, false, false
	}
	vk = virtualKey(byte(short))
	needShift = short&0x100 != 0
	switch vk {
	case vkLeft, vkUp, vkRight, vkDown, vkHome, vkEnd, vkPrior, vkNext, vkInsert, vkDelete:
		extended = true
	}
	return vk, extended, needShift, true
}

func doKey(chord keyChord) error {
	events := make([]input, 0, len(chord.mods)*2+2)
	for _, mod := range chord.mods {
		events = append(events, keyEvent(mod, false, false))
	}
	events = append(events,
		keyEvent(chord.key, false, chord.extended),
		keyEvent(chord.key, true, chord.extended),
	)
	for i := len(chord.mods) - 1; i >= 0; i-- {
		events = append(events, keyEvent(chord.mods[i], true, false))
	}
	return sendInputs(events)
}

func doScroll(x, y *int, rect screenRect, delta int) error {
	events := make([]input, 0, 2)
	if x != nil && y != nil {
		events = append(events, makeMoveInput(*x, *y, rect))
	}
	data := uint32(int32(delta * 120))
	events = append(events, makeMouseInput(mouseWheel, data))
	return sendInputs(events)
}

func doDrag(fromX, fromY, toX, toY int, rect screenRect, durationMS int) error {
	steps := durationMS / 10
	if steps < 10 {
		steps = 10
	}
	if steps > 240 {
		steps = 240
	}
	interval := time.Duration(durationMS) * time.Millisecond / time.Duration(steps)

	events := []input{
		makeMoveInput(fromX, fromY, rect),
		makeMouseInput(mouseLeftDown, 0),
	}
	if err := sendInputs(events); err != nil {
		// The button may or may not have gone down; always try to release it
		// so a failed drag cannot leave the desktop with a stuck button.
		_ = sendInputs([]input{makeMouseInput(mouseLeftUp, 0)})
		return err
	}

	released := false
	release := func() {
		if released {
			return
		}
		released = true
		_ = sendInputs([]input{makeMouseInput(mouseLeftUp, 0)})
	}
	defer release()

	for i := 1; i <= steps; i++ {
		x := fromX + (toX-fromX)*i/steps
		y := fromY + (toY-fromY)*i/steps
		if err := sendInputs([]input{makeMoveInput(x, y, rect)}); err != nil {
			return err
		}
		if i < steps && interval > 0 {
			time.Sleep(interval)
		}
	}
	if err := sendInputs([]input{makeMouseInput(mouseLeftUp, 0)}); err != nil {
		return err
	}
	released = true
	return nil
}
