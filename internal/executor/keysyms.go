package executor

import (
	"fmt"
	"strings"
	"unicode"
)

// X11 keysyms used by computer.act. The values are the core protocol keysym
// constants (see <X11/keysymdef.h>): a key event delivered to an application
// carries one of them, so the input path maps a requested key name to a keysym
// first and then to a keycode via the server's current keyboard mapping.
const (
	xkBackSpace uint32 = 0xff08
	xkTab       uint32 = 0xff09
	xkReturn    uint32 = 0xff0d
	xkEscape    uint32 = 0xff1b
	xkSpace     uint32 = 0x0020
	xkHome      uint32 = 0xff50
	xkLeft      uint32 = 0xff51
	xkUp        uint32 = 0xff52
	xkRight     uint32 = 0xff53
	xkDown      uint32 = 0xff54
	xkPageUp    uint32 = 0xff55
	xkPageDown  uint32 = 0xff56
	xkEnd       uint32 = 0xff57
	xkInsert    uint32 = 0xff63
	xkDelete    uint32 = 0xffff

	xkShiftL   uint32 = 0xffe1
	xkControlL uint32 = 0xffe3
	xkAltL     uint32 = 0xffe9
	xkSuperL   uint32 = 0xffeb

	xkF1 uint32 = 0xffbe

	// xkUnicodeBase is the base of the Unicode keysym range: a character with
	// no legacy keysym is represented as 0x01000000 | codepoint. This is the
	// path `type` uses for every character, including ASCII.
	xkUnicodeBase uint32 = 0x01000000
)

// x11KeyChord is the parsed form of a `key` argument. mods are keysyms of the
// modifiers in the order the caller wrote them; key is the non-modifier keysym.
type x11KeyChord struct {
	mods      []uint32
	keysym    uint32
	needShift bool
	// directKeysym is the actual character keysym a single-character key name
	// produces after Shift (e.g. 'A' for "A", '!' for "!"). It is used only
	// when the server's keymap has no entry for keysym and the character must
	// be injected through a temporary mapping.
	directKeysym uint32
}

// x11KeysymForRune returns the keysym used for a character typed through the
// temporary keymap path. Unicode keysyms cover every valid rune, so no special
// case for ASCII is needed.
func x11KeysymForRune(r rune) (uint32, bool) {
	if r < 0x20 || r == 0x7f || r > unicode.MaxRune {
		return 0, false
	}
	// Surrogate halves are not valid runes; range checks above plus
	// utf8.ValidRune would be redundant for a rune obtained from ranging over a
	// string, but an exported-looking helper should still reject them.
	if r >= 0xd800 && r <= 0xdfff {
		return 0, false
	}
	return xkUnicodeBase | uint32(r), true
}

// x11CharKeysym maps one printable character to the legacy keysym and the
// shift state needed to produce it on a conventional US layout. It is used by
// the `key` action (a single-character key name), not by `type`: `type` always
// goes through x11KeysymForRune and the temporary-keymap path.
func x11CharKeysym(r rune) (keysym uint32, needShift bool, ok bool) {
	if r < 0x20 || r == 0x7f {
		return 0, false, false
	}
	switch {
	case r >= 'a' && r <= 'z':
		return uint32(r), false, true
	case r >= 'A' && r <= 'Z':
		return uint32(r - 'A' + 'a'), true, true
	case r >= '0' && r <= '9':
		return uint32(r), false, true
	}

	// Shifted punctuation: keysym of the unshifted key plus Shift. Keeping the
	// table explicit avoids guessing at keyboard layouts (the server may map
	// these differently, but this is the same conventional mapping Windows'
	// VkKeyScan path produces).
	shifted := map[rune]rune{
		'!': '1', '@': '2', '#': '3', '$': '4', '%': '5', '^': '6', '&': '7',
		'*': '8', '(': '9', ')': '0', '_': '-', '+': '=', '{': '[', '}': ']',
		'|': '\\', ':': ';', '"': '\'', '<': ',', '>': '.', '?': '/', '~': '`',
	}
	if base, ok := shifted[r]; ok {
		return uint32(base), true, true
	}
	if r >= 0x20 && r <= 0x7e {
		return uint32(r), false, true
	}
	// Non-ASCII single-character key names are accepted through the Unicode
	// keysym space (they will normally need the temporary keymap fallback).
	return xkUnicodeBase | uint32(r), false, true
}

