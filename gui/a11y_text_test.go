package gui

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestA11yStringCountsCharacters(t *testing.T) {
	var s A11yString
	s.Set("é日😀\r\nx")
	if s.Len() != 6 || s.Byte(2) != 5 || s.Char(5) != 2 || s.Range(1, 3) != "日😀" {
		t.Errorf("len %d, byte %d, char %d, range %q", s.Len(), s.Byte(2), s.Char(5), s.Range(1, 3))
	}
	if from, to := s.Line(1); from != 0 || to != 5 {
		t.Errorf("line 0 is %d to %d", from, to)
	}
	if from, to := s.Line(6); from != 5 || to != 6 {
		t.Errorf("line 1 is %d to %d", from, to)
	}
	if got := s.Range(-3, 99); got != "é日😀\r\nx" {
		t.Errorf("all of it is %q", got)
	}
}

func TestA11yStringTellsOfChanges(t *testing.T) {
	change := func(at int, old, now string) A11yTextChange {
		return A11yTextChange{At: at, Removed: len([]rune(old)), Inserted: len([]rune(now)), Old: old, New: now}
	}
	for _, tc := range []struct {
		name, old, now string
		want           []A11yTextChange
	}{
		{"nothing", "a", "a", nil},
		{"typed", "日b", "日éb", []A11yTextChange{change(1, "", "é")}},
		{"one of the same first byte", "é", "è", []A11yTextChange{change(0, "é", "è")}},
		{"one of the same last byte", "xé", "xĩ", []A11yTextChange{change(1, "é", "ĩ")}},
		{"scrolled", "1\n2\n3\n", "2\n3\n4\n", []A11yTextChange{change(0, "1\n", ""), change(4, "", "4\n")}},
		{"scrolled, and the last line went on", "1\n2\n$ l", "2\n$ ls\nout", []A11yTextChange{change(0, "1\n", ""), change(5, "", "s\nout")}},
		{"all new", "ab\ncd\n", "x\n", []A11yTextChange{change(0, "ab\ncd", "x")}},
	} {
		var s A11yString
		s.Set(tc.old)
		s.Changed()
		s.Set(tc.now)
		if got := s.Changed(); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
	var s A11yString
	s.Set(strings.Repeat("é", 2*A11yTextMax))
	if c := s.Changed()[0]; c.Inserted != 2*A11yTextMax || len([]rune(c.New)) != A11yTextMax {
		t.Errorf("%d characters came, and %d were told", c.Inserted, len([]rune(c.New)))
	}
}

// A status line is said when it comes and when it changes, but not more often
// than once a second: a count that goes on ends with where it ended.
func TestSyncA11yNamedLiveRegions(t *testing.T) {
	w := newA11yWindow()
	w.initA11y()
	show := func(status string) {
		w.layout = Layout{Shape: &Shape{A11YRole: AccessRoleGroup}}
		if status != "" {
			w.layout.Children = []Layout{{Shape: &Shape{
				ID: "status", A11YRole: AccessRoleGroup, A11YState: AccessStateLive, a11Y: &accessInfo{Label: status},
			}}}
		}
		w.a11y.lastSync, w.a11y.dirty = time.Time{}, true
		w.syncA11y()
	}
	show("")
	for _, status := range []string{"Loading", "1 of 3", "2 of 3", "3 of 3"} {
		show(status)
	}
	for key, at := range w.a11y.liveSaid {
		w.a11y.liveSaid[key] = at.Add(-liveInterval)
	}
	show("3 of 3")
	show("3 of 3")
	if got := strings.Join(w.nativePlatform.(*mockA11yPlatform).announce, ", "); got != "Loading, 3 of 3" {
		t.Errorf("said %q", got)
	}
}
