//go:build windows

package main

import (
	"bytes"
	"errors"
	"image"
	"image/draw"
	"io"
	"log"
	"testing"
	"time"
)

type testDisplay struct {
	calls    []string
	probeErr error
}

func TestFrameCadenceCountsStalls(t *testing.T) {
	var s frameCadence
	start := time.Unix(100, 0)
	for i := 0; i <= 50; i++ {
		s.count(start.Add(time.Duration(i) * 40 * time.Millisecond))
	}
	if s.frames != 50 || s.minSec != 25 || s.over50 != 0 || s.maxGap != 40*time.Millisecond {
		t.Fatal("incorrect steady cadence", s)
	}
	s.count(start.Add(4500 * time.Millisecond))
	if s.minSec != 0 || s.over50 != 1 || s.maxGap != 2500*time.Millisecond {
		t.Fatal("stall disappeared from cadence report", s)
	}
}

type glowTestDisplay struct {
	testDisplay
	screen *image.RGBA
	patch  func(*image.RGBA, []image.Rectangle) error
}

func (p *glowTestDisplay) frame(img *image.RGBA) error {
	p.screen = image.NewRGBA(img.Bounds())
	copy(p.screen.Pix, img.Pix)
	return nil
}

func (p *glowTestDisplay) updateRects(img *image.RGBA, rects []image.Rectangle) error {
	for _, r := range rects {
		draw.Draw(p.screen, r, img, r.Min, draw.Src)
	}
	return p.patch(img, rects)
}

func TestBusyMetricsAndTrayToggleKeepScreenInSync(t *testing.T) {
	if err := loadGraphics(); err != nil {
		t.Fatal(err)
	}
	previousLog, previousStats, previousGlow := appLog, readStats(), glowEnabled.Load()
	t.Cleanup(func() {
		appLog = previousLog
		writeStats(func(s *stats) { *s = previousStats })
		glowEnabled.Store(previousGlow)
	})
	appLog = log.New(io.Discard, "", 0)
	writeStats(func(s *stats) { *s = stats{} })
	glowEnabled.Store(true)
	ticks := make(chan time.Time, 1)
	ticks <- time.Now()
	refresh := make(chan time.Time, 1)
	p := &glowTestDisplay{}
	done := errors.New("finished simulation")
	glows, nextRow := 0, 0
	metricsShown, disabled := false, false
	p.patch = func(img *image.RGBA, rects []image.Rectangle) error {
		switch len(rects) {
		case len(glowFrame{}):
			glows++
			if glows == 1 {
				writeStats(func(s *stats) { s.CPU = 42 })
			}
			if glows > 220 {
				t.Fatal("updates did not finish in time")
			}
			if disabled {
				if !bytes.Equal(img.Pix, p.screen.Pix) {
					t.Fatal("disabling left unsent glow pixels")
				}
				s := readStats()
				s.When = time.Now()
				if !bytes.Equal(p.screen.Pix, renderStats(s).Pix) {
					t.Fatal("disabling left a glow trail")
				}
				glowEnabled.Store(true)
				disabled = false
			} else if metricsShown && nextRow == dispH {
				return done
			}
		case 1:
			r := rects[0]
			if 2*r.Dx()*r.Dy() > 1920 {
				t.Fatalf("oversized dashboard transfer %v", r)
			}
			if !bytes.Equal(img.Pix, p.screen.Pix) {
				t.Fatal("partial writes left stale pixels")
			}
			if r.Dx() == dispW {
				if r.Min.Y != nextRow || r.Dy() != 2 {
					t.Fatalf("refresh skipped row %d: %v", nextRow, r)
				}
				nextRow = r.Max.Y
				if nextRow == dispH {
					glowEnabled.Store(false)
					disabled = true
				}
			} else if !metricsShown {
				s := readStats()
				s.When = time.Now()
				if bytes.Equal(p.screen.Pix, render(s, glows).Pix) {
					metricsShown = true
					refresh <- time.Now()
				}
				if glows > 20 {
					t.Fatal("CPU value was starved")
				}
			}
		default:
			t.Fatal("unexpected transfer", rects)
		}
		select {
		case ticks <- time.Now():
		default:
		}
		return nil
	}
	d := displayEndpoint{"COM5", "test screen", 1}
	if err := streamDisplay(p, d, nil, ticks, nil, refresh); !errors.Is(err, done) {
		t.Fatal(err)
	}
}

func (p *testDisplay) initScreen() error       { p.calls = append(p.calls, "init"); return nil }
func (p *testDisplay) frame(*image.RGBA) error { p.calls = append(p.calls, "frame"); return nil }
func (p *testDisplay) probe(*image.RGBA, bool) error {
	p.calls = append(p.calls, "probe")
	return p.probeErr
}
func (p *testDisplay) updateRects(*image.RGBA, []image.Rectangle) error {
	panic("unexpected partial frame")
}

func TestDisplayReconnectStartsWithFullFrame(t *testing.T) {
	if err := loadGraphics(); err != nil {
		t.Fatal(err)
	}
	prev := appLog
	appLog = log.New(io.Discard, "", 0)
	defer func() { appLog = prev }()
	first := displayEndpoint{"COM5", "screen", 10}
	for _, next := range []displayEndpoint{{}, {"COM8", "screen", 11}, {"COM5", "screen", 11}} {
		p := &testDisplay{}
		poll := make(chan time.Time, 1)
		poll <- time.Now()
		if err := streamDisplay(p, first, func() displayEndpoint { return next }, nil, poll, nil); !errors.Is(err, errDisplayChanged) {
			t.Fatal(next, err)
		}
		if len(p.calls) != 2 || p.calls[0] != "init" || p.calls[1] != "frame" {
			t.Fatal(p.calls)
		}
		if next.port != "" {
			poll <- time.Now()
			p.probeErr = errors.New("no reply")
			if err := streamDisplay(p, next, func() displayEndpoint { return next }, nil, poll, nil); !errors.Is(err, p.probeErr) {
				t.Fatal(err)
			}
			if len(p.calls) != 5 || p.calls[2] != "init" || p.calls[3] != "frame" || p.calls[4] != "probe" {
				t.Fatal(p.calls)
			}
		}
	}
}
