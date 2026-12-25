package gui

import (
	"strconv"
	"time"
	"unicode"
)

// Accessibility action constants.
const (
	A11yActionPress     = 0
	A11yActionIncrement = 1
	A11yActionDecrement = 2
	A11yActionConfirm   = 3
	A11yActionCancel    = 4
)

// A11yNode is a flat accessibility node pushed to the native
// accessibility backend each frame.
type A11yNode struct {
	// ID is the widget's effective ID, empty for one without. With one a
	// node is the same thing in every sync, wherever it is in the array.
	ID            string
	Label         string
	Value         string
	Description   string
	ParentIdx     int
	ChildrenStart int
	ChildrenCount int
	X, Y, W, H    float32
	ValueNum      float32
	ValueMin      float32
	ValueMax      float32
	State         AccessState
	Role          AccessRole
	Focusable     bool
	// Text is that of an input, or ContainerCfg.A11YText. Main thread only.
	Text A11yText
	// Active is ContainerCfg.A11YActive.
	Active string
	// Password: the text is hidden from who looks at the window.
	Password bool
	// Echo: the node repeats the text of the input that it is in, or its
	// placeholder. A client that reads Text has it already.
	Echo bool
}

type liveNode struct {
	key   liveKey
	value string
	// named: value is the region's name, as that of a status line is.
	named bool
}

// liveKey identifies a live region across syncs. A non-empty id pins
// a designed, ID-bearing region on its own, across any tree or label
// movement; label and idx keep ID-less regions distinct per position.
// A region that moves reads as new and stays silent for a frame —
// never a spurious announcement — while its next value change
// announces normally.
type liveKey struct {
	id    string
	label string
	idx   int
}

// liveKeyFor builds the identity for one live region: the effective
// ID where the shape has one, else its label and node index.
func liveKeyFor(id, label string, idx int) liveKey {
	if id != "" {
		return liveKey{id: id}
	}
	return liveKey{label: label, idx: idx}
}

// a11ySyncInterval is the minimum time between accessibility
// tree syncs. 100ms (~10Hz) is responsive enough for screen
// readers while avoiding the cost of per-frame CGo calls.
const a11ySyncInterval = 100 * time.Millisecond

// a11y holds per-window accessibility backend state.
type a11y struct {
	lastSync       time.Time // throttle sync calls
	prevLiveValues map[liveKey]string
	nodes          []A11yNode // reused across frames
	liveNodes      []liveNode // reused across frames
	inputs         map[string]*a11yInput
	news           []string // to be announced
	// liveSaid is when a named live region was announced last.
	liveSaid   map[liveKey]time.Time
	wakePended bool
	// dirty is set by updateLocked (any layout rebuild) and
	// setFocusLocked (a real focus change — the focused index is part
	// of the pushed snapshot but no layout rebuild accompanies it).
	// syncA11y clears it only when it actually pushes, so a dirty tree
	// that hits the throttle retries the next frame. An idle window
	// with a clean tree never walks the tree or touches cgo (issue
	// #407).
	dirty       bool
	initialized bool
}

// initA11y lazily creates the native accessibility container.
// Called from frame loop, same pattern as IME.
func (w *Window) initA11y() {
	if w.a11y.initialized {
		return
	}
	w.a11y.initialized = true
	// The first sync must always run; the zero value of dirty is
	// false, so mark it here rather than in the struct literal.
	w.a11y.dirty = true

	if w.nativePlatform != nil {
		w.nativePlatform.A11yInit(func(action, index int) {
			// Platform action callbacks arrive on foreign threads —
			// VoiceOver re-entry, Android JNI, D-Bus workers — never
			// the main thread the layout belongs to. Queue onto it;
			// the command runs at the next frame start, against the
			// arranged tree rather than one mutating underfoot.
			w.QueueCommand(func(*Window) {
				a11yActionCallback(w, action, index)
			})
		})
	}
}

