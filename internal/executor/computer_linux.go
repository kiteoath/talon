//go:build linux

package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
)

// computerActParams mirrors the Windows wire shape field-for-field. Pointers
// preserve the difference between an omitted value and an explicit zero.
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

	// Additive cua-driver addressing fields (same wire shape as Windows).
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

type screenSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type computerActResult struct {
	OK     bool       `json:"ok"`
	Action string     `json:"action"`
	Screen screenSize `json:"screen"`
}

// computerInputMu serializes an entire action: a drag must not interleave with
// another action's key or button events, and the temporary keymap must not be
// observed by a concurrent `type`. This is the same package-level lock the
// Windows implementation uses.
var computerInputMu sync.Mutex

func invalidParams(format string, args ...any) error {
	if len(args) == 0 {
		return errors.New("invalid params: " + format)
	}
	return fmt.Errorf("invalid params: "+format, args...)
}

// computerAct implements the Linux side of computer.act with XTest FakeInput.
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
	// Additive plugin path: cua-driver owns its own background delivery, so
	// this runs before the X11 connection/XTest probe.
	if result, handled, err := cuaAction(ctx, action, &p); handled {
		return result, err
	}
	execute, err := buildLinuxComputerAction(action, &p)
	if err != nil {
		return nil, err
	}

	computerInputMu.Lock()
	defer computerInputMu.Unlock()

	// Contract: every action probes the connection before injecting anything.
	// A stale DISPLAY therefore degrades to DESKTOP_UNAVAILABLE, not a panic.
	session, err := openX11()
	if err != nil {
		return nil, errDesktopUnavailable
	}
	defer session.Close()
	if err := xtest.Init(session.conn); err != nil {
		return nil, errors.New("XTEST extension unavailable")
	}
	if err := execute(session); err != nil {
		return nil, err
	}
	return computerActResult{
		OK:     true,
		Action: action,
		Screen: screenSize{Width: session.width, Height: session.height},
	}, nil
}

