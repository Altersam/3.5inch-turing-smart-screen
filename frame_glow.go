//go:build windows

package main

import (
	"image"
	"image/color"
)

const (
	glowOff    = -1
	glowTail   = 16
	glowRadius = 2
	glowFPS    = 25
)

// Each pose references one continuous section of a card's circular outline.
type glowPose struct {
	points []image.Point
	tint   color.RGBA
	bounds image.Rectangle
}

const glowCards = 7

type glowFrame [2 * glowCards]glowPose

var glowFrames = makeGlowFrames()

func makeGlowFrames() []glowFrame {
	cards := [glowCards]struct {
		left, top, right, bottom int // inclusive centres of the existing border lines
		tint                     color.RGBA
	}{
		{21, 108, 163, 212, rgb(208, 84, 255)},
		{169, 109, 309, 212, rgb(47, 215, 255)},
		{314, 109, 463, 217, rgb(255, 67, 211)},
		{20, 217, 172, 269, rgb(255, 180, 51)},
		{178, 217, 336, 269, rgb(255, 205, 79)},
		{103, 8, 377, 49, rgb(248, 79, 245)},
		{103, 55, 377, 102, rgb(44, 223, 255)},
	}
	frames := make([]glowFrame, 12*glowFPS) // one lap in twelve seconds
	for card, c := range cards {
		const bevel = 5
		corners := [...]image.Point{
			{c.left + bevel, c.top}, {c.right - bevel, c.top},
			{c.right, c.top + bevel}, {c.right, c.bottom - bevel},
			{c.right - bevel, c.bottom}, {c.left + bevel, c.bottom},
			{c.left, c.bottom - bevel}, {c.left, c.top + bevel},
		}
		var path []image.Point
		for i, start := range corners {
			end := corners[(i+1)%len(corners)]
			d := end.Sub(start)
			step := image.Pt(max(-1, min(1, d.X)), max(-1, min(1, d.Y)))
			for pt := start; pt != end; pt = pt.Add(step) {
				path = append(path, pt)
			}
		}
		length := len(path)
		path = append(path, path[:glowTail-1]...) // contiguous slices across the seam
		for phase := range frames {
			start := phase * length / len(frames)
			points := path[start : start+glowTail]
			var bounds image.Rectangle
			for _, p := range points {
				bounds = bounds.Union(image.Rect(p.X-glowRadius, p.Y-glowRadius, p.X+glowRadius+1, p.Y+glowRadius+1))
			}
			// The panel accepts even-aligned RGB565 rectangles.
			bounds.Min.X &^= 1
			bounds.Min.Y &^= 1
			bounds.Max.X = (bounds.Max.X + 1) &^ 1
			bounds.Max.Y = (bounds.Max.Y + 1) &^ 1
			// Start each card at a different point. Keep its two highlights
			// exactly half a lap apart throughout the loop.
			first := (phase + card*len(frames)/(2*glowCards)) % len(frames)
			opposite := (first + len(frames)/2) % len(frames)
			pose := glowPose{points, c.tint, bounds}
			frames[first][card] = pose
			frames[opposite][card+glowCards] = pose
		}
	}
	return frames
}

func glowAt(phase int) glowFrame {
	if phase == glowOff {
		return glowFrame{}
	}
	return glowFrames[phase]
}

func (f glowFrame) paint(im *image.RGBA) {
	for _, pose := range f {
		pose.paint(im)
	}
}

func nextGlowPhase(phase int, enabled bool) int {
	if !enabled {
		return glowOff
	}
	return (phase + 1) % len(glowFrames)
}

func glowEnergy(age int) int {
	const taper = glowTail - 8
	return 255 * min(glowTail-age, taper) / taper * min(age+1, 3) / 3
}

// Screen blending adds coloured light even where the artwork is already bright.
func lightDot(im *image.RGBA, x, y int, tint color.RGBA, strength int) {
	c := im.RGBAAt(x, y)
	const scale = 255 * 255
	c.R += uint8(((255-int(c.R))*int(tint.R)*strength + scale/2) / scale)
	c.G += uint8(((255-int(c.G))*int(tint.G)*strength + scale/2) / scale)
	c.B += uint8(((255-int(c.B))*int(tint.B)*strength + scale/2) / scale)
	im.SetRGBA(x, y, c)
}

func (g glowPose) paint(im *image.RGBA) {
	for i, pt := range g.points {
		energy := glowEnergy(glowTail - 1 - i)
		for dy := -glowRadius; dy <= glowRadius; dy++ {
			for dx := -glowRadius; dx <= glowRadius; dx++ {
				const peak = glowRadius*glowRadius + 1
				falloff := peak - dx*dx - dy*dy
				if falloff > 0 {
					lightDot(im, pt.X+dx, pt.Y+dy, g.tint, energy*falloff/(peak*2))
				}
			}
		}
	}

	white := rgb(255, 255, 255)
	for i, pt := range g.points {
		energy := glowEnergy(glowTail - 1 - i)
		shoulder := uint8(energy * energy / (255 * 2))
		blendDot(im, pt.X-1, pt.Y, white, shoulder)
		blendDot(im, pt.X+1, pt.Y, white, shoulder)
		blendDot(im, pt.X, pt.Y-1, white, shoulder)
		blendDot(im, pt.X, pt.Y+1, white, shoulder)
		blendDot(im, pt.X, pt.Y, white, uint8(energy))
	}
}
