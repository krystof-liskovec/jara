package jara

import (
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// The cursor moves by graphemes, whose bounds depend on the text before
// them. Reading a large draft from its start for each key is slow, so the
// moves read from the nearest place where a grapheme is sure to start.

// chatGraphemeStart returns the last such place at or before at: next to a
// line break, or between two ASCII characters.
func chatGraphemeStart(text string, at int) int {
	for ; at > 0; at-- {
		if at == len(text) {
			continue
		}
		before, after := text[at-1], text[at]
		if before == '\r' && after == '\n' {
			continue
		}
		if before == '\n' || after == '\n' || before < utf8.RuneSelf && after < utf8.RuneSelf {
			return at
		}
	}
	return 0
}

// chatGraphemeBefore returns the start of the grapheme that ends at at, or
// holds it; at is above 0.
func chatGraphemeBefore(text string, at int) int {
	start := chatGraphemeStart(text, at-1)
	graphemes := uniseg.NewGraphemes(text[start:])
	for graphemes.Next() {
		if from, to := graphemes.Positions(); start+to >= at {
			return start + from
		}
	}
	return start
}

// chatGraphemeAfter returns the end of the grapheme at at.
func chatGraphemeAfter(text string, at int) int {
	start := chatGraphemeStart(text, at)
	graphemes := uniseg.NewGraphemes(text[start:])
	for graphemes.Next() {
		if _, to := graphemes.Positions(); start+to > at {
			return start + to
		}
	}
	return len(text)
}

func chatGraphemeInWord(grapheme string) bool {
	for _, r := range grapheme {
		if r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) {
			return true
		}
	}
	return false
}

func (e *chatEditor) moveWordLeft() bool {
	for reach := 1024; ; reach *= 4 {
		from := chatGraphemeStart(e.text, max(0, e.cursor-reach))
		// A word that begins right where the reading did may begin earlier.
		if target := from + chatWordBefore(e.text[from:], e.cursor-from); target > from || from == 0 {
			return e.moveCursorTo(target)
		}
	}
}

// chatWordBefore returns where the last word that begins before at begins,
// or 0.
func chatWordBefore(text string, at int) int {
	target, inWord := 0, false
	graphemes := uniseg.NewGraphemes(text)
	for graphemes.Next() {
		start, end := graphemes.Positions()
		if end > at {
			break
		}
		word := chatGraphemeInWord(graphemes.Str())
		if word && !inWord {
			target = start
		}
		inWord = word
	}
	return target
}

func (e *chatEditor) moveWordRight() bool {
	if e.cursor >= len(e.text) {
		return false
	}
	from := chatGraphemeStart(e.text, e.cursor)
	graphemes := uniseg.NewGraphemes(e.text[from:])
	inWord := true // the word at the cursor is passed first
	for graphemes.Next() {
		start, end := graphemes.Positions()
		if from+end <= e.cursor {
			continue
		}
		word := chatGraphemeInWord(graphemes.Str())
		if word && !inWord {
			return e.moveCursorTo(from + start)
		}
		inWord = inWord && word
	}
	return e.moveCursorTo(len(e.text))
}

func (e *chatEditor) moveCursorTo(target int) bool {
	if e.cursor == target {
		return false
	}
	e.cursor = target
	e.afterCursorMove()
	return true
}
