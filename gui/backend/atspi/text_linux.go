//go:build linux

package atspi

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/godbus/dbus/v5"
	"github.com/rivo/uniseg"
)

const (
	ifaceText         = "org.a11y.atspi.Text"
	ifaceEditableText = "org.a11y.atspi.EditableText"

	// maxAnswer is how many characters one answer has at most. A client that
	// wants more of a long text asks for the next range: cutting it out
	// happens on the main thread, between two frames.
	maxAnswer = 1 << 20
	// maxUnit bounds how far around an offset a character or a word goes.
	maxUnit = 256
)

// The granularities of GetStringAtOffset (AtspiTextGranularity).
const (
	unitChar = iota
	unitWord
	unitSentence
	unitLine
	unitParagraph
)

// boundaries are the units of AtspiTextBoundaryType, which the methods have
// that GetStringAtOffset came to replace.
var boundaries = [...]uint32{unitChar, unitWord, unitWord, unitSentence, unitSentence, unitLine, unitLine}

func isEditable(n *gui.A11yNode) bool {
	return n.Text != nil && (n.Role == gui.AccessRoleTextField || n.Role == gui.AccessRoleTextArea) &&
		!n.State.Has(gui.AccessStateReadOnly) && !n.State.Has(gui.AccessStateDisabled)
}

// onMain runs fn on the main thread, which the texts of widgets belong to, for
// the node that m is addressed to.
func onMain[T any](b *Bridge, m dbus.Message, fn func(w *gui.Window, n *gui.A11yNode) T) (T, *dbus.Error) {
	var none T
	n, err := ask(b, m, b.nodeOf)
	if err != nil {
		return none, err
	}
	if n.Text == nil {
		return none, dbus.NewError("org.freedesktop.DBus.Error.NotSupported", []any{"the object has no text"})
	}
	out := make(chan T, 1)
	b.win.QueueCommand(func(w *gui.Window) { out <- fn(w, &n) })
	late := time.NewTimer(replyWait)
	defer late.Stop()
	select {
	case v := <-out:
		return v, nil
	case <-late.C:
		return none, dbus.NewError("org.freedesktop.DBus.Error.NoReply", []any{"the window is busy"})
	}
}

// within puts a range in order and into a text. An end of -1 is the text's.
func within(t gui.A11yText, from, to int32) (int, int) {
	n := t.Len()
	start, end := max(0, min(int(from), n)), int(to)
	if end < 0 || end > n {
		end = n
	}
	return start, max(start, end)
}

func textOf(t gui.A11yText, from, to int) string {
	return sendable(t.Range(from, min(to, from+maxAnswer)))
}

// unitAt is the character, word, line or paragraph around an offset. What
// comes after a word until the next one is a part of it.
func unitAt(t gui.A11yText, at int, unit uint32) (from, to int) {
	n := t.Len()
	at = max(0, min(at, n))
	from, to = t.Line(at)
	switch unit {
	case unitLine:
		return from, to
	case unitSentence, unitParagraph:
		for from > 0 && at-from < maxAnswer && t.Range(from-1, from) != "\n" {
			from, _ = t.Line(from - 1)
		}
		for to < n && to-at < maxAnswer && t.Range(to-1, to) != "\n" {
			_, to = t.Line(to)
		}
		return from, to
	}
	if at >= to {
		return at, at
	}
	from, to = max(from, at-maxUnit), min(to, at+maxUnit)
	next := nextChar
	if unit == unitWord {
		next = nextWord
	}
	for rest := t.Range(from, to); rest != ""; {
		size := next(rest)
		end := from + utf8.RuneCountInString(rest[:size])
		if end > at {
			return from, end
		}
		from, rest = end, rest[size:]
	}
	return at, at
}

// nextChar is the length of what a user takes for the first character of s:
// with its accents, or an emoji of several code points.
func nextChar(s string) int {
	cluster, _, _, _ := uniseg.FirstGraphemeClusterInString(s, -1)
	return len(cluster)
}

// nextWord is the length of the first word of s and of what follows it: a run
// of letters and digits, or one of signs, and the blanks behind.
func nextWord(s string) int {
	kind := func(r rune) int {
		switch {
		case unicode.IsSpace(r):
			return 0
		case r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			return 1
		}
		return 2
	}
	first, _ := utf8.DecodeRuneInString(s)
	last := kind(first)
	for i, r := range s {
		k := kind(r)
		if k != last && k != 0 {
			return i
		}
		last = k
	}
	return len(s)
}

// boundsOf is where the characters of a range are drawn.
func boundsOf(t gui.A11yText, from, to int) rect {
	x, y, w, h := t.Bounds(from)
	right, bottom := x+w, y+h
	if to-1 > from {
		x2, y2, w2, h2 := t.Bounds(to - 1)
		if y2 != y {
			// More rows than one: the last of them, and how far the first goes.
			_, end := t.Line(from)
			x3, _, w3, _ := t.Bounds(end - 1)
			right = max(right, x3+w3)
		}
		x, y, right, bottom = min(x, x2), min(y, y2), max(right, x2+w2), max(bottom, y2+h2)
	}
	return rect{int32(x), int32(y), int32(right) - int32(x), int32(bottom) - int32(y)}
}