// syncA11y walks the layout tree, builds a flat node array,
// and pushes it to the native accessibility backend.
// Throttled to a11ySyncInterval to avoid expensive per-frame
// CGo calls. When the tree is clean — no layout rebuild and no
// focus change since the last push — the walk and the cgo call
// are skipped entirely (issue #407).
func (w *Window) syncA11y() {
	defer w.ContainPanic(DuringA11y, nil)
	if w.nativePlatform == nil || !w.a11y.initialized {
		return
	}
	if w.layout.Shape == nil {
		return
	}
	// A dirty tree that hits the throttle keeps its dirty flag and
	// retries on the next frame.
	if !w.a11y.dirty {
		return
	}
	// The window clock, so TestStep paces the throttle (#1262).
	// While a client listens, each change is told as it happens: who types
	// hears the character, and no later frame may come to tell of it.
	now := w.clockNow()
	if now.Sub(w.a11y.lastSync) < a11ySyncInterval && len(w.a11y.news) == 0 {
		if l, ok := w.nativePlatform.(a11yListener); !ok || !l.A11yListening() {
			return
		}
	}
	w.a11y.lastSync = now
	w.a11y.dirty = false

	// Reuse slices across frames.
	w.a11y.nodes = w.a11y.nodes[:0]
	w.a11y.liveNodes = w.a11y.liveNodes[:0]

	focusedIdx := a11yCollect(
		&w.layout, -1,
		&w.a11y.nodes,
		w.FocusID(),
		&w.a11y.liveNodes,
	)

	w.a11yInputTexts()

	// An emptied tree still pushes (possibly zero nodes) so the native
	// side clears its stale content instead of keeping it.
	w.nativePlatform.A11ySync(w.a11y.nodes, len(w.a11y.nodes), focusedIdx)

	w.a11yLive(now)
	for _, text := range w.a11y.news {
		w.nativePlatform.A11yAnnounce(text)
	}
	w.a11y.news = w.a11y.news[:0]
	// Update previous values.
	if w.a11y.prevLiveValues == nil {
		w.a11y.prevLiveValues = make(map[liveKey]string)
	}
	clear(w.a11y.prevLiveValues)
	for _, ln := range w.a11y.liveNodes {
		w.a11y.prevLiveValues[ln.key] = ln.value
	}
}

// liveInterval is how often a named live region is announced at most. A
// status that counts would be said without an end.
const liveInterval = time.Second

// a11yLive announces the live regions that changed. One with a name also is
// when it comes: it is a line that tells of something, as a toast does.
func (w *Window) a11yLive(now time.Time) {
	if l, ok := w.nativePlatform.(a11yListener); ok && !l.A11yListening() {
		return
	}
	for i := range w.a11y.liveNodes {
		ln := &w.a11y.liveNodes[i]
		prev, known := w.a11y.prevLiveValues[ln.key]
		if prev == ln.value || (!known && (!ln.named || w.a11y.prevLiveValues == nil)) {
			continue
		}
		if ln.named {
			if ago := now.Sub(w.a11y.liveSaid[ln.key]); ago < liveInterval {
				// What was said stays what is known, so this is news later.
				ln.value = prev
				w.a11yWake(liveInterval - ago)
				continue
			}
			if w.a11y.liveSaid == nil {
				w.a11y.liveSaid = map[liveKey]time.Time{}
			}
			w.a11y.liveSaid[ln.key] = now
		}
		if ln.value != "" {
			w.nativePlatform.A11yAnnounce(ln.value)
		}
	}
	for key := range w.a11y.liveSaid {
		if now.Sub(w.a11y.liveSaid[key]) > liveInterval {
			delete(w.a11y.liveSaid, key)
		}
	}
}

// a11yWake has the tree handed over again after a while, though nothing else
// may change until then.
func (w *Window) a11yWake(after time.Duration) {
	if w.a11y.wakePended {
		return
	}
	w.a11y.wakePended = true
	time.AfterFunc(after, func() {
		w.QueueCommand(func(w *Window) {
			w.a11y.wakePended = false
			w.markLayoutRefresh(refreshA11y)
		})
	})
}

// a11yListener is a platform that knows whether anybody listens to the
// events of the window.
type a11yListener interface{ A11yListening() bool }

