//go:build linux

package atspi

import (
	"strconv"
	"strings"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/godbus/dbus/v5"
)

const (
	// Every object of an application is below treePath: rootPath, whose
	// name libatspi knows, the window, and the nodes by number.
	treePath   = "/org/a11y/atspi/accessible"
	rootPath   = dbus.ObjectPath(treePath + "/root")
	appPath    = rootPath
	windowPath = dbus.ObjectPath(treePath + "/window")

	appID, windowID, firstID = int32(0), int32(1), int32(2)
	noThing                  = int32(-1)
)

// thing is an object that a client can ask about: the application, its
// window, or a node.
type thing struct {
	id int32
	// node is its index in the bridge's nodes, or -1.
	node int
	// parent, first, next and last are indices in tree.things, -1 for none.
	parent, first, next, last int
	at, kids                  int32 // its place in its parent; how many it has
}

// identity is what makes a node the same one in the next sync. Clients
// keep an object by its path, so the path must go with the widget and not
// with its place in the array: that is what a node's index says, and the
// indices of all nodes change with the first row that comes or goes. A node
// with an ID is that ID below its parent, any other the nth of its role.
type identity struct {
	parent int32
	id     string
	role   gui.AccessRole
	nth    int32
}

// tree is the nodes as objects: things[0] is the application, things[1]
// the window.
type tree struct {
	things []thing
	byID   map[int32]int
	focus  int // the thing that the keyboard is on, or -1
	active int // what the keys choose while they go to focus, or -1

	ids, lastIDs map[identity]int32
	counts       map[identity]int32
	of           []int // the index in things of each node
	lastID       int32
}

// build makes the tree of the nodes. Called under the lock.
func (b *Bridge) build() {
	t := &b.tree
	if b.built {
		return
	}
	b.built = true
	if t.ids == nil {
		t.ids, t.lastIDs = map[identity]int32{}, map[identity]int32{}
		t.counts, t.byID = map[identity]int32{}, map[int32]int{}
		t.lastID = firstID - 1
		b.told.things = map[int32]said{}
	}
	t.ids, t.lastIDs = t.lastIDs, t.ids
	clear(t.ids)
	clear(t.counts)
	clear(t.byID)
	t.things, t.of, t.focus, t.active = t.things[:0], t.of[:0], -1, -1
	t.add(appID, -1, -1)
	t.add(windowID, -1, 0)
	for i := range b.nodes {
		n := &b.nodes[i]
		if n.Echo {
			t.of = append(t.of, -1)
			continue
		}
		parent := 1
		if n.ParentIdx >= 0 {
			parent = t.of[n.ParentIdx]
		}
		key := identity{parent: t.things[parent].id, id: n.ID, role: n.Role}
		nth := t.counts[key]
		t.counts[key] = nth + 1
		key.nth = nth
		id, known := t.lastIDs[key]
		if !known {
			// Never one used before: a client may still know what that was.
			t.lastID++
			id = t.lastID
		}
		t.ids[key] = id
		t.of = append(t.of, t.add(id, i, parent))
	}
	if b.focused >= 0 && b.focused < len(t.of) {
		n := &b.nodes[b.focused]
		t.focus = t.of[b.focused]
		for i := 0; n.Active != "" && i < len(b.nodes); i++ {
			switch inside := i >= n.ChildrenStart && i < n.ChildrenStart+n.ChildrenCount; {
			case b.nodes[i].ID != n.Active:
			case inside && n.Text == nil:
				t.focus = t.of[i] // of a list the keyboard is on one item
			default:
				t.active = t.of[i]
			}
		}
	}
}

func (t *tree) add(id int32, node, parent int) int {
	i := len(t.things)
	t.things = append(t.things, thing{id: id, node: node, parent: parent, first: -1, next: -1, last: -1})
	t.byID[id] = i
	if parent >= 0 {
		p := &t.things[parent]
		t.things[i].at = p.kids
		if p.kids == 0 {
			p.first = i
		} else {
			t.things[p.last].next = i
		}
		p.last = i
		p.kids++
	}
	return i
}

func pathOf(id int32) dbus.ObjectPath {
	switch id {
	case appID:
		return appPath
	case windowID:
		return windowPath
	}
	return dbus.ObjectPath(treePath + "/" + strconv.Itoa(int(id)))
}

// idOf is the other way round, noThing for a path of no node.
func idOf(path dbus.ObjectPath) int32 {
	switch path {
	case appPath:
		return appID
	case windowPath:
		return windowID
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(string(path), treePath+"/"), 10, 32)
	if err != nil || n < int64(firstID) {
		return noThing
	}
	return int32(n)
}

// ref is a thing by its index, or the null object.
func (b *Bridge) ref(i int) ref {
	if i < 0 {
		return ref{b.busName, "/org/a11y/atspi/null"}
	}
	return ref{b.busName, pathOf(b.tree.things[i].id)}
}

// nodeOf is the node of a thing; an empty one for the application and the
// window.
func (b *Bridge) nodeOf(t *thing) gui.A11yNode {
	if t.node < 0 {
		return gui.A11yNode{}
	}
	return b.nodes[t.node]
}

func (b *Bridge) name(t *thing) string {
	switch t.id {
	case appID:
		return b.appName()
	case windowID:
		return b.title
	}
	n := &b.nodes[t.node]
	if n.Label != "" || len(actionsOf(n.Role)) == 0 {
		return n.Label
	}
	// A button without a name of its own has that of the texts on it.
	var texts []string
	for _, in := range b.nodes[n.ChildrenStart : n.ChildrenStart+n.ChildrenCount] {
		if in.Role == gui.AccessRoleStaticText && in.Label != "" {
			texts = append(texts, in.Label)
		}
	}
	return strings.Join(texts, " ")
}

func (b *Bridge) role(t *thing) uint32 {
	switch t.id {
	case appID:
		return roleApplication
	case windowID:
		return roleFrame
	}
	if b.nodes[t.node].Password {
		return rolePasswordText
	}
	if role := b.nodes[t.node].Role; int(role) < len(atspiRole) {
		return atspiRole[role]
	}
	return roleInvalid
}

func (b *Bridge) state(t *thing) [2]uint32 {
	if t.node >= 0 {
		n := &b.nodes[t.node]
		focused := b.active && b.tree.focus >= 0 && b.tree.things[b.tree.focus].id == t.id
		bits := atspiState(n.State, focused)
		if n.Focusable {
			setBit(&bits, stateFocusable)
		}
		if n.Text != nil {
			setBit(&bits, stateSelectable)
			if n.Role == gui.AccessRoleTextField {
				setBit(&bits, stateSingleLine)
			} else {
				setBit(&bits, stateMultiLine)
			}
			if isEditable(n) {
				setBit(&bits, stateEditable)
			}
		}
		return bits
	}
	bits := atspiState(gui.AccessStateNone, false)
	if t.id == windowID && b.active {
		setBit(&bits, stateActive)
	}
	return bits
}

func (b *Bridge) said(t *thing) said {
	bits := b.state(t)
	return said{name: b.name(t), description: b.nodeOf(t).Description, state: uint64(bits[1])<<32 | uint64(bits[0])}
}
