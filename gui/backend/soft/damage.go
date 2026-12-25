package soft

import (
	"hash/maphash"
	"image"
	"slices"
	"strings"

	"github.com/go-gui-org/go-gui/gui"
	"github.com/go-gui-org/go-gui/gui/backend/internal/gpu"
)

// Most frames of a window differ from the one before in little: the row under
// the pointer, a caret, a clock. A frameLog holds what a frame was drawn from,
// so that the next one is drawn only where it differs.

// drawn is one command of a frame. Two that are equal, but for the slices, paint
// the same pixels, unless fresh.
type drawn struct {
	kind  gui.RenderKind
	style gui.TextStyle
	text  string
	font  string
	nums  [22]float32
	color gui.Color
	flags [4]bool
	// sum is that of a layout's glyphs.
	sum uint64
	// clip is what was in force, and box, within it, holds all that it paints.
	clip, box image.Rectangle
	// fresh: it may paint something else though it is the same command, as that
	// is behind a pointer or in a file.
	fresh bool
	// tris and cols are where frameLog has the triangles and their colors.
	tris, cols [2]int
}

// same reports whether a and b are equal but for their triangles.
func (d drawn) same(o drawn) bool {
	d.box, d.tris, d.cols = o.box, o.tris, o.cols
	return d == o
}

type frameLog struct {
	cmds []drawn
	tris []float32
	cols []gui.Color
	// whole: a part of the frame is drawn on a layer, which knows nothing of
	// damage.
	whole bool
	bg    gui.Color
	// from is the first command that has to be drawn, but for the clips.
	from int
}

func (l *frameLog) trisOf(d *drawn) []float32   { return l.tris[d.tris[0]:d.tris[1]] }
func (l *frameLog) colsOf(d *drawn) []gui.Color { return l.cols[d.cols[0]:d.cols[1]] }

var layoutSeed = maphash.MakeSeed()

// record has l hold cmds, as r would draw them into a buffer of the given bounds.
func (l *frameLog) record(r *renderer, cmds []gui.RenderCmd, bg gui.Color, bounds image.Rectangle) {
	clear(l.cmds) // the texts
	l.cmds, l.tris, l.cols, l.whole, l.bg = l.cmds[:0], l.tris[:0], l.cols[:0], false, bg
	clip := bounds
	for i := range cmds {
		cmd := &cmds[i]
		d := drawn{kind: cmd.Kind, clip: clip}
		var box image.Rectangle
		s := r.scale
		x, y, w, h := cmd.X*s, cmd.Y*s, cmd.W*s, cmd.H*s
		switch cmd.Kind {
		case gui.RenderClip:
			if clip = bounds; w > 0 && h > 0 {
				clip = deviceRect(x, y, w, h).Intersect(bounds)
			}
			d.clip = clip
		case gui.RenderNone, gui.RenderCustomShader, gui.RenderFilterComposite, gui.RenderLayoutPlaced:
		case gui.RenderRect, gui.RenderStrokeRect:
			box = boxOf(gpu.SnapRect(cmd.X, cmd.Y, cmd.W, cmd.H, s))
		case gui.RenderCircle:
			rad := cmd.Radius * s
			box = boxOf(x-rad, y-rad, 2*rad, 2*rad)
		case gui.RenderLine:
			x1, y1, pad := cmd.OffsetX*s, cmd.OffsetY*s, max(cmd.Thickness*s, 1)
			box = boxOf(min(x, x1)-pad, min(y, y1)-pad, max(x, x1)-min(x, x1)+2*pad, max(y, y1)-min(y, y1)+2*pad)
		case gui.RenderShadow, gui.RenderBlur:
			pad := clampBlur(cmd.BlurRadius*s)*blurExpand + clampBlur(cmd.Spread*s)
			if cmd.Kind == gui.RenderShadow {
				x, y = x+cmd.OffsetX*s, y+cmd.OffsetY*s
			}
			box = boxOf(x-pad, y-pad, w+2*pad, h+2*pad)
		case gui.RenderText:
			box = l.text(&d, cmd, s, bounds)
		case gui.RenderLayout, gui.RenderRTF:
			box = l.layout(&d, cmd, s, bounds)
		case gui.RenderSvg:
			if n := len(cmd.Triangles); n > 0 && n <= maxSvgTriangleFloats {
				d.tris[0], d.cols[0] = len(l.tris), len(l.cols)
				l.tris, l.cols = append(l.tris, cmd.Triangles...), append(l.cols, cmd.VertexColors...)
				d.tris[1], d.cols[1] = len(l.tris), len(l.cols)
				box = r.trisBox(cmd)
			}
		case gui.RenderGradient, gui.RenderGradientBorder, gui.RenderImage:
			d.fresh, box = true, boxOf(x-1, y-1, w+2, h+2)
		case gui.RenderLayoutTransformed, gui.RenderTextPath:
			d.fresh, box = true, bounds
		default:
			l.whole = true
		}
		d.box = box.Intersect(clip)
		d.text, d.font, d.color = cmd.Text, cmd.FontName, cmd.Color
		d.flags = [4]bool{cmd.Fill, cmd.HasXform, cmd.HasVertexAlpha, cmd.VertexColorsFlat}
		d.nums = [22]float32{cmd.X, cmd.Y, cmd.W, cmd.H, cmd.Radius, cmd.Thickness, cmd.BlurRadius, cmd.Spread, cmd.Scale,
			cmd.OffsetX, cmd.OffsetY, cmd.FontSize, cmd.RotAngle, cmd.RotCX, cmd.RotCY, cmd.VertexAlphaScale,
			cmd.TransX, cmd.TransY, cmd.ScaleX, cmd.ScaleY, cmd.XformXY, cmd.XformYX}
		l.cmds = append(l.cmds, d)
	}
}