func buildLinuxComputerAction(action string, p *computerActParams) (func(*x11Session) error, error) {
	switch action {
	case "click":
		if p.X == nil || p.Y == nil {
			return nil, invalidParams("click requires x and y")
		}
		button := strings.ToLower(strings.TrimSpace(p.Button))
		if button == "" {
			button = "left"
		}
		number, ok := x11ButtonNumber(button)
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
		return func(s *x11Session) error {
			if !x11Contains(s, x, y) {
				return invalidParams("click coordinates (%d,%d) outside virtual screen %dx%d", x, y, s.width, s.height)
			}
			return doX11Click(s, x, y, number, count)
		}, nil

	case "type":
		if p.Text == nil {
			return nil, invalidParams("type requires text")
		}
		text := *p.Text
		return func(s *x11Session) error {
			return doX11Type(s, text)
		}, nil

	case "key":
		if p.Keys == nil || strings.TrimSpace(*p.Keys) == "" {
			return nil, invalidParams("key requires keys")
		}
		chord, err := parseX11KeyChord(*p.Keys)
		if err != nil {
			return nil, err
		}
		return func(s *x11Session) error {
			return doX11Key(s, chord)
		}, nil

	case "scroll":
		if p.Delta == nil {
			return nil, invalidParams("scroll requires delta")
		}
		delta := *p.Delta
		if delta == 0 {
			return nil, invalidParams("delta must not be 0")
		}
		if (p.X == nil) != (p.Y == nil) {
			return nil, invalidParams("scroll x and y must be supplied together or both omitted")
		}
		var x, y *int
		if p.X != nil {
			x, y = p.X, p.Y
		}
		return func(s *x11Session) error {
			if x != nil && !x11Contains(s, *x, *y) {
				return invalidParams("scroll coordinates (%d,%d) outside virtual screen %dx%d", *x, *y, s.width, s.height)
			}
			return doX11Scroll(s, x, y, delta)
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
		return func(s *x11Session) error {
			if !x11Contains(s, fx, fy) {
				return invalidParams("drag start (%d,%d) outside virtual screen %dx%d", fx, fy, s.width, s.height)
			}
			if !x11Contains(s, tx, ty) {
				return invalidParams("drag end (%d,%d) outside virtual screen %dx%d", tx, ty, s.width, s.height)
			}
			return doX11Drag(s, fx, fy, tx, ty, duration)
		}, nil

	default:
		return nil, invalidParams("unknown action %q", action)
	}
}

func x11Contains(s *x11Session, x, y int) bool {
	return x >= 0 && y >= 0 && x < s.width && y < s.height
}

func x11ButtonNumber(button string) (byte, bool) {
	switch button {
	case "left":
		return 1, true
	case "middle":
		return 2, true
	case "right":
		return 3, true
	default:
		return 0, false
	}
}

// fake injects one XTest event. libXtst passes None as the root for key and
// button events (coordinates are only meaningful for MotionNotify); doing the
// same avoids any chance of the server warping the pointer to (0,0) before a
// click.
func (s *x11Session) fake(typ, detail byte, root xproto.Window, x, y int) error {
	if x < -32768 || x > 32767 || y < -32768 || y > 32767 {
		return invalidParams("coordinates (%d,%d) exceed X11 int16 range", x, y)
	}
	return xtest.FakeInputChecked(
		s.conn, typ, detail, 0, root,
		int16(x), int16(y), 0,
	).Check()
}

func (s *x11Session) move(x, y int) error {
	return s.fake(xproto.MotionNotify, 0, s.root, x, y)
}

func (s *x11Session) button(button byte, press bool) error {
	typ := byte(xproto.ButtonRelease)
	if press {
		typ = xproto.ButtonPress
	}
	return s.fake(typ, button, 0, 0, 0)
}

func (s *x11Session) tapKey(keycode byte) error {
	if err := s.fake(xproto.KeyPress, keycode, 0, 0, 0); err != nil {
		return err
	}
	return s.fake(xproto.KeyRelease, keycode, 0, 0, 0)
}

// tapKeyWithShift presses a key, wrapping it in Shift when the character sits
// in the shifted column of the current keyboard map (uppercase letters and the
// shifted symbols). Shift is resolved from the live map so layouts that put it
// on a non-default keycode still work.
func (s *x11Session) tapKeyWithShift(m *x11KeyMap, keycode byte, shift bool) error {
	if !shift {
		return s.tapKey(keycode)
	}
	shiftCode, _, ok := m.lookup(xkShiftL)
	if !ok {
		shiftCode = x11DefaultModifierKeycode(xkShiftL)
	}
	if shiftCode == 0 {
		return s.tapKey(keycode)
	}
	if err := s.fake(xproto.KeyPress, shiftCode, 0, 0, 0); err != nil {
		return err
	}
	if err := s.tapKey(keycode); err != nil {
		return err
	}
	return s.fake(xproto.KeyRelease, shiftCode, 0, 0, 0)
}

func doX11Click(s *x11Session, x, y int, button byte, count int) error {
	if err := s.move(x, y); err != nil {
		return err
	}
	for i := 0; i < count; i++ {
		if err := s.button(button, true); err != nil {
			return err
		}
		if err := s.button(button, false); err != nil {
			return err
		}
	}
	return nil
}

func doX11Scroll(s *x11Session, x, y *int, delta int) error {
	if x != nil && y != nil {
		if err := s.move(*x, *y); err != nil {
			return err
		}
	}
	// X11 wheel buttons: 4 = up, 5 = down. Positive delta scrolls down, which
	// matches the contract's "正=下/右".
	button := byte(5)
	if delta < 0 {
		button = 4
	}
	n := delta
	if n < 0 {
		n = -n
	}
	// X11 has no wheel "distance": each unit is one button press. Cap absurd
	// values so a single request cannot lock the input mutex for minutes;
	// normal desktop deltas (typically 1..10) are unaffected.
	if n > 1000 {
		n = 1000
	}
	for i := 0; i < n; i++ {
		if err := s.button(button, true); err != nil {
			return err
		}
		if err := s.button(button, false); err != nil {
			return err
		}
	}
	return nil
}

func doX11Drag(s *x11Session, fromX, fromY, toX, toY, durationMS int) error {
	steps := durationMS / 10
	if steps < 10 {
		steps = 10
	}
	if steps > 240 {
		steps = 240
	}
	interval := time.Duration(durationMS) * time.Millisecond / time.Duration(steps)

	if err := s.move(fromX, fromY); err != nil {
		return err
	}
	if err := s.button(1, true); err != nil {
		return err
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		_ = s.button(1, false)
	}
	defer release()

	for i := 1; i <= steps; i++ {
		x := fromX + (toX-fromX)*i/steps
		y := fromY + (toY-fromY)*i/steps
		if err := s.move(x, y); err != nil {
			return err
		}
		if i < steps && interval > 0 {
			time.Sleep(interval)
		}
	}
	if err := s.button(1, false); err != nil {
		return err
	}
	released = true
	return nil
}

// ---------------------------------------------------------------- keyboard

// x11KeyMap is the server's current keysym-per-keycode table. It is loaded
// once per action so the lookup is consistent while modifiers are pressed.
type x11KeyMap struct {
	first   int
	per     int
	keysyms []xproto.Keysym
}

func loadX11KeyMap(s *x11Session) (*x11KeyMap, error) {
	first := int(s.setup.MinKeycode)
	last := int(s.setup.MaxKeycode)
	if first <= 0 || last < first || last > 255 {
		return nil, errors.New("invalid keyboard range")
	}
	count := last - first + 1
	reply, err := xproto.GetKeyboardMapping(
		s.conn, xproto.Keycode(first), byte(count),
	).Reply()
	if err != nil {
		return nil, err
	}
	per := int(reply.KeysymsPerKeycode)
	if per <= 0 {
		per = 1
	}
	if len(reply.Keysyms) < count*per {
		return nil, errors.New("short keyboard mapping")
	}
	return &x11KeyMap{
		first:   first,
		per:     per,
		keysyms: reply.Keysyms[:count*per],
	}, nil
}

// lookup finds the keycode and shift level for a keysym. A keysym in an odd
// column is produced with Shift on the conventional two-level layout.
func (m *x11KeyMap) lookup(keysym uint32) (keycode byte, shift, ok bool) {
	for i := 0; i < len(m.keysyms)/m.per; i++ {
		for col := 0; col < m.per; col++ {
			if uint32(m.keysyms[i*m.per+col]) == keysym {
				return byte(m.first + i), col%2 == 1, true
			}
		}
	}
	return 0, false, false
}

// x11DefaultModifierKeycode is a last-resort fallback for the standard evdev
// keymap. It is only used when the server's mapping does not contain the
// requested modifier keysym (e.g. an unusually minimal synthetic keymap).
func x11DefaultModifierKeycode(keysym uint32) byte {
	switch keysym {
	case xkControlL:
		return 37
	case xkShiftL:
		return 50
	case xkAltL:
		return 64
	case xkSuperL:
		return 133
	}
	return 0
}

// tempKey is a temporarily repurposed keycode. original is restored even when
// the action fails partway through.
type tempKey struct {
	keycode  byte
	per      int
	original []xproto.Keysym
}

func (s *x11Session) prepareTempKey(m *x11KeyMap) (*tempKey, error) {
	count := len(m.keysyms) / m.per
	index := -1
	// Prefer a keycode with no symbols at all, scanning from the high end of
	// the keycode range (where spare keys normally live).
	for i := count - 1; i >= 0; i-- {
		empty := true
		for col := 0; col < m.per; col++ {
			if m.keysyms[i*m.per+col] != 0 {
				empty = false
				break
			}
		}
		if empty {
			index = i
			break
		}
	}
	if index < 0 {
		// Every keycode has a symbol (rare). Repurposing the highest one is
		// still safe because the original mapping is restored before return.
		index = count - 1
	}
	from := index * m.per
	return &tempKey{
		keycode:  byte(m.first + index),
		per:      m.per,
		original: append([]xproto.Keysym(nil), m.keysyms[from:from+m.per]...),
	}, nil
}

// set maps the temporary keycode to keysym at every shift level. Mapping every
// level means an already held or explicitly requested Shift cannot turn the
// injected character into NoSymbol.
func (s *x11Session) setTempKey(t *tempKey, keysym uint32) error {
	values := make([]xproto.Keysym, t.per)
	for i := range values {
		values[i] = xproto.Keysym(keysym)
	}
	return xproto.ChangeKeyboardMappingChecked(
		s.conn, 1, xproto.Keycode(t.keycode), byte(t.per), values,
	).Check()
}

func (s *x11Session) restoreTempKey(t *tempKey) {
	_ = xproto.ChangeKeyboardMappingChecked(
		s.conn, 1, xproto.Keycode(t.keycode), byte(t.per), t.original,
	).Check()
}

// doX11Type types every rune through the temporary-keymap path. This is the
// only way to send arbitrary Unicode over X11 without cgo or external tools:
// map Unicode keysym -> spare keycode, press/release, restore the mapping.
func doX11Type(s *x11Session, text string) error {
	if text == "" {
		return nil
	}
	m, err := loadX11KeyMap(s)
	if err != nil {
		return err
	}
	temp, err := s.prepareTempKey(m)
	if err != nil {
		return err
	}
	defer s.restoreTempKey(temp)

	// 照 xdotool 的做法：整段注入期间抓住 XTest 控制权，别的客户端无法插进来，
	// 改映射与按键之间不会被打乱。
	grabbed := false
	if err := xtest.GrabControlChecked(s.conn, true).Check(); err == nil {
		grabbed = true
	}
	defer func() {
		if grabbed {
			_ = xtest.GrabControlChecked(s.conn, false).Check()
		}
	}()

	for _, r := range text {
		switch r {
		case '\r':
			continue
		case '\n':
			if err := s.tapNamedKey(m, xkReturn, 36); err != nil {
				return err
			}
			continue
		case '\t':
			if err := s.tapNamedKey(m, xkTab, 23); err != nil {
				return err
			}
			continue
		}
		// 键盘映射里本来就有的字符（ASCII 等）直接按 keycode，完全不改映射。
		if legacy, needShift, ok := x11CharKeysym(r); ok {
			if keycode, shift, found := m.lookup(legacy); found {
				if err := s.tapKeyWithShift(m, keycode, shift || needShift); err != nil {
					return err
				}
				continue
			}
		}
		// 中文等：映射到备用 keycode → 同步 → 按键 → 同步，与 xdotool 同序。
		keysym, ok := x11KeysymForRune(r)
		if !ok {
			continue
		}
		if err := s.setTempKey(temp, keysym); err != nil {
			return err
		}
		s.conn.Sync()
		time.Sleep(20 * time.Millisecond)
		if err := s.tapKey(temp.keycode); err != nil {
			return err
		}
		s.conn.Sync()
		// 等客户端把它处理掉再把备用 keycode 还原成 NoSymbol：
		// 还原太早按键会落在 NoSymbol 上被丢弃，太晚则下一个字符的映射会
		// 抢先改写同一条映射、让上一个按键解析成错误的字符。
		time.Sleep(60 * time.Millisecond)
		s.restoreTempKey(temp)
		s.conn.Sync()
		time.Sleep(15 * time.Millisecond)
	}
	return nil
}

// tempKeySet records the spare keycodes repurposed for one type action so the
// original mapping can be restored even when the action fails partway through.
type tempKeySet struct {
	keycodes []byte
	original [][]xproto.Keysym
	per      int
}

// mapTempKeys assigns one spare keycode per keysym and writes every mapping in
// a burst, then leaves syncing to the caller. Contiguity is not required: real
// keymaps rarely have several adjacent empty keycodes.
func (s *x11Session) mapTempKeys(m *x11KeyMap, keysyms []uint32) (map[uint32]byte, *tempKeySet, error) {
	n := len(keysyms)
	if n == 0 {
		return nil, nil, nil
	}
	count := len(m.keysyms) / m.per
	assigned := make(map[uint32]byte, n)
	set := &tempKeySet{per: m.per}
	used := make(map[int]bool, n)
	for _, ks := range keysyms {
		idx := -1
		// 从高位往下扫空闲 keycode（备用键通常在尾部）。
		for i := count - 1; i >= 0; i-- {
			if used[i] {
				continue
			}
			empty := true
			for col := 0; col < m.per; col++ {
				if m.keysyms[i*m.per+col] != 0 {
					empty = false
					break
				}
			}
			if empty {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, nil, errors.New("no spare keycode for type")
		}
		used[idx] = true
		from := idx * m.per
		original := append([]xproto.Keysym(nil), m.keysyms[from:from+m.per]...)
		kc := byte(m.first + idx)
		values := make([]xproto.Keysym, m.per)
		for i := range values {
			values[i] = xproto.Keysym(ks)
		}
		if err := xproto.ChangeKeyboardMappingChecked(
			s.conn, 1, xproto.Keycode(kc), byte(m.per), values,
		).Check(); err != nil {
			return nil, nil, err
		}
		assigned[ks] = kc
		set.keycodes = append(set.keycodes, kc)
		set.original = append(set.original, original)
	}
	return assigned, set, nil
}

func (s *x11Session) restoreTempKeys(set *tempKeySet) {
	if set == nil {
		return
	}
	for i, kc := range set.keycodes {
		_ = xproto.ChangeKeyboardMappingChecked(
			s.conn, 1, xproto.Keycode(kc), byte(set.per), set.original[i],
		).Check()
	}
}

func (s *x11Session) tapNamedKey(m *x11KeyMap, keysym uint32, fallback byte) error {
	if keycode, _, ok := m.lookup(keysym); ok {
		return s.tapKey(keycode)
	}
	return s.tapKey(fallback)
}

func doX11Key(s *x11Session, chord x11KeyChord) error {
	m, err := loadX11KeyMap(s)
	if err != nil {
		return err
	}

	var pressed []byte
	releaseAll := func() {
		for i := len(pressed) - 1; i >= 0; i-- {
			_ = s.fake(xproto.KeyRelease, pressed[i], 0, 0, 0)
		}
	}
	defer releaseAll()

	shiftPressed := false
	for _, modKeysym := range chord.mods {
		keycode, _, ok := m.lookup(modKeysym)
		if !ok {
			keycode = x11DefaultModifierKeycode(modKeysym)
			if keycode == 0 {
				return invalidParams("modifier keysym %#x is not in the keyboard map", modKeysym)
			}
		}
		if err := s.fake(xproto.KeyPress, keycode, 0, 0, 0); err != nil {
			return err
		}
		pressed = append(pressed, keycode)
		if modKeysym == xkShiftL {
			shiftPressed = true
		}
	}

	keycode, needShift, ok := m.lookup(chord.keysym)
	if !ok {
		// Not in the current map: temporarily map the desired character and
		// press it. Use the direct keysym for shifted characters when the
		// parser knows it, so `!` does not turn into `1`.
		keysym := chord.keysym
		if chord.directKeysym != 0 {
			keysym = chord.directKeysym
		}
		temp, terr := s.prepareTempKey(m)
		if terr != nil {
			return terr
		}
		defer s.restoreTempKey(temp)
		if err := s.setTempKey(temp, keysym); err != nil {
			return err
		}
		time.Sleep(5 * time.Millisecond)
		return s.tapKey(temp.keycode)
	}
	if needShift && !shiftPressed {
		shiftCode, _, ok := m.lookup(xkShiftL)
		if !ok {
			shiftCode = x11DefaultModifierKeycode(xkShiftL)
		}
		if shiftCode == 0 {
			return errors.New("shift keycode unavailable")
		}
		if err := s.fake(xproto.KeyPress, shiftCode, 0, 0, 0); err != nil {
			return err
		}
		pressed = append(pressed, shiftCode)
	}
	return s.tapKey(keycode)
}
