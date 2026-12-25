//go:build linux

package atspi

import (
	"github.com/go-gui-org/go-gui/gui"
	"github.com/godbus/dbus/v5"
)

const (
	ifaceAccessible  = "org.a11y.atspi.Accessible"
	ifaceAction      = "org.a11y.atspi.Action"
	ifaceApplication = "org.a11y.atspi.Application"
	ifaceComponent   = "org.a11y.atspi.Component"
	ifaceValue       = "org.a11y.atspi.Value"
	ifaceProperties  = "org.freedesktop.DBus.Properties"

	coordParent = 2 // ATSPI_COORD_TYPE_PARENT
	layerWidget = 3 // ATSPI_LAYER_WIDGET
	layerWindow = 7 // ATSPI_LAYER_WINDOW
)

// rect is where an object is drawn.
type rect struct{ X, Y, W, H int32 }

type relation struct {
	Kind uint32
	To   []ref
}

type actionInfo struct{ Name, Description, Keys string }

// attributes and values are what an object tells of itself by name.
type (
	attributes = map[string]string
	values     = map[string]dbus.Variant
)

func unknownObject() *dbus.Error {
	return dbus.NewError("org.freedesktop.DBus.Error.UnknownObject", []any{"no such object"})
}

// ask runs fn for the object that m is addressed to.
func ask[T any](b *Bridge, m dbus.Message, fn func(t *thing) T) (v T, err *dbus.Error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	err = unknownObject() // also of one that panics
	defer b.win.ContainPanic(gui.DuringA11y, nil)
	t := b.find(m)
	if t == nil {
		return v, err
	}
	return fn(t), nil
}

// find is the object that m is addressed to, or nil. Called under the lock.
func (b *Bridge) find(m dbus.Message) *thing {
	path, _ := m.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)
	b.build()
	i, ok := b.tree.byID[idOf(path)]
	if !ok {
		return nil
	}
	t := &b.tree.things[i]
	if _, known := b.told.things[t.id]; !known && t.id != appID {
		b.told.things[t.id] = b.said(t)
	}
	return t
}

// export answers for every object of the application.
func (b *Bridge) export(conn *dbus.Conn) {
	for iface, methods := range map[string]map[string]any{
		ifaceAccessible:  b.accessible(),
		ifaceComponent:   b.component(),
		ifaceAction:      b.action(),
		ifaceApplication: {"GetLocale": func(uint32) (string, *dbus.Error) { return "", nil }},
		ifaceProperties:  b.properties(),
		ifaceText:        b.text(), ifaceEditableText: b.editableText(),
	} {
		_ = conn.ExportSubtreeMethodTable(methods, treePath, iface)
	}
	// Clients ask for all objects at once when they meet an application, and
	// get none: they ask for each when they need it.
	_ = conn.ExportMethodTable(map[string]any{
		"GetItems": func() ([]cacheItem, *dbus.Error) { return []cacheItem{}, nil },
	}, "/org/a11y/atspi/cache", "org.a11y.atspi.Cache")
}

type cacheItem struct {
	Object, Application, Parent ref
	At, Kids                    int32
	Interfaces                  []string
	Name                        string
	Role                        uint32
	Description                 string
	State                       []uint32
}

func (b *Bridge) accessible() map[string]any {
	roleName := func(m dbus.Message) (string, *dbus.Error) {
		return ask(b, m, func(t *thing) string { return roleNames[b.role(t)] })
	}
	return map[string]any{
		"GetChildAtIndex": func(m dbus.Message, index int32) (ref, *dbus.Error) {
			return ask(b, m, func(t *thing) ref {
				i := t.first
				for ; i >= 0 && index > 0; index-- {
					i = b.tree.things[i].next
				}
				if index < 0 {
					i = -1
				}
				return b.ref(i)
			})
		},
		"GetChildren": func(m dbus.Message) ([]ref, *dbus.Error) {
			return ask(b, m, func(t *thing) []ref {
				kids := make([]ref, 0, t.kids)
				for i := t.first; i >= 0; i = b.tree.things[i].next {
					kids = append(kids, b.ref(i))
				}
				return kids
			})
		},
		"GetIndexInParent": func(m dbus.Message) (int32, *dbus.Error) {
			return ask(b, m, func(t *thing) int32 { return t.at })
		},
		"GetRelationSet": func(m dbus.Message) ([]relation, *dbus.Error) {
			return ask(b, m, func(*thing) []relation { return []relation{} })
		},
		"GetRole":              func(m dbus.Message) (uint32, *dbus.Error) { return ask(b, m, b.role) },
		"GetRoleName":          roleName,
		"GetLocalizedRoleName": roleName,
		"GetState": func(m dbus.Message) ([]uint32, *dbus.Error) {
			return ask(b, m, func(t *thing) []uint32 { bits := b.state(t); return bits[:] })
		},
		"GetAttributes":  func(m dbus.Message) (attributes, *dbus.Error) { return ask(b, m, b.attributes) },
		"GetApplication": func(m dbus.Message) (ref, *dbus.Error) { return ask(b, m, func(*thing) ref { return b.ref(0) }) },
		"GetInterfaces":  func(m dbus.Message) ([]string, *dbus.Error) { return ask(b, m, b.interfaces) },
	}
}