// a11yInputTexts gives the inputs their text, and forgets those that went.
func (w *Window) a11yInputTexts() {
	inputs := 0
	for i := range w.a11y.nodes {
		if n := &w.a11y.nodes[i]; n.Echo && n.ParentIdx >= 0 {
			in := &w.a11y.nodes[n.ParentIdx]
			in.Text = w.a11yInputText(in.ID)
			inputs++
		}
	}
	if len(w.a11y.inputs) <= inputs {
		return
	}
	there := make(map[string]*a11yInput, inputs)
	for i := range w.a11y.nodes {
		if t, ok := w.a11y.nodes[i].Text.(*a11yInput); ok {
			there[t.id] = t
		}
	}
	w.a11y.inputs = there
}

// Announce has a screen reader say text, without moving to anything: news
// that a user who looks at the window sees by itself. It comes after what the
// next frame tells, such as that the caret moved, as that would cut it off.
// Nothing happens if no screen reader runs. Main thread only.
// exportaudit:keep — caller-facing API
func (w *Window) Announce(text string) {
	if text == "" || w.nativePlatform == nil {
		return
	}
	w.a11y.news = append(w.a11y.news, text)
	w.a11y.dirty = true
	if !w.inFramePass.Load() {
		w.markLayoutRefresh(refreshA11y)
	}
}

// a11yCollect recursively walks the layout tree and appends
// nodes to the flat array. Returns the index of the focused
// node, or -1 if not found.
func a11yCollect(
	layout *Layout,
	parentIdx int,
	nodes *[]A11yNode,
	focusID string,
	live *[]liveNode,
) int {
	return a11yCollectDepth(layout, parentIdx, nodes, focusID, live, false, 0)
}

func a11yCollectDepth(
	layout *Layout,
	parentIdx int,
	nodes *[]A11yNode,
	focusID string,
	live *[]liveNode,
	turned bool,
	depth int,
) int {
	focusedIdx := -1
	// Past the budget the walk stops descending, like every other
	// tree walk: the tree is not always the app's own — Markdown and
	// SVG build subtrees out of documents the app did not write —
	// so the frame drops deep input rather than the process.
	if overMaxDepth(depth) {
		return focusedIdx
	}
	if layout.Shape == nil {
		return focusedIdx
	}
	s := layout.Shape
	// An inert subtree (the turned-away face of a FlipPanel) is not in
	// the accessibility tree.
	if s.isInert() {
		return focusedIdx
	}
	// turned is set below a view transform or a quarter turn: only there
	// does a node's box differ from where it is drawn, so only there is
	// the ancestor walk of xfBoxToWindow paid.
	turned = turned || s.xf != nil || s.QuarterTurns > 0

	// Skip shapes without a11y role but recurse children.
	if a11ySkipped(s) {
		for i := range layout.Children {
			if fi := a11yCollectDepth(&layout.Children[i], parentIdx, nodes, focusID, live, turned, depth+1); fi >= 0 {
				focusedIdx = fi
			}
		}
		return focusedIdx
	}

	nodeIdx := len(*nodes)

	// Build label from AccessInfo or shape text.
	label := ""
	value := ""
	description := ""
	var valueNum, valueMin, valueMax float32
	var text A11yText
	var active string
	if s.a11Y != nil {
		if s.a11Y.Label != "" {
			label = s.a11Y.Label
		}
		description = s.a11Y.Description
		value = a11yValueText(s.a11Y)
		valueNum = s.a11Y.ValueNum
		valueMin = s.a11Y.ValueMin
		valueMax = s.a11Y.ValueMax
		text, active = s.a11Y.Text, s.a11Y.Active
	}
	if label == "" {
		label = shapeA11yLabel(s)
	}
	// Named here and not by the scrollbar, which builds no accessInfo: a
	// bar is built every frame, and this walk runs only for a screen
	// reader.
	if label == "" && s.A11YRole == AccessRoleScrollBar {
		label = scrollbarA11yLabel(s.scrollbarOrientation)
	}

	state := s.A11YState
	if s.Disabled {
		state |= AccessStateDisabled
	}

	// The platform reads the bounds in window coordinates, so a node
	// under a transform reports the box of where it is drawn (#1019). A
	// node that is not drawn (a hidden back face) reports an empty box:
	// its layout box is where other content is drawn, and a screen
	// reader's hit test or focus ring must not land there.
	box := drawClip{X: s.X, Y: s.Y, Width: s.Width, Height: s.Height}
	if turned {
		var drawn bool
		if box, drawn = xfBoxToWindowOK(layout, box); !drawn {
			box = drawClip{}
		}
	}

	echo := s.focusOwner != "" && s.TC != nil && parentIdx >= 0 &&
		(*nodes)[parentIdx].ID == s.focusOwner
	if echo && s.TC.textIsPassword {
		(*nodes)[parentIdx].Password = true
	}

	*nodes = append(*nodes, A11yNode{
		ID:          s.idKey(),
		Focusable:   s.Focusable,
		Role:        s.A11YRole,
		State:       state,
		Label:       label,
		Value:       value,
		Description: description,
		X:           box.X,
		Y:           box.Y,
		W:           box.Width,
		H:           box.Height,
		ValueNum:    valueNum,
		ValueMin:    valueMin,
		ValueMax:    valueMax,
		ParentIdx:   parentIdx,
		Text:        text,
		Active:      active,
		Echo:        echo,
	})

	if focusID != "" && s.Focusable && s.idKey() == focusID {
		focusedIdx = nodeIdx
	}

	// Track live regions, keyed by identity rather than label:
	// labels collide across regions and vanish on unlabeled values,
	// and either case announced for the wrong region.
	if state.Has(AccessStateLive) {
		// A region with an ID and no value of its own says its name: that
		// is the text of a status line.
		news, named := value, value == "" && s.idKey() != ""
		if named {
			news = label
		}
		*live = append(*live, liveNode{
			key:   liveKeyFor(s.idKey(), label, nodeIdx),
			value: news,
			named: named,
		})
	}

	// Process children.
	childrenStart := len(*nodes)
	for i := range layout.Children {
		if fi := a11yCollectDepth(&layout.Children[i], nodeIdx, nodes, focusID, live, turned, depth+1); fi >= 0 {
			focusedIdx = fi
		}
	}
	childrenCount := len(*nodes) - childrenStart

	// Update node's children info.
	(*nodes)[nodeIdx].ChildrenStart = childrenStart
	(*nodes)[nodeIdx].ChildrenCount = childrenCount

	return focusedIdx
}

