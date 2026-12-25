package gui

import (
	"strings"
	"unicode/utf8"
)

// A11yText is the text of a widget for a screen reader: of an Input, or of a
// widget that draws one on a canvas (ContainerCfg.A11YText). It is the text
// as the user has it: bullets for a password, without the lines that are
// folded away.
//
// Offsets and lengths count characters, which are Unicode code points, as
// AT-SPI does. Places are in the window. A caller may ask for anything, so
// an offset outside of the text means its nearest end.
//
// All of it is called on the main thread, and only when a client asks or
// listens, so a widget that keeps no more than its text pays nothing for it.
// exportaudit:keep — the contract of ContainerCfg.A11YText
type A11yText interface {
	// Len is how long the text is.
	Len() int
	// Range is the text from one offset up to another.
	Range(from, to int) string
	// Caret is where the caret is, and the other end of the selection: the
	// same offset when nothing is selected. -1 and -1 is no caret.
	Caret() (caret, anchor int)
	// Select moves the caret and selects up to it from anchor. False if the
	// widget has no such thing.
	Select(caret, anchor int) bool
	// Line is the row that an offset is on, as it is drawn, with the line
	// break that ends it.
	Line(at int) (from, to int)
	// Bounds is where a character is drawn, also when that is out of sight.
	Bounds(at int) (x, y, w, h float32)
	// At is the character at a point, or -1.
	At(x, y float32) int
	// Replace puts text in place of a range as if the user had typed it.
	// False if that changed nothing, as in a text that is only to be read.
	Replace(from, to int, text string) bool
	// Changed is what became of the text since the last call of it, in the
	// order to be applied.
	Changed() []A11yTextChange
}

// A11yTextChange is one replacement: Removed characters at At were Old, the
// Inserted ones now there are New. Of a long text Old and New may be only the
// beginning.
// exportaudit:keep — result of A11yText
type A11yTextChange struct {
	At, Removed, Inserted int
	Old, New              string
}

// A11yTextMax is how many characters of a change are worth telling: more is
// not read out by any screen reader.
// exportaudit:keep — for implementations of A11yText
const A11yTextMax = 4096

// A11yString answers what an A11yText is asked about the text alone, for a
// widget whose text is one string. The zero value is an empty text.
// exportaudit:keep — for implementations of A11yText
type A11yString struct {
	text, told string
	chars      int // of text
	ascii      bool
}

// Set replaces the text. The same string again costs nothing.
func (s *A11yString) Set(text string) {
	if s.text == text {
		return
	}
	s.text, s.chars = text, utf8.RuneCountInString(text)
	s.ascii = s.chars == len(text)
}

// Len is how many characters the text has.
func (s *A11yString) Len() int { return s.chars }

// Byte is the byte offset of a character.
func (s *A11yString) Byte(at int) int {
	at = max(0, min(at, s.chars))
	if s.ascii {
		return at
	}
	return advanceRunes(s.text, at)
}

// Char is the character that a byte offset is at.
func (s *A11yString) Char(byteOffset int) int {
	byteOffset = max(0, min(byteOffset, len(s.text)))
	if s.ascii {
		return byteOffset
	}
	return utf8.RuneCountInString(s.text[:byteOffset])
}

// Range is the text between two characters.
func (s *A11yString) Range(from, to int) string {
	i := s.Byte(from)
	return s.text[i:max(i, s.Byte(to))]
}

// Line is the line that a character is on, with its line break.
func (s *A11yString) Line(at int) (from, to int) {
	i := s.Byte(at)
	start, end := strings.LastIndexByte(s.text[:i], '\n')+1, len(s.text)
	if n := strings.IndexByte(s.text[i:], '\n'); n >= 0 {
		end = i + n + 1
	}
	return s.Char(start), s.Char(end)
}

// Changed is what became of the text since the last call. Lines that went at
// the top, as those of a log do, are a change of their own.
func (s *A11yString) Changed() []A11yTextChange {
	old, now := s.told, s.text
	s.told = now
	if old == now {
		return nil
	}
	var out []A11yTextChange
	if cut := scrolledBy(old, now); cut > 0 {
		out = append(out, changeOf(0, old[:cut], ""))
		if old = old[cut:]; old == now {
			return out
		}
	}
	from := 0
	for from < min(len(old), len(now)) && old[from] == now[from] {
		from++
	}
	from = runeStartAtOrBefore(now, runeStartAtOrBefore(old, from))
	tail := 0
	for tail < min(len(old), len(now))-from && old[len(old)-1-tail] == now[len(now)-1-tail] {
		tail++
	}
	for tail > 0 && !utf8.RuneStart(now[len(now)-tail]) {
		tail--
	}
	return append(out, changeOf(utf8.RuneCountInString(now[:from]), old[from:len(old)-tail], now[from:len(now)-tail]))
}

func changeOf(at int, old, now string) A11yTextChange {
	return A11yTextChange{
		At: at, Removed: utf8.RuneCountInString(old), Inserted: utf8.RuneCountInString(now),
		Old: truncateRunes(old, A11yTextMax), New: truncateRunes(now, A11yTextMax),
	}
}

// scrolledBy is how much of the start of old went when lines came at its
// end: the least, in whole lines, after which now begins with a whole line
// of what stays. 0 if nothing did, or if old was not that long a text.
func scrolledBy(old, now string) int {
	first, _, broken := strings.Cut(now, "\n")
	if !broken || strings.HasPrefix(old, first+"\n") {
		return 0
	}
	at := strings.Index(old, "\n"+first+"\n") + 1
	if at == 0 || strings.TrimSpace(first) == "" {
		return 0
	}
	return at
}

