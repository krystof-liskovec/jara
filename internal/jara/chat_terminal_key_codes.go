package jara

// Keys that terminals encode with numbers rather than fixed sequences: the
// kitty keyboard protocol, xterm's modifyOtherKeys and the function keys.

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// chatTerminalKeyCode decodes a kitty keyboard protocol key (CSI code;mods u)
// or an xterm modifyOtherKeys key (CSI 27;mods;code ~) into its Unicode code
// and modifier bits (1 Shift, 2 Alt, 4 Ctrl, 8 Super, ...), Caps Lock and
// Num Lock left out.
func chatTerminalKeyCode(sequence string) (code, modifiers int, ok bool) {
	body, found := strings.CutPrefix(sequence, "\x1b[")
	if !found || len(body) < 2 {
		return 0, 0, false
	}
	params := strings.Split(body[:len(body)-1], ";")
	field := func(index int) (int, bool) {
		if index >= len(params) {
			return 1, true // an absent modifier field means none
		}
		value, _, _ := strings.Cut(params[index], ":") // drop alternates and event types
		number, err := strconv.Atoi(value)
		return number, err == nil
	}
	var mods int
	switch {
	case body[len(body)-1] == 'u' && len(params) <= 3:
		code, ok = field(0)
		mods, found = field(1)
	case body[len(body)-1] == '~' && len(params) == 3 && params[0] == "27":
		mods, ok = field(1)
		code, found = field(2)
	default:
		return 0, 0, false
	}
	if !ok || !found || mods < 1 {
		return 0, 0, false
	}
	return code, (mods - 1) &^ (64 | 128), true
}

// chatFunctionKey returns N for an F1-F7 key sequence, or 0. Terminals encode
// these keys differently: SS3 P-S (xterm, tmux), CSI 11-18 ~ (VT220), and,
// with the kitty keyboard protocol Jara enables, CSI P, Q, S and CSI 13 ~ for
// F1-F4. Modified keys add ";MODIFIERS" (CSI 1;2Q, CSI 13;5~) and kitty may
// append ":EVENT"; any modifier still selects the key.
func chatFunctionKey(sequence string) int {
	if len(sequence) == 3 && strings.HasPrefix(sequence, "\x1bO") {
		return strings.IndexByte("PQRS", sequence[2]) + 1
	}
	body, found := strings.CutPrefix(sequence, "\x1b[")
	if !found || body == "" {
		return 0
	}
	final := body[len(body)-1]
	params := strings.Split(body[:len(body)-1], ";")
	if len(params) > 2 {
		return 0
	}
	for _, param := range params {
		if strings.Trim(param, "0123456789:") != "" {
			return 0
		}
	}
	if final == '~' {
		switch params[0] {
		case "11", "12", "13", "14", "15":
			return int(params[0][1] - '0')
		case "17":
			return 6
		case "18":
			return 7
		}
		return 0
	}
	// CSI P/Q/S with no parameter or "1": the kitty form of F1, F2 and F4.
	// CSI R is a cursor position report unless it carries modifiers.
	if params[0] != "" && params[0] != "1" || final == 'R' && len(params) < 2 {
		return 0
	}
	return strings.IndexByte("PQRS", final) + 1
}

// chatTerminalCodedKey handles keys the kitty keyboard protocol or
// modifyOtherKeys encode that have no fixed sequence above. Other key
// combinations do nothing.
func chatTerminalCodedKey(sequence string) *chatTerminalKeyEvent {
	code, modifiers, ok := chatTerminalKeyCode(sequence)
	if !ok {
		return nil
	}
	var key chatEditorKey
	switch {
	case code == 27 && modifiers == 0:
		key = chatEditorEscape
	case code == 13 && modifiers == 0:
		key = chatEditorEnter
	case code == 9 && modifiers == 0:
		key = chatEditorTab
	case (code == 127 || code == 8) && modifiers == 0:
		key = chatEditorBackspace
	case code == 'd' && modifiers == 4:
		return &chatTerminalKeyEvent{leave: true}
	case code == 'c' && modifiers == 4:
		return &chatTerminalKeyEvent{interrupt: true}
	case code >= 0x20 && code != 0x7f && (code < 0xe000 || code > 0xf8ff) && code <= utf8.MaxRune && modifiers&^1 == 0:
		// Text, not a kitty functional key in the private use area.
		event := editorEvent(chatEditorText, string(rune(code)))
		return &event
	default:
		return chatTerminalComposerKey(code, modifiers)
	}
	event := editorEvent(key)
	return &event
}