// a11ySkipped reports whether a shape has no node of its own: one without a
// role, and an icon that is a character of an icon font. That is a code point
// for private use, which a screen reader reads as its number or not at all.
func a11ySkipped(s *Shape) bool {
	if s.A11YRole != AccessRoleStaticText {
		return s.A11YRole == AccessRoleNone
	}
	label := shapeA11yLabel(s)
	if s.a11Y != nil && s.a11Y.Label != "" {
		label = s.a11Y.Label
	}
	if label == "" {
		return false
	}
	for _, r := range label {
		if !unicode.Is(unicode.Co, r) {
			return false
		}
	}
	return true
}

// a11yValueText formats AccessInfo numeric values as text.
func a11yValueText(info *accessInfo) string {
	if info.ValueNum == 0 && info.ValueMin == 0 && info.ValueMax == 0 {
		return ""
	}
	return strconv.FormatFloat(
		float64(info.ValueNum), 'g', -1, 32)
}

// shapeA11yLabel extracts an accessibility label from shape text.
func shapeA11yLabel(s *Shape) string {
	if s.TC != nil && s.TC.Text != "" {
		return s.TC.Text
	}
	return ""
}

// scrollbarA11yLabel names a scrollbar by its direction. A shape that
// only has the role, such as one an app builds, gets no name.
func scrollbarA11yLabel(o ScrollbarOrientation) string {
	switch o {
	case ScrollbarHorizontal:
		return CurrentLocale().StrHorizontalScrollbar
	case ScrollbarVertical:
		return CurrentLocale().StrVerticalScrollbar
	default:
		return ""
	}
}

