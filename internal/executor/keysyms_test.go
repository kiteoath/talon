package executor

import "testing"

func TestX11KeysymForRune(t *testing.T) {
	tests := []struct {
		r    rune
		want uint32
		ok   bool
	}{
		{'a', 0x01000061, true},
		{'A', 0x01000041, true},
		{'0', 0x01000030, true},
		{'中', 0x01004e2d, true},
		{'😀', 0x0101f600, true},
		{'\n', 0, false},
		{0x7f, 0, false},
	}
	for _, tt := range tests {
		got, ok := x11KeysymForRune(tt.r)
		if got != tt.want || ok != tt.ok {
			t.Fatalf("x11KeysymForRune(%q) = (%#x, %v), want (%#x, %v)", tt.r, got, ok, tt.want, tt.ok)
		}
	}
}

func TestX11CharKeysym(t *testing.T) {
	tests := []struct {
		r     rune
		ks    uint32
		shift bool
		ok    bool
	}{
		{'a', 'a', false, true},
		{'Z', 'z', true, true},
		{'7', '7', false, true},
		{'=', '=', false, true},
		{'!', '1', true, true},
		{'?', '/', true, true},
		{'~', '`', true, true},
		{'\n', 0, false, false},
	}
	for _, tt := range tests {
		ks, shift, ok := x11CharKeysym(tt.r)
		if ks != tt.ks || shift != tt.shift || ok != tt.ok {
			t.Fatalf("x11CharKeysym(%q) = (%#x, %v, %v), want (%#x, %v, %v)",
				tt.r, ks, shift, ok, tt.ks, tt.shift, tt.ok)
		}
	}
}

func TestParseX11KeyChord(t *testing.T) {
	tests := []struct {
		in   string
		key  uint32
		mods []uint32
	}{
		{in: "ctrl+shift+a", key: 'a', mods: []uint32{xkControlL, xkShiftL}},
		{in: "alt+f4", key: xkF1 + 3, mods: []uint32{xkAltL}},
		{in: "F12", key: xkF1 + 11},
		{in: "esc", key: xkEscape},
		{in: "Return", key: xkReturn},
		{in: "win+r", key: 'r', mods: []uint32{xkSuperL}},
		{in: "shift+=", key: '=', mods: []uint32{xkShiftL}},
		// Uppercase single characters request Shift implicitly.
		{in: "A", key: 'a', mods: []uint32{xkShiftL}},
		// Shifted punctuation resolves to the unshifted key plus Shift.
		{in: "!", key: '1', mods: []uint32{xkShiftL}},
		// The implicit shift is not duplicated when shift was written out.
		{in: "shift+A", key: 'a', mods: []uint32{xkShiftL}},
	}
	for _, tt := range tests {
		got, err := parseX11KeyChord(tt.in)
		if err != nil {
			t.Fatalf("parseX11KeyChord(%q): %v", tt.in, err)
		}
		if got.keysym != tt.key {
			t.Fatalf("parseX11KeyChord(%q) keysym = %#x, want %#x", tt.in, got.keysym, tt.key)
		}
		if len(got.mods) != len(tt.mods) {
			t.Fatalf("parseX11KeyChord(%q) mods = %#x, want %#x", tt.in, got.mods, tt.mods)
		}
		for i := range tt.mods {
			if got.mods[i] != tt.mods[i] {
				t.Fatalf("parseX11KeyChord(%q) mods = %#x, want %#x", tt.in, got.mods, tt.mods)
			}
		}
	}

	for _, bad := range []string{"", "ctrl", "ctrl++a", "a+b", "definitely-not-a-key"} {
		if _, err := parseX11KeyChord(bad); err == nil {
			t.Fatalf("parseX11KeyChord(%q) succeeded, want invalid params", bad)
		}
	}
}