func (b *Bridge) attributes(t *thing) attributes {
	all := attributes{"toolkit": "go-gui"}
	if b.nodeOf(t).State.Has(gui.AccessStateLive) {
		all["live"], all["container-live"] = "polite", "polite"
	}
	return all
}

func (b *Bridge) interfaces(t *thing) []string {
	if t.id == appID {
		return []string{ifaceAccessible, ifaceApplication}
	}
	all := []string{ifaceAccessible, ifaceComponent}
	n := b.nodeOf(t)
	if len(actionsOf(n.Role)) > 0 {
		all = append(all, ifaceAction)
	}
	if n.ValueMin != n.ValueMax {
		all = append(all, ifaceValue)
	}
	if n.Text != nil {
		all = append(all, ifaceText)
	}
	if isEditable(&n) {
		all = append(all, ifaceEditableText)
	}
	return all
}

// place is where an object is drawn. The window does not know where it is
// on the screen (on Wayland nobody tells it), so a place on the screen is
// one in the window, as with other toolkits.
func (b *Bridge) place(t *thing, coord uint32) rect {
	if t.id == windowID {
		w, h := b.win.WindowSize()
		return rect{0, 0, int32(w), int32(h)}
	}
	n := b.nodeOf(t)
	r := rect{int32(n.X), int32(n.Y), int32(n.W), int32(n.H)}
	if coord == coordParent && t.parent > 1 {
		p := b.nodeOf(&b.tree.things[t.parent])
		r.X, r.Y = r.X-int32(p.X), r.Y-int32(p.Y)
	}
	return r
}

func (r rect) has(x, y int32) bool { return x >= r.X && y >= r.Y && x < r.X+r.W && y < r.Y+r.H }

func (b *Bridge) component() map[string]any {
	return map[string]any{
		"Contains": func(m dbus.Message, x, y int32, coord uint32) (bool, *dbus.Error) {
			return ask(b, m, func(t *thing) bool { return b.place(t, coord).has(x, y) })
		},
		"GetAccessibleAtPoint": func(m dbus.Message, x, y int32, _ uint32) (ref, *dbus.Error) {
			return ask(b, m, func(*thing) ref {
				// The last one is on top, and comes after what it is in.
				for i := len(b.tree.things) - 1; i > 0; i-- {
					if b.place(&b.tree.things[i], 0).has(x, y) {
						return b.ref(i)
					}
				}
				return b.ref(-1)
			})
		},
		"GetExtents": func(m dbus.Message, coord uint32) (rect, *dbus.Error) {
			return ask(b, m, func(t *thing) rect { return b.place(t, coord) })
		},
		"GetPosition": func(m dbus.Message, coord uint32) (int32, int32, *dbus.Error) {
			r, err := ask(b, m, func(t *thing) rect { return b.place(t, coord) })
			return r.X, r.Y, err
		},
		"GetSize": func(m dbus.Message) (int32, int32, *dbus.Error) {
			r, err := ask(b, m, func(t *thing) rect { return b.place(t, 0) })
			return r.W, r.H, err
		},
		"GetLayer": func(m dbus.Message) (uint32, *dbus.Error) {
			return ask(b, m, func(t *thing) uint32 {
				if t.id == windowID {
					return layerWindow
				}
				return layerWidget
			})
		},
		"GetMDIZOrder": func(dbus.Message) (int16, *dbus.Error) { return 0, nil },
		"GetAlpha":     func(dbus.Message) (float64, *dbus.Error) { return 1, nil },
		"GrabFocus": func(m dbus.Message) (bool, *dbus.Error) {
			n, err := ask(b, m, b.nodeOf)
			if err != nil || !n.Focusable || n.ID == "" || n.State.Has(gui.AccessStateDisabled) {
				return false, err
			}
			b.win.QueueCommand(func(w *gui.Window) { w.SetFocus(n.ID) })
			return true, nil
		},
	}
}

var actionNames = map[int]string{
	gui.A11yActionPress: "press", gui.A11yActionIncrement: "increment", gui.A11yActionDecrement: "decrement",
	gui.A11yActionConfirm: "confirm", gui.A11yActionCancel: "cancel",
}