// a11yActionCallback routes native accessibility actions to
// the layout node at the given index in the a11y node array.
//
// Main-thread only: it walks the live layout and runs app callbacks
// with no lock held. Platform entry points never call this directly —
// initA11y queues them through QueueCommand. Tests call it directly.
// Disabled refuses every action (see the single check below);
// layoutDisables stamps Disabled onto every descendant, so it also
// covers a disabled ancestor.
func a11yActionCallback(w *Window, action, index int) {
	if index < 0 || index >= len(w.a11y.nodes) {
		return
	}
	l := a11yFindLayout(&w.layout, index)
	if l == nil || l.Shape == nil || l.Shape.events == nil {
		return
	}
	ev := l.Shape.events
	// A disabled widget refuses every action; layoutDisables stamps
	// Disabled onto every descendant, so this also covers a
	// disabled ancestor. One check, not one per arm.
	if l.Shape.Disabled {
		return
	}
	ran := false
	switch action {
	case A11yActionPress:
		if ev.OnClick != nil {
			e := &Event{Type: EventMouseDown, a11yPress: true}
			playShapeSound(l, w)
			locked := w.mouseIsLocked()
			ev.OnClick(EventCtx{l, e, w})
			// This press holds no button, so no release follows it. A drag
			// the handler started (slider, splitter, dock tab, color area)
			// would keep the mouse lock and its pressed look until some
			// later, unrelated release. End it here, through its Cancel
			// hook, which clears that look. A physical button held on another
			// control stays held.
			if !locked {
				w.cancelMouseLock()
			}
			ran = true
		}
	case A11yActionIncrement:
		if ev.OnKeyDown != nil {
			e := &Event{Type: EventKeyDown, KeyCode: KeyUp}
			ev.OnKeyDown(EventCtx{l, e, w})
			ran = true
		}
	case A11yActionDecrement:
		if ev.OnKeyDown != nil {
			e := &Event{Type: EventKeyDown, KeyCode: KeyDown}
			ev.OnKeyDown(EventCtx{l, e, w})
			ran = true
		}
	case A11yActionConfirm:
		if ev.OnKeyDown != nil {
			e := &Event{Type: EventKeyDown, KeyCode: KeyEnter}
			ev.OnKeyDown(EventCtx{l, e, w})
			ran = true
		}
	case A11yActionCancel:
		if ev.OnKeyDown != nil {
			e := &Event{Type: EventKeyDown, KeyCode: KeyEscape}
			ev.OnKeyDown(EventCtx{l, e, w})
			ran = true
		}
	}
	// The handler ran from the command queue, which requests no refresh.
	// Ask for one as EventFn does for input, or the state the handler
	// changed waits for whatever frame comes next.
	if ran {
		w.markLayoutRefresh(refreshA11y)
	}
}

// a11yFindLayout walks the layout tree in the same order as
// a11yCollect and returns the layout at the given node index.
func a11yFindLayout(layout *Layout, target int) *Layout {
	counter := 0
	return a11yFindLayoutWalk(layout, target, &counter, 0)
}

func a11yFindLayoutWalk(layout *Layout, target int, counter *int, depth int) *Layout {
	if overMaxDepth(depth) {
		return nil
	}
	if layout.Shape == nil {
		return nil
	}
	// An inert subtree has no nodes; a11yCollect skips it the same way,
	// so the indices of the two walks agree.
	if layout.Shape.isInert() {
		return nil
	}
	// Skip shapes without a11y role but recurse children
	// (same logic as a11yCollect).
	if a11ySkipped(layout.Shape) {
		for i := range layout.Children {
			if found := a11yFindLayoutWalk(&layout.Children[i], target, counter, depth+1); found != nil {
				return found
			}
		}
		return nil
	}
	if *counter == target {
		return layout
	}
	*counter++
	for i := range layout.Children {
		if found := a11yFindLayoutWalk(&layout.Children[i], target, counter, depth+1); found != nil {
			return found
		}
	}
	return nil
}

// WindowCleanup releases resources. Called by the backend
// during window destruction.
func (w *Window) WindowCleanup() {
	w.cleanupOnce.Do(func() {
		w.destroyed.Store(true)
		w.detachPixelSurfaces()
		if w.cancelCtx != nil {
			w.cancelCtx()
		}
		w.stopAnimationLoop()
		w.ReleaseAllFileAccess()
		if w.nativePlatform != nil {
			w.nativePlatform.A11yDestroy()
			w.nativePlatform.SetSystemAppearanceCallback(nil)
		}
		w.cleanupKeepAwake()
		w.clearViewStateLocked()
		w.renderGuardWarned = 0
		unregisterWindow(w)
	})
}
