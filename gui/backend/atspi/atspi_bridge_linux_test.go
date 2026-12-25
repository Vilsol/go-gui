//go:build linux

package atspi

import (
	"testing"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/godbus/dbus/v5"
)

// bridgeOf is a bridge without a bus over nodes.
func bridgeOf(cb func(action, index int), nodes ...gui.A11yNode) *Bridge {
	b := &Bridge{win: &gui.Window{}, actionCallback: cb}
	b.Sync(nodes, len(nodes), -1)
	return b
}

// path is that of the node with a label.
func (b *Bridge) path(t *testing.T, label string) dbus.Message {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.build()
	for i := range b.tree.things {
		if th := &b.tree.things[i]; th.node >= 0 && b.nodes[th.node].Label == label {
			return dbus.Message{Headers: map[dbus.HeaderField]dbus.Variant{dbus.FieldPath: dbus.MakeVariant(pathOf(th.id))}}
		}
	}
	t.Fatalf("no node %q", label)
	return dbus.Message{}
}

// Two bridges must route actions to their own window's callback: a
// shared bridge would deliver window 1's press to window 2.
func TestBridgesRouteActionsToOwningWindow(t *testing.T) {
	var got1, got2 [][2]int
	button := func(label string) gui.A11yNode {
		return gui.A11yNode{Label: label, Role: gui.AccessRoleButton, ParentIdx: -1}
	}
	b1 := bridgeOf(func(action, index int) { got1 = append(got1, [2]int{action, index}) }, button("a"), button("b"))
	b2 := bridgeOf(func(action, index int) { got2 = append(got2, [2]int{action, index}) }, button("a"), button("b"))
	do := func(b *Bridge, label string, i int32) {
		t.Helper()
		ok, err := b.action()["DoAction"].(func(dbus.Message, int32) (bool, *dbus.Error))(b.path(t, label), i)
		if !ok || err != nil {
			t.Fatalf("DoAction(%d) on %q: %v, %v", i, label, ok, err)
		}
	}

	do(b1, "b", 0)
	if len(got1) != 1 || got1[0] != [2]int{gui.A11yActionPress, 1} || len(got2) != 0 {
		t.Errorf("after a press in window 1: %v and %v", got1, got2)
	}
	do(b2, "a", 1)
	if len(got2) != 1 || got2[0] != [2]int{gui.A11yActionConfirm, 0} || len(got1) != 1 {
		t.Errorf("after a confirm in window 2: %v and %v", got1, got2)
	}
}

// A node keeps its path when others come and go before it, and a path is
// never given to another node.
func TestPathsGoWithTheNodes(t *testing.T) {
	list := gui.A11yNode{Label: "list", Role: gui.AccessRoleList, ParentIdx: -1}
	row := func(id string) gui.A11yNode {
		return gui.A11yNode{ID: id, Label: id, Role: gui.AccessRoleListItem, ParentIdx: 0}
	}
	b := bridgeOf(nil, list, row("a"), row("b"))
	a, was := b.path(t, "a"), b.path(t, "b").Headers[dbus.FieldPath]
	now := []gui.A11yNode{list, row("c"), row("b")}
	b.Sync(now, len(now), -1)
	if is := b.path(t, "b").Headers[dbus.FieldPath]; is != was {
		t.Errorf("b was %v and is %v", was, is)
	}
	if _, err := ask(b, a, b.name); err == nil {
		t.Error("the path of a row that went still answers")
	}
}