// boxOf is deviceRect for what may be no box at all.
func boxOf(x, y, w, h float32) image.Rectangle {
	if !validBox(x, y, w, h) {
		return image.Rectangle{}
	}
	return deviceRect(x, y, w, h)
}

// text is where cmd paints. Glyphs reach out of their line, by less than the size
// of the font; how far the text goes to the right is not asked.
func (l *frameLog) text(d *drawn, cmd *gui.RenderCmd, s float32, bounds image.Rectangle) image.Rectangle {
	size, line, x := cmd.FontSize, float32(0), cmd.X
	if st := cmd.TextStylePtr; st != nil {
		d.style = *st
		size, line = max(size, st.Size), max(st.CellHeight, st.LineSpacing)
		if st.Align != gui.TextAlignLeft {
			x = 0
		}
		d.fresh = st.AffineTransform != nil || st.Gradient != nil || st.Features != nil || st.RotationRadians != 0
	}
	if d.fresh = d.fresh || cmd.LayoutTransform != nil || cmd.TextGradient != nil; d.fresh {
		return bounds
	}
	y := cmd.Y - size
	h := 4.5*size + line
	if cmd.W > 0 || strings.ContainsAny(cmd.Text, "\n\r\v\f\u0085\u2028\u2029") {
		h = max(h, float32(bounds.Max.Y)/s-y)
	}
	x -= size
	return boxOf(x*s, y*s, float32(bounds.Max.X)-x*s, h*s)
}

// layout is where cmd paints.
func (l *frameLog) layout(d *drawn, cmd *gui.RenderCmd, s float32, bounds image.Rectangle) image.Rectangle {
	lay := cmd.LayoutPtr
	if lay == nil {
		return image.Rectangle{}
	}
	d.fresh = cmd.TextGradient != nil
	var h maphash.Hash
	h.SetSeed(layoutSeed)
	x0, y0, x1, y1, pad := 0.0, 0.0, float64(max(lay.Width, lay.VisualWidth)), float64(max(lay.Height, lay.VisualHeight)), 0.0
	for i := range lay.Items {
		it := &lay.Items[i]
		maphash.WriteComparable(&h, *it)
		x0, x1 = min(x0, it.X), max(x1, it.X+it.Width)
		y0, y1 = min(y0, it.Y-it.Ascent), max(y1, it.Y+it.Descent)
		pad = max(pad, it.Ascent+it.Descent)
	}
	for i := range lay.Glyphs {
		maphash.WriteComparable(&h, lay.Glyphs[i])
	}
	d.sum = h.Sum64()
	k := float64(s)
	return boxOf(cmd.X*s+float32((x0-pad)*k), cmd.Y*s+float32((y0-pad)*k), float32((x1-x0+2*pad)*k), float32((y1-y0+2*pad)*k))
}

