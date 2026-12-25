//go:build linux

// Package atspi provides AT-SPI2 accessibility bridge for Linux.
//
// The interfaces, their signatures and the numbers of roles and states are
// those of at-spi2-core (its xml directory and atspi-constants.h). libatspi,
// which every client is built on, refuses an answer or an event of any other
// signature.
package atspi

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/godbus/dbus/v5"
)

const (
	busName     = "org.a11y.Bus"
	busPath     = "/org/a11y/bus"
	busIface    = "org.a11y.Bus"
	registryBus = "org.a11y.atspi.Registry"
	registryObj = "/org/a11y/atspi/registry"
	socketIface = "org.a11y.atspi.Socket"

	eventObject = "org.a11y.atspi.Event.Object."
	eventWindow = "org.a11y.atspi.Event.Window."

	// connectWait bounds each step of getting to the bus, and replyWait how
	// long a question waits for the main thread.
	connectWait = 10 * time.Second
	replyWait   = time.Second
	// outMax is how many events wait to be sent. What comes when there are
	// more is dropped: the main thread never waits for the bus.
	outMax = 1024
)

// Bridge manages the AT-SPI2 D-Bus connection and object tree.
type Bridge struct {
	win            *gui.Window
	actionCallback func(action, index int)
	// listening is whether any client asked the registry for events. Without
	// one there is nobody to tell of a change.
	listening atomic.Bool
	out       chan signal
	stop      context.CancelFunc

	mu      sync.Mutex
	conn    *dbus.Conn // nil until the registry took the window in
	busName string
	desktop ref // the registry's, the application's parent
	appID   int32

	nodes   []gui.A11yNode
	focused int
	title   string
	active  bool
	tree    tree
	// built is whether tree is that of nodes. Nothing is built until a
	// client asks or listens.
	built bool
	// told is what clients know: they keep names and states until an event
	// says that they changed.
	told toldState
}

type toldState struct {
	things map[int32]said
	texts  map[int32]saidText
	focus  int32
	// chosen is what the keys chose while they went to focus, and its name:
	// a row of a list that is filtered may stay the first and be another one.
	chosen int32
	called string
	title  string
	active bool
}

// said is what a client was told of a thing it asked about.
type said struct {
	name, description string
	state             uint64
	// forgotten: the client knows no description any more.
	forgotten bool
}

// signal is an event on its way out.
type signal struct {
	path       dbus.ObjectPath
	name       string
	detail     string
	val1, val2 int32
	any        any
}

// ref is how an object is named on the bus.
type ref struct {
	Name string
	Path dbus.ObjectPath
}

// Init connects to the AT-SPI2 accessibility bus and registers win as an
// application, in the background: a bus that is slow to start must not hold
// the first frame. If any step fails, the bridge is a no-op.
func (b *Bridge) Init(win *gui.Window, cb func(action, index int)) {
	if win == nil {
		return
	}
	b.win, b.actionCallback = win, cb
	b.focused, b.told.focus, b.told.chosen = -1, noThing, noThing
	b.out = make(chan signal, outMax)
	ctx, cancel := context.WithCancel(context.Background())
	b.stop = cancel
	go b.connect(ctx)
}

// address is that of the accessibility bus.
func address(ctx context.Context) (addr string, err error) {
	if addr = os.Getenv("AT_SPI_BUS_ADDRESS"); addr != "" {
		return addr, nil
	}
	session, err := dbus.SessionBus()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, connectWait)
	defer cancel()
	err = session.Object(busName, busPath).CallWithContext(ctx, busIface+".GetAddress", 0).Store(&addr)
	return addr, err
}

func (b *Bridge) connect(ctx context.Context) {
	addr, err := address(ctx)
	if err != nil || addr == "" {
		return
	}
	conn, err := dbus.Connect(addr, dbus.WithContext(ctx))
	if err != nil {
		return
	}
	b.mu.Lock()
	b.busName = conn.Names()[0]
	b.mu.Unlock()
	b.export(conn)
	defer b.listening.Store(false)

	call := func(path dbus.ObjectPath, method string, args ...any) *dbus.Call {
		ctx, cancel := context.WithTimeout(ctx, connectWait)
		defer cancel()
		return conn.Object(registryBus, path).CallWithContext(ctx, method, 0, args...)
	}
	// Whether anybody listens, now and whenever that changes.
	changes := make(chan *dbus.Signal, 16)
	conn.Signal(changes)
	_ = conn.AddMatchSignal(dbus.WithMatchInterface(registryBus))
	listeners := func() {
		c := call(registryObj, registryBus+".GetRegisteredEvents")
		if c.Err != nil || len(c.Body) != 1 {
			return
		}
		events, _ := c.Body[0].([][]any)
		b.listening.Store(len(events) > 0)
		if len(events) > 0 {
			// What the client is to hear first is where the keyboard is.
			b.win.QueueCommand(func(w *gui.Window) { w.InvalidateLayout() })
		}
	}
	listeners()

	// The registry's Embed takes a (so) struct.
	var desktop ref
	if call(rootPath, socketIface+".Embed", ref{b.busName, appPath}).Store(&desktop) != nil {
		_ = conn.Close()
		return
	}
	b.mu.Lock()
	b.conn, b.desktop = conn, desktop
	b.mu.Unlock()

	for {
		select {
		case <-ctx.Done():
			_ = conn.Close()
			return
		case <-conn.Context().Done():
			return
		case <-changes:
			for len(changes) > 0 {
				<-changes
			}
			listeners()
		case s := <-b.out:
			// The last field was the application's root, and is a bag of
			// properties since at-spi2-core 2.50.
			_ = conn.Emit(s.path, s.name, s.detail, s.val1, s.val2, dbus.MakeVariant(s.any), map[string]dbus.Variant{})
		}
	}
}

