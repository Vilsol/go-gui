//go:build linux

package atspi

import (
	"testing"

	"github.com/go-gui-org/go-gui/gui"
)

// words is a text to be read only.
type words struct {
	gui.A11yText
	s gui.A11yString
}

func (w *words) Len() int                  { return w.s.Len() }
func (w *words) Range(from, to int) string { return w.s.Range(from, to) }
func (w *words) Line(at int) (int, int)    { return w.s.Line(at) }

func TestUnitsOfAText(t *testing.T) {
	w := &words{}
	w.s.Set("  key: 日本 e\u0301x\r\n\nend")
	for _, tc := range []struct {
		at   int
		unit uint32
		want string
	}{
		{0, unitWord, "  "}, {1, unitWord, "  "}, {2, unitWord, "key"}, {4, unitWord, "key"}, {5, unitWord, ": "},
		{8, unitWord, "日本 "}, {10, unitWord, "e\u0301x\r\n"}, {99, unitWord, ""}, {-5, unitWord, "  "},
		{10, unitChar, "e\u0301"}, {11, unitChar, "e\u0301"}, {13, unitChar, "\r\n"}, {15, unitChar, "\n"},
		{3, unitLine, "  key: 日本 e\u0301x\r\n"}, {15, unitLine, "\n"}, {19, unitLine, "end"}, {17, unitParagraph, "end"},
	} {
		from, to := unitAt(w, tc.at, tc.unit)
		if got := w.Range(from, to); got != tc.want {
			t.Errorf("unit %d at %d is %q, want %q", tc.unit, tc.at, got, tc.want)
		}
	}
}
