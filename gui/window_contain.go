package gui

// Panicked is a panic of what a window runs, which WindowCfg.OnPanic gets.
type Panicked struct {
	During PanicDuring
	Event  *Event // of DuringEvent
	Value  any
}

// PanicDuring says what of the window it was.
type PanicDuring int

const (
	// DuringEvent: the event has no further effect.
	DuringEvent PanicDuring = iota
	// DuringCommand: a function that was queued, or put off to the end of a
	// frame. The others run.
	DuringCommand
	// DuringFrame: its view, layout or drawing. The window has no layout until
	// the next frame, which is asked for, and shows the picture it had.
	DuringFrame
	// DuringA11y: a screen reader keeps the tree it had, or has no answer. This
	// can be on another goroutine.
	DuringA11y
)

// ContainPanic, deferred, ends a panic that OnPanic is there for.
func (w *Window) ContainPanic(during PanicDuring, e *Event) {
	if w.Config.OnPanic == nil {
		return
	}
	if r := recover(); r != nil {
		w.panicked(during, e, r)
	}
}

// containEvent is that for an event, whose place those that handle it make one in
// their own shape.
func (w *Window) containEvent(e *Event, x, y float32) {
	if w.Config.OnPanic == nil {
		return
	}
	if r := recover(); r != nil {
		e.MouseX, e.MouseY = x, y
		w.panicked(DuringEvent, e, r)
	}
}

func (w *Window) panicked(during PanicDuring, e *Event, r any) {
	switch during {
	case DuringEvent:
		e.IsHandled = true
		// Else each move of the mouse would come to the same end.
		w.viewState.mouseLock = MouseLockCfg{}
	case DuringFrame:
		// They are of memory that the frame began to use anew.
		w.layout = composeLayout(nil, w)
		w.renderers = w.renderers[:0]
		w.caretCmd = caretCmdState{}
		w.frameFailed = true
	}
	w.Config.OnPanic(w, Panicked{During: during, Event: e, Value: r})
	if during != DuringA11y { // the tree is made anew with the next frame that has something new
		w.InvalidateLayout()
	}
}

func (w *Window) runCommand(cmd *queuedCommand) {
	defer w.ContainPanic(DuringCommand, nil)
	switch cmd.kind {
	case queuedCommandWindowFn:
		if cmd.windowFn != nil {
			cmd.windowFn(w)
		}
	case queuedCommandValueFn:
		if cmd.valueFn != nil {
			cmd.valueFn(cmd.value, w)
		}
	case queuedCommandAnimateFn:
		if cmd.animateFn != nil {
			cmd.animateFn(cmd.animate, w)
		}
	}
}

func (w *Window) runDeferred(fn func(*Window)) {
	defer w.ContainPanic(DuringCommand, nil)
	fn(w)
}