// Sync updates the bridge's node snapshot and tells clients what
// changed. Called from the GUI thread.
func (b *Bridge) Sync(nodes []gui.A11yNode, count, focusedIdx int) {
	if b.win == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nodes = append(b.nodes[:0], nodes[:count]...)
	b.focused, b.built = focusedIdx, false
	b.title, b.active = b.win.Config.Title, b.win.HasFocus()
	if b.listening.Load() {
		b.tell()
	}
}

// Listening reports whether any client wants to hear of changes.
func (b *Bridge) Listening() bool { return b.listening.Load() }

// Destroy closes the AT-SPI2 bus connection.
func (b *Bridge) Destroy() {
	if b.stop != nil {
		b.stop()
	}
}

// Announce has a screen reader say text.
func (b *Bridge) Announce(text string) {
	b.emit(signal{path: windowPath, name: eventObject + "Announcement", val1: 1, any: text}) // 1: polite
}

// emit sends an event, if there is anybody to hear it.
func (b *Bridge) emit(s signal) {
	if !b.listening.Load() {
		return
	}
	select {
	case b.out <- s:
	default:
	}
}

// tell emits what became different since the last call of it.
func (b *Bridge) tell() {
	b.build()
	was := &b.told
	if b.title != was.title {
		was.title = b.title
		b.emit(signal{path: windowPath, name: eventObject + "PropertyChange", detail: "accessible-name", any: b.title})
	}
	if b.active != was.active {
		was.active = b.active
		b.emit(signal{path: windowPath, name: eventObject + "StateChanged", detail: "active", val1: flag(b.active), any: int32(0)})
		name := "Deactivate"
		if b.active {
			name = "Activate"
		}
		b.emit(signal{path: windowPath, name: eventWindow + name, any: b.title})
	}
	focus := noThing
	if b.active && b.tree.focus >= 0 {
		focus = b.tree.things[b.tree.focus].id
	}
	if focus != was.focus {
		if _, there := b.tree.byID[was.focus]; there {
			b.emit(signal{path: pathOf(was.focus), name: eventObject + "StateChanged", detail: "focused", any: int32(0)})
		}
		was.focus = focus
	} else {
		focus = noThing
	}
	for id, s := range was.things {
		i, there := b.tree.byID[id]
		if !there {
			delete(was.things, id)
			continue
		}
		now := b.said(&b.tree.things[i])
		if now.name == s.name && now.description == s.description && now.state == s.state {
			continue
		}
		path := pathOf(id)
		if now.name != s.name {
			b.emit(signal{path: path, name: eventObject + "PropertyChange", detail: "accessible-name", any: now.name})
		}
		switch {
		case now.description == s.description || s.forgotten:
		case b.nodes[b.tree.things[i].node].Text != nil:
			// What describes a text may go with it and change all the time,
			// as the number of its lines. Without the new value a client
			// forgets the one it knows and says nothing, so that is told once
			// until it asks again.
			b.emit(signal{path: path, name: eventObject + "PropertyChange", detail: "accessible-description", any: int32(0)})
			now.forgotten = true
		default:
			b.emit(signal{path: path, name: eventObject + "PropertyChange", detail: "accessible-description", any: now.description})
		}
		now.forgotten = now.forgotten || s.forgotten
		was.things[id] = now
		for bit, name := range stateNames {
			if on := now.state>>bit&1 == 1; on != (s.state>>bit&1 == 1) {
				b.emit(signal{path: path, name: eventObject + "StateChanged", detail: name, val1: flag(on), any: int32(0)})
			}
		}
	}
	if focus != noThing {
		b.emit(signal{path: pathOf(focus), name: eventObject + "StateChanged", detail: "focused", val1: 1, any: int32(0)})
	}
	b.tellTexts()
	chosen, called := noThing, ""
	if b.active && b.tree.active >= 0 {
		t := &b.tree.things[b.tree.active]
		chosen, called = t.id, b.name(t)
	}
	if (chosen != was.chosen || called != was.called) && chosen != noThing {
		b.emit(signal{path: pathOf(was.focus), name: eventObject + "ActiveDescendantChanged", val1: b.tree.things[b.tree.active].at, any: b.ref(b.tree.active)})
	}
	was.chosen, was.called = chosen, called
}

func flag(on bool) int32 {
	if on {
		return 1
	}
	return 0
}

// appName is what a client calls the application.
func (b *Bridge) appName() string {
	if name := b.win.Config.AppInfo.Name; name != "" {
		return name
	}
	return filepath.Base(os.Args[0])
}