// a11yInput is the text of an Input.
type a11yInput struct {
	A11yString
	w  *Window
	id string
}

// a11yInputText is the text of the input with an ID. It is the same one in
// every sync, as it knows what was told of it.
func (w *Window) a11yInputText(id string) *a11yInput {
	t := w.a11y.inputs[id]
	if t == nil {
		if w.a11y.inputs == nil {
			w.a11y.inputs = map[string]*a11yInput{}
		}
		t = &a11yInput{w: w, id: id}
		w.a11y.inputs[id] = t
	}
	return t
}

// field finds the input in the last layout, and takes over its text as it is
// drawn. Nil when it is gone.
func (t *a11yInput) field() (field *Layout, txt *Shape, text string) {
	field, ok := t.w.layout.FindByID(t.id)
	if !ok {
		return nil, nil, ""
	}
	if txt = inputTextShapeFromLayout(field); txt == nil {
		return nil, nil, ""
	}
	text = inputTextFromLayout(field)
	switch {
	case txt.TC.textIsPassword:
		t.Set(maskPassword(text))
	case txt.TC.TextMode == TextModeSingleLine:
		t.Set(singleLineDisplayText(text))
	default:
		t.Set(text)
	}
	return field, txt, text
}

func (t *a11yInput) Len() int { t.field(); return t.A11yString.Len() }

func (t *a11yInput) Range(from, to int) string { t.field(); return t.A11yString.Range(from, to) }

func (t *a11yInput) Changed() []A11yTextChange { t.field(); return t.A11yString.Changed() }

func (t *a11yInput) Caret() (caret, anchor int) {
	field, _, text := t.field()
	if field == nil {
		return -1, -1
	}
	is := inputStateOrDefault(t.id, t.w).in(text)
	char := func(at int) int { return t.Char(displayOffset(text, t.text, at)) }
	caret = char(is.CursorPos)
	if is.selectBeg == is.selectEnd {
		return caret, caret
	}
	if anchor = char(int(is.selectBeg)); anchor == caret {
		anchor = char(int(is.selectEnd))
	}
	return caret, anchor
}

func (t *a11yInput) Select(caret, anchor int) bool {
	field, _, text := t.field()
	if field == nil {
		return false
	}
	at := func(char int) int { return textOffset(text, t.text, t.Byte(char)) }
	is := editCaretOnly(inputStateOrDefault(t.id, t.w), at(caret))
	is.selectBeg, is.selectEnd = uint32(at(anchor)), uint32(at(caret))
	is.lastEditOp = inputOpNone
	inputStoreState(t.id, t.w, is)
	resetBlinkCursorVisible(t.w)
	inputScrollCursorIntoView(t.id, text, field, t.w)
	t.w.markLayoutRefresh(refreshA11y)
	return true
}

// block is the input's text as it is laid out, and where that is.
func (t *a11yInput) block() (b *textBlock, x, y float32) {
	field, txt, text := t.field()
	if field == nil || t.w.textMeasurer == nil {
		return nil, 0, 0
	}
	b, ok := inputGlyphLayout(text, txt, textStyleOrDefault(txt), t.w)
	if !ok {
		return nil, 0, 0
	}
	return b, txt.X, txt.Y
}

func (t *a11yInput) Line(at int) (from, to int) {
	b, _, _ := t.block()
	if b == nil {
		return t.A11yString.Line(at)
	}
	i := t.Byte(at)
	from, to = b.moveLineStart(i), b.moveLineEnd(i)
	if to < len(t.text) && t.text[to] == '\n' {
		to++
	}
	return t.Char(from), t.Char(to)
}

func (t *a11yInput) Bounds(at int) (x, y, w, h float32) {
	b, x0, y0 := t.block()
	if b == nil {
		return 0, 0, 0, 0
	}
	i := t.Byte(at)
	pos, _ := b.cursorPos(i)
	if end, ok := b.cursorPos(t.Byte(at + 1)); ok && end.Y == pos.Y {
		w = end.X - pos.X
	}
	return x0 + pos.X, y0 + pos.Y, w, pos.Height
}

func (t *a11yInput) At(x, y float32) int {
	b, x0, y0 := t.block()
	if b == nil {
		return -1
	}
	return t.Char(b.closestOffset(x-x0, y-y0))
}

// Replace types text over a range, so that the mask, the length and the
// handlers of the field have their say, and undo takes it back.
func (t *a11yInput) Replace(from, to int, text string) bool {
	field, txt, was := t.field()
	if field == nil || field.Shape.Disabled || txt.TC.textReadOnly || field.Shape.events == nil {
		return false
	}
	t.w.SetFocus(t.id)
	if !t.Select(to, from) {
		return false
	}
	switch ev := field.Shape.events; {
	case text != "" && ev.OnChar != nil:
		if txt.TC.TextMode == TextModeSingleLine {
			text = singleLineDisplayText(text)
		}
		ev.OnChar(EventCtx{field, &Event{Type: EventChar, CharCode: ' ', IMEText: text}, t.w})
	case text == "" && t.Byte(from) != t.Byte(to) && ev.OnKeyDown != nil:
		ev.OnKeyDown(EventCtx{field, &Event{Type: EventKeyDown, KeyCode: KeyBackspace}, t.w})
	}
	t.w.markLayoutRefresh(refreshA11y)
	return inputTextFromLayout(field) != was
}