// actionsOf is what can be done to a node of a role: nothing to one that is
// only there to be read, or to be typed into.
func actionsOf(role gui.AccessRole) []int {
	switch role {
	case gui.AccessRoleNone, gui.AccessRoleDialog, gui.AccessRoleGroup, gui.AccessRoleHeading, gui.AccessRoleImage,
		gui.AccessRoleProgressBar, gui.AccessRoleStaticText, gui.AccessRoleTerminal, gui.AccessRoleTextArea, gui.AccessRoleToolbar:
		return nil
	case gui.AccessRoleSlider:
		return []int{gui.A11yActionPress, gui.A11yActionIncrement, gui.A11yActionDecrement, gui.A11yActionConfirm, gui.A11yActionCancel}
	}
	return []int{gui.A11yActionPress, gui.A11yActionConfirm, gui.A11yActionCancel}
}

func (b *Bridge) action() map[string]any {
	name := func(m dbus.Message, i int32) (string, *dbus.Error) {
		return ask(b, m, func(t *thing) string {
			if all := actionsOf(b.nodeOf(t).Role); i >= 0 && int(i) < len(all) {
				return actionNames[all[i]]
			}
			return ""
		})
	}
	none := func(dbus.Message, int32) (string, *dbus.Error) { return "", nil }
	return map[string]any{
		"GetName": name, "GetLocalizedName": name, "GetDescription": none, "GetKeyBinding": none,
		"GetActions": func(m dbus.Message) ([]actionInfo, *dbus.Error) {
			return ask(b, m, func(t *thing) []actionInfo {
				all := []actionInfo{}
				for _, a := range actionsOf(b.nodeOf(t).Role) {
					all = append(all, actionInfo{Name: actionNames[a]})
				}
				return all
			})
		},
		"DoAction": func(m dbus.Message, i int32) (bool, *dbus.Error) {
			node, action := -1, 0
			_, err := ask(b, m, func(t *thing) bool {
				if all := actionsOf(b.nodeOf(t).Role); i >= 0 && int(i) < len(all) {
					node, action = t.node, all[i]
				}
				return true
			})
			if err != nil || node < 0 || b.actionCallback == nil {
				return false, err
			}
			b.actionCallback(action, node)
			return true, nil
		},
	}
}

// property is a value of a D-Bus property.
func (b *Bridge) property(t *thing, iface string) map[string]any {
	n := b.nodeOf(t)
	switch iface {
	case ifaceAccessible:
		parent := b.desktop
		if t.parent >= 0 {
			parent = b.ref(t.parent)
		}
		return map[string]any{
			"version": uint32(1), "Name": b.name(t), "Description": n.Description, "Parent": parent, "ChildCount": t.kids,
			"Locale": "", "AccessibleId": n.ID, "HelpText": "",
		}
	case ifaceApplication:
		return map[string]any{
			"version": uint32(1), "ToolkitName": "go-gui", "ToolkitVersion": "", "Version": "", "AtspiVersion": "2.1", "InterfaceVersion": uint32(1), "Id": b.appID,
		}
	case ifaceComponent:
		return map[string]any{"version": uint32(1)}
	case ifaceAction:
		return map[string]any{"version": uint32(1), "NActions": int32(len(actionsOf(n.Role)))}
	case ifaceValue:
		return map[string]any{
			"version": uint32(1), "MinimumValue": float64(n.ValueMin), "MaximumValue": float64(n.ValueMax), "MinimumIncrement": float64(0),
			"CurrentValue": float64(n.ValueNum), "Text": n.Value,
		}
	}
	return nil
}

func (b *Bridge) properties() map[string]any {
	all := func(m dbus.Message, iface string) (map[string]any, *dbus.Error) {
		if iface == ifaceText {
			return b.textProperties(m)
		}
		return ask(b, m, func(t *thing) map[string]any {
			if s := b.told.things[t.id]; s.forgotten && iface == ifaceAccessible {
				s.description, s.forgotten = b.nodeOf(t).Description, false
				b.told.things[t.id] = s
			}
			return b.property(t, iface)
		})
	}
	return map[string]any{
		"Get": func(m dbus.Message, iface, name string) (dbus.Variant, *dbus.Error) {
			props, err := all(m, iface)
			if err != nil {
				return dbus.Variant{}, err
			}
			v, ok := props[name]
			if !ok {
				return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", []any{iface + "." + name})
			}
			return dbus.MakeVariant(v), nil
		},
		"GetAll": func(m dbus.Message, iface string) (values, *dbus.Error) {
			props, err := all(m, iface)
			out := values{}
			for name, v := range props {
				out[name] = dbus.MakeVariant(v)
			}
			return out, err
		},
		// The registry numbers its applications.
		"Set": func(_ dbus.Message, iface, name string, v dbus.Variant) *dbus.Error {
			id, ok := v.Value().(int32)
			if iface != ifaceApplication || name != "Id" || !ok {
				return dbus.NewError("org.freedesktop.DBus.Error.PropertyReadOnly", []any{iface + "." + name})
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			b.appID = id
			return nil
		},
	}
}