// x11ModifierKeysym resolves the modifier aliases. The accepted names are the
// same set the Windows implementation uses.
func x11ModifierKeysym(name string) (uint32, bool) {
	switch name {
	case "ctrl", "control":
		return xkControlL, true
	case "alt":
		return xkAltL, true
	case "shift":
		return xkShiftL, true
	case "win", "windows", "super", "meta":
		return xkSuperL, true
	}
	return 0, false
}

// x11NamedKeysym resolves a non-modifier key name (lower-case). Single
// characters are handled by x11CharKeysym so their case is preserved.
func x11NamedKeysym(name string) (keysym uint32, needShift bool, ok bool) {
	switch name {
	case "enter", "return":
		return xkReturn, false, true
	case "esc", "escape":
		return xkEscape, false, true
	case "tab":
		return xkTab, false, true
	case "space", "spacebar":
		return xkSpace, false, true
	case "backspace", "back":
		return xkBackSpace, false, true
	case "delete", "del":
		return xkDelete, false, true
	case "insert", "ins":
		return xkInsert, false, true
	case "up":
		return xkUp, false, true
	case "down":
		return xkDown, false, true
	case "left":
		return xkLeft, false, true
	case "right":
		return xkRight, false, true
	case "home":
		return xkHome, false, true
	case "end":
		return xkEnd, false, true
	case "pageup", "pgup":
		return xkPageUp, false, true
	case "pagedown", "pgdn":
		return xkPageDown, false, true
	}
	if len(name) == 2 && name[0] == 'f' && name[1] >= '1' && name[1] <= '9' {
		return xkF1 + uint32(name[1]-'1'), false, true
	}
	if len(name) == 3 && name[0] == 'f' && name[1] == '1' && name[2] >= '0' && name[2] <= '2' {
		return xkF1 + uint32(9+(name[2]-'0')), false, true
	}
	return 0, false, false
}

// parseX11KeyChord parses the `keys` argument: modifiers joined to one key
// with '+'. The accepted aliases mirror parseKeyChord in computer_windows.go.
func parseX11KeyChord(s string) (x11KeyChord, error) {
	parts := strings.Split(s, "+")
	chord := x11KeyChord{}
	seenMods := make(map[uint32]bool)
	haveKey := false
	shiftRequested := false

	addMod := func(keysym uint32) {
		if !seenMods[keysym] {
			seenMods[keysym] = true
			chord.mods = append(chord.mods, keysym)
		}
		if keysym == xkShiftL {
			shiftRequested = true
		}
	}

	for _, raw := range parts {
		trimmed := strings.TrimSpace(raw)
		name := strings.ToLower(trimmed)
		if name == "" {
			return x11KeyChord{}, fmt.Errorf("invalid params: empty component in key %q (use shift+= for '+')", s)
		}
		if keysym, ok := x11ModifierKeysym(name); ok {
			addMod(keysym)
			continue
		}
		if haveKey {
			return x11KeyChord{}, fmt.Errorf("invalid params: key %q contains more than one non-modifier key", s)
		}

		var (
			keysym       uint32
			needShift    bool
			directKeysym uint32
			ok           bool
		)
		if rs := []rune(trimmed); len(rs) == 1 {
			keysym, needShift, ok = x11CharKeysym(rs[0])
			if ok {
				directKeysym = uint32(rs[0])
				if directKeysym > 0x7e {
					directKeysym = xkUnicodeBase | uint32(rs[0])
				}
			}
		} else {
			keysym, needShift, ok = x11NamedKeysym(name)
		}
		if !ok {
			return x11KeyChord{}, fmt.Errorf("invalid params: unknown key %q", raw)
		}
		chord.keysym = keysym
		chord.needShift = needShift
		chord.directKeysym = directKeysym
		haveKey = true
		if needShift && !shiftRequested {
			addMod(xkShiftL)
		}
	}
	if !haveKey {
		return x11KeyChord{}, fmt.Errorf("invalid params: key %q has no non-modifier key", s)
	}
	return chord, nil
}