// passage is a part of a text, as three of the methods give one.
type passage struct {
	text     string
	from, to int32
}

func (b *Bridge) text() map[string]any {
	give := func(p passage, err *dbus.Error) (string, int32, int32, *dbus.Error) { return p.text, p.from, p.to, err }
	// around gives the unit at an offset, the one before it, or the one after.
	around := func(m dbus.Message, at int32, unit uint32, step int) (string, int32, int32, *dbus.Error) {
		return give(onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) passage {
			from, to := unitAt(n.Text, int(at), unit)
			switch {
			case step < 0 && from == 0:
				to = 0
			case step < 0:
				from, to = unitAt(n.Text, from-1, unit)
			case step > 0:
				from, to = unitAt(n.Text, to, unit)
			}
			return passage{textOf(n.Text, from, to), int32(from), int32(to)}
		}))
	}
	old := func(step int) func(dbus.Message, int32, uint32) (string, int32, int32, *dbus.Error) {
		return func(m dbus.Message, at int32, kind uint32) (string, int32, int32, *dbus.Error) {
			return around(m, at, boundaries[min(int(kind), len(boundaries)-1)], step)
		}
	}
	extents := func(r rect, err *dbus.Error) (int32, int32, int32, int32, *dbus.Error) {
		return r.X, r.Y, r.W, r.H, err
	}
	selection := func(m dbus.Message) (span, *dbus.Error) {
		return onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) span {
			caret, anchor := n.Text.Caret()
			return span{int32(min(caret, anchor)), int32(max(caret, anchor))}
		})
	}
	choose := func(m dbus.Message, number, from, to int32) (bool, *dbus.Error) {
		return onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) bool {
			start, end := within(n.Text, from, to)
			return number == 0 && n.Text.Select(end, start)
		})
	}
	none := func(m dbus.Message) (attributes, *dbus.Error) { return attributes{}, nil }
	// run is the text from its start to its end: all of it looks the same to
	// a client.
	run := func(m dbus.Message) (attributes, int32, int32, *dbus.Error) {
		n, err := onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) int32 { return int32(n.Text.Len()) })
		return attributes{}, 0, n, err
	}
	return map[string]any{
		"GetText": func(m dbus.Message, from, to int32) (string, *dbus.Error) {
			return onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) string {
				start, end := within(n.Text, from, to)
				return textOf(n.Text, start, end)
			})
		},
		"GetStringAtOffset": func(m dbus.Message, at int32, unit uint32) (string, int32, int32, *dbus.Error) {
			return around(m, at, unit, 0)
		},
		"GetTextBeforeOffset": old(-1), "GetTextAtOffset": old(0), "GetTextAfterOffset": old(1),
		"GetCharacterAtOffset": func(m dbus.Message, at int32) (int32, *dbus.Error) {
			return onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) int32 {
				if at < 0 || int(at) >= n.Text.Len() {
					return 0
				}
				r, _ := utf8.DecodeRuneInString(n.Text.Range(int(at), int(at)+1))
				return r
			})
		},
		"SetCaretOffset": func(m dbus.Message, at int32) (bool, *dbus.Error) { return choose(m, 0, at, at) },
		"GetCharacterExtents": func(m dbus.Message, at int32, _ uint32) (int32, int32, int32, int32, *dbus.Error) {
			return extents(onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) rect { return boundsOf(n.Text, int(at), int(at)+1) }))
		},
		"GetRangeExtents": func(m dbus.Message, from, to int32, _ uint32) (int32, int32, int32, int32, *dbus.Error) {
			return extents(onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) rect {
				start, end := within(n.Text, from, to)
				return boundsOf(n.Text, start, end)
			}))
		},
		"GetOffsetAtPoint": func(m dbus.Message, x, y int32, _ uint32) (int32, *dbus.Error) {
			return onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) int32 { return int32(n.Text.At(float32(x), float32(y))) })
		},
		"GetNSelections": func(m dbus.Message) (int32, *dbus.Error) {
			s, err := selection(m)
			return flag(s.from != s.to), err
		},
		"GetSelection": func(m dbus.Message, _ int32) (int32, int32, *dbus.Error) {
			s, err := selection(m)
			return s.from, s.to, err
		},
		"AddSelection": func(m dbus.Message, from, to int32) (bool, *dbus.Error) { return choose(m, 0, from, to) },
		"SetSelection": choose,
		"RemoveSelection": func(m dbus.Message, number int32) (bool, *dbus.Error) {
			return onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) bool {
				caret, _ := n.Text.Caret()
				return number == 0 && n.Text.Select(caret, caret)
			})
		},
		"GetAttributes":          func(m dbus.Message, _ int32) (attributes, int32, int32, *dbus.Error) { return run(m) },
		"GetAttributeRun":        func(m dbus.Message, _ int32, _ bool) (attributes, int32, int32, *dbus.Error) { return run(m) },
		"GetAttributeValue":      func(dbus.Message, int32, string) (string, *dbus.Error) { return "", nil },
		"GetDefaultAttributes":   none,
		"GetDefaultAttributeSet": none,
		"ScrollSubstringTo":      func(dbus.Message, int32, int32, uint32) (bool, *dbus.Error) { return false, nil },
	}
}