// trisBox is where a RenderSvg paints.
func (r *renderer) trisBox(cmd *gui.RenderCmd) image.Rectangle {
	x0, y0, x1, y1 := vertsBounds(r.svgVertices(cmd, len(cmd.Triangles)/2))
	return boxOf(x0-1, y0-1, x1-x0+2, y1-y0+2)
}

// changed is where a frame of cmds, which l holds, differs from that of before, in
// a buffer of the given bounds.
func (l *frameLog) changed(r *renderer, before *frameLog, cmds []gui.RenderCmd, bounds image.Rectangle) image.Rectangle {
	if l.bg != before.bg || l.whole || before.whole {
		return bounds
	}
	a, b := before.cmds, l.cmds
	var damage image.Rectangle
	differ := func(i, j int) bool {
		x, y := &a[i], &b[j]
		if !x.same(*y) {
			return true
		}
		if x.fresh {
			damage = damage.Union(x.box)
		}
		return false
	}
	from := 0
	for from < min(len(a), len(b)) && !differ(from, from) {
		damage = damage.Union(l.trisChanged(r, before, &a[from], &b[from], &cmds[from]))
		from++
	}
	toA, toB := len(a), len(b)
	if len(a) == len(b) {
		// As many: each is compared with the one in its place.
		for i := from; i < len(a); i++ {
			if differ(i, i) {
				damage = damage.Union(a[i].box).Union(b[i].box)
			} else {
				damage = damage.Union(l.trisChanged(r, before, &a[i], &b[i], &cmds[i]))
			}
		}
		from = len(a)
	} else {
		for toA > from && toB > from && !differ(toA-1, toB-1) {
			toA, toB = toA-1, toB-1
			damage = damage.Union(l.trisChanged(r, before, &a[toA], &b[toB], &cmds[toB]))
		}
	}
	for i := from; i < toA; i++ {
		damage = damage.Union(a[i].box)
	}
	for i := from; i < toB; i++ {
		damage = damage.Union(b[i].box)
	}
	return damage.Intersect(bounds)
}

// uncover has l forget what cannot be seen within damage: all before the last
// panel that covers it. It reports whether there is one.
func (l *frameLog) uncover(damage image.Rectangle) bool {
	for i := len(l.cmds) - 1; i >= 0; i-- {
		d := &l.cmds[i]
		if d.kind == gui.RenderRect && d.flags[0] && d.color.A == 255 && !(d.nums[4] > 0) && damage.In(d.box) {
			l.from = i
			return true
		}
	}
	l.from = 0
	return false
}

// trisChanged is where the triangles of two commands that are otherwise the same
// differ. All the shapes of a canvas can be in one command, and one of them more
// in the next frame.
func (l *frameLog) trisChanged(r *renderer, before *frameLog, a, b *drawn, cmd *gui.RenderCmd) image.Rectangle {
	ta, tb, ca, cb := before.trisOf(a), l.trisOf(b), before.colsOf(a), l.colsOf(b)
	if slices.Equal(ta, tb) && slices.Equal(ca, cb) {
		return image.Rectangle{}
	}
	colored := len(cb) > 0
	if len(ta)%6 != 0 || len(tb)%6 != 0 || colored != (len(ca) > 0) || colored && (len(ca) != len(ta)/2 || len(cb) != len(tb)/2) {
		return a.box.Union(b.box)
	}
	na, nb := len(ta)/6, len(tb)/6
	equal := func(i, j int) bool {
		return slices.Equal(ta[i*6:i*6+6], tb[j*6:j*6+6]) && (!colored || slices.Equal(ca[i*3:i*3+3], cb[j*3:j*3+3]))
	}
	part := *cmd
	part.VertexColors = nil
	var damage image.Rectangle
	add := func(tris []float32) {
		if part.Triangles = tris; len(tris) > 0 {
			damage = damage.Union(r.trisBox(&part))
		}
	}
	if na == nb {
		for from := 0; from < nb; from++ {
			to := from
			for to < nb && !equal(to, to) {
				to++
			}
			add(ta[from*6 : to*6])
			add(tb[from*6 : to*6])
			from = to
		}
		return damage.Intersect(b.clip)
	}
	from := 0
	for from < min(na, nb) && equal(from, from) {
		from++
	}
	for na > from && nb > from && equal(na-1, nb-1) {
		na, nb = na-1, nb-1
	}
	add(ta[from*6 : na*6])
	add(tb[from*6 : nb*6])
	return damage.Intersect(b.clip)
}
