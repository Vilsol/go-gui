package gui

// CPURenderer is why the backend draws a window on the CPU and not with the GPU.
type CPURenderer struct {
	// Asked: GOGUI_RENDERER=soft.
	Asked bool
	// Driver is the GL driver that was found, which draws on the CPU itself.
	Driver string
	// Err is why there is no GL at all.
	Err error
}

// CPURenderer is nil while w is drawn with the GPU, or not on a screen. It is known
// when OnInit runs. So far only the Linux backend says it.
func (w *Window) CPURenderer() *CPURenderer { return w.cpuRenderer.Load() }

// SetWindowCPURenderer is for backends.
func SetWindowCPURenderer(w *Window, why CPURenderer) { w.cpuRenderer.Store(&why) }