type span struct{ from, to int32 }

// textProperties are read apart from the others, on the main thread.
func (b *Bridge) textProperties(m dbus.Message) (map[string]any, *dbus.Error) {
	return onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) map[string]any {
		caret, _ := n.Text.Caret()
		return map[string]any{"version": uint32(1), "CharacterCount": int32(n.Text.Len()), "CaretOffset": int32(caret)}
	})
}

func (b *Bridge) editableText() map[string]any {
	replace := func(m dbus.Message, from, to int32, text string) (bool, *dbus.Error) {
		return onMain(b, m, func(_ *gui.Window, n *gui.A11yNode) bool {
			start, end := within(n.Text, from, to)
			return isEditable(n) && n.Text.Replace(start, end, text)
		})
	}
	return map[string]any{
		"SetTextContents": func(m dbus.Message, text string) (bool, *dbus.Error) { return replace(m, 0, -1, text) },
		// The length is one in bytes, and may be past the end.
		"InsertText": func(m dbus.Message, at int32, text string, length int32) (bool, *dbus.Error) {
			if length >= 0 && int(length) < len(text) {
				text = strings.ToValidUTF8(text[:length], "")
			}
			return replace(m, at, at, text)
		},
		"DeleteText": func(m dbus.Message, from, to int32) (bool, *dbus.Error) { return replace(m, from, to, "") },
		"CopyText": func(m dbus.Message, from, to int32) *dbus.Error {
			_, err := onMain(b, m, func(w *gui.Window, n *gui.A11yNode) bool {
				start, end := within(n.Text, from, to)
				w.SetClipboard(n.Text.Range(start, end))
				return true
			})
			return err
		},
		"CutText": func(m dbus.Message, from, to int32) (bool, *dbus.Error) {
			return onMain(b, m, func(w *gui.Window, n *gui.A11yNode) bool {
				start, end := within(n.Text, from, to)
				text := n.Text.Range(start, end)
				if !isEditable(n) || !n.Text.Replace(start, end, "") {
					return false
				}
				w.SetClipboard(text)
				return true
			})
		},
		"PasteText": func(m dbus.Message, at int32) (bool, *dbus.Error) {
			return onMain(b, m, func(w *gui.Window, n *gui.A11yNode) bool {
				start, _ := within(n.Text, at, at)
				return isEditable(n) && n.Text.Replace(start, start, w.GetClipboard())
			})
		},
	}
}

// saidText is what a client was told of a text.
type saidText struct{ caret, anchor int }

// tellTexts emits what became of the texts. Called under the lock, on the main
// thread.
func (b *Bridge) tellTexts() {
	was := b.told.texts
	b.told.texts = make(map[int32]saidText, len(was))
	for i := range b.tree.things {
		t := &b.tree.things[i]
		if t.node < 0 || b.nodes[t.node].Text == nil {
			continue
		}
		text, path := b.nodes[t.node].Text, pathOf(t.id)
		changes := text.Changed()
		now := saidText{}
		now.caret, now.anchor = text.Caret()
		b.told.texts[t.id] = now
		before, known := was[t.id]
		if !known {
			continue // a client reads what is new to it
		}
		for _, c := range changes {
			if c.Removed > 0 {
				b.emit(signal{path: path, name: eventObject + "TextChanged", detail: "delete", val1: int32(c.At), val2: int32(c.Removed), any: sendable(c.Old)})
			}
			if c.Inserted > 0 {
				b.emit(signal{path: path, name: eventObject + "TextChanged", detail: "insert", val1: int32(c.At), val2: int32(c.Inserted), any: sendable(c.New)})
			}
		}
		if now.caret != before.caret && now.caret >= 0 {
			b.emit(signal{path: path, name: eventObject + "TextCaretMoved", val1: int32(now.caret), any: ""})
		}
		if now != before && (now.caret != now.anchor || before.caret != before.anchor) {
			b.emit(signal{path: path, name: eventObject + "TextSelectionChanged", any: ""})
		}
	}
}

// sendable is a text that D-Bus takes: valid UTF-8 without NUL. It hangs up on
// any other.
func sendable(text string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\x00", "\uFFFD")
}
