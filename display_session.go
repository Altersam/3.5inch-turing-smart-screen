//go:build windows

package main

import (
	"errors"
	"fmt"
	"image"
	"image/draw"
	"syscall"
	"time"
)

const displayPoll = 15 * time.Second

var (
	reconnectDisplay  = make(chan struct{}, 1)
	errDisplayChanged = errors.New("USB connection changed")
	errUserRefresh    = errors.New("refresh requested from tray")
	errDisplayStop    = errors.New("display stopping")
)

type displayLink interface {
	initScreen() error
	frame(*image.RGBA) error
	probe(*image.RGBA, bool) error
	updateRects(*image.RGBA, []image.Rectangle) error
}

func (p *port) probe(img *image.RGBA, idle bool) error {
	if p.helloSupported {
		ack, err := p.hello()
		if err == nil && !ack {
			return errors.New("display stopped answering HELLO")
		}
		return err
	}
	if idle {
		if p.turzx35 {
			return p.write(cmd(0, 0, 0, 0, 255))
		}
		return p.region(img, 0, 0, 2, 2)
	}
	return nil
}

func waitForRetry() bool {
	timer := time.NewTimer(displayPoll)
	defer timer.Stop()
	select {
	case <-stopCh:
		return false
	case <-timer.C:
	case <-reconnectDisplay:
	}
	return true
}

func serialLoop() {
	var previous displayEndpoint
	var recoveryAt time.Time
	failures := 0
	waiting := false
	for {
		select {
		case <-stopCh:
			return
		default:
		}
		d := findDisplay()
		if d != previous {
			failures = 0
			previous = d
		}
		if d.port == "" {
			if !waiting {
				appLog.Print("USB display absent; waiting for Windows to enumerate a COM port")
				waiting = true
			}
			if !waitForRetry() {
				return
			}
			continue
		}
		waiting = false
		sentFrame, err := serveDisplay(d)
		if errors.Is(err, errDisplayStop) {
			return
		}
		if errors.Is(err, errDisplayChanged) || errors.Is(err, errUserRefresh) {
			appLog.Printf("%s: %v", d.port, err)
			failures = 0
			continue
		}
		cause := err
		for errors.Unwrap(cause) != nil {
			cause = errors.Unwrap(cause)
		}
		logMessage("com-error", d.port+cause.Error(), fmt.Sprintf("%s: %v", d.port, err))
		if sentFrame {
			failures = 0
		}
		if errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, syscall.Errno(32)) {
			failures = 0 // Another application owns the port.
		} else {
			failures++
		}
		if failures >= 2 && d.instance != "" && time.Since(recoveryAt) >= 5*time.Minute && findDisplay() == d {
			recoveryAt = time.Now()
			if err := restartDisplayDevice(d.port); err != nil {
				logf("com-recovery", "USB recovery: %v", err)
			} else {
				appLog.Printf("%s: requested USB device restart", d.port)
			}
		}
		if !waitForRetry() {
			return
		}
	}
}

func serveDisplay(d displayEndpoint) (bool, error) {
	p, err := openPort(d)
	if err != nil {
		return false, err
	}
	defer p.close()
	tick := time.NewTicker(time.Second / glowFPS)
	defer tick.Stop()
	watch := time.NewTicker(displayPoll)
	defer watch.Stop()
	refresh := time.NewTicker(5 * time.Minute)
	defer refresh.Stop()
	err = streamDisplay(p, d, findDisplay, tick.C, watch.C, refresh.C)
	return p.sentFrame, err
}

func streamDisplay(p displayLink, d displayEndpoint, lookup func() displayEndpoint, tick, watch, refresh <-chan time.Time) error {
	if err := p.initScreen(); err != nil {
		return fmt.Errorf("init: %w", err)
	}
	shown := readStats()
	shown.When = time.Now()
	phase := nextGlowPhase(glowOff, glowEnabled.Load())
	clean := renderStats(shown)
	lastImg := image.NewRGBA(clean.Bounds())
	copy(lastImg.Pix, clean.Pix)
	glowAt(phase).paint(lastImg)
	if err := p.frame(lastImg); err != nil {
		return fmt.Errorf("initial frame: %w", err)
	}
	appLog.Printf("%s connected; full frame sent", d.port)
	displayOnline.set(true)
	defer displayOnline.set(false)
	lastWrite := time.Now()
	var cadence frameCadence
	reportAfter := 30 * time.Second
	var pending []image.Rectangle
	refreshY := dispH
	refreshTurn := false
	fastN, fastStart, slowStart := 0, 0, 0
	for {
		select {
		case <-stopCh:
			return errDisplayStop
		case <-reconnectDisplay:
			return errUserRefresh
		case <-watch:
			if lookup() != d {
				return errDisplayChanged
			}
			if err := p.probe(lastImg, time.Since(lastWrite) >= displayPoll); err != nil {
				return fmt.Errorf("probe: %w", err)
			}
			continue
		case <-refresh:
			// Sweep the active dashboard over several ticks while the glows
			// keep moving. Initial connection still sends one complete frame.
			refreshY = 0
			continue
		case <-tick:
		}
		now := readStats()
		now.When = time.Now()
		k := ""
		if len(pending) == 0 {
			k = pickKey(shown, now, fastN, fastStart, slowStart)
		}
		nextPhase := nextGlowPhase(phase, glowEnabled.Load())
		if k == "" && phase == nextPhase && len(pending) == 0 && refreshY == dispH {
			continue
		}
		nextShown := shown
		if k != "" {
			applyKey(&nextShown, now, k)
			nextClean := renderStats(nextShown)
			pending = changedRects(clean, nextClean)
			clean = nextClean
		}
		var extra image.Rectangle
		isRefresh := refreshY < dispH && (len(pending) == 0 || refreshTurn)
		if isRefresh {
			extra = image.Rect(0, refreshY, dispW, refreshY+2)
			refreshTurn = false
		} else if len(pending) > 0 {
			extra, pending = takeMetricPatch(pending)
			draw.Draw(lastImg, extra, clean, extra.Min, draw.Src)
			refreshTurn = true
		}

		// Send the highlights together at the start of the tick. Use the
		// remaining time for one bounded metric or maintenance transfer.
		var rects []image.Rectangle
		previous, next := glowAt(phase), glowAt(nextPhase)
		for card, pose := range next {
			patch := previous[card].bounds.Union(pose.bounds)
			if !patch.Empty() {
				draw.Draw(lastImg, patch, clean, patch.Min, draw.Src)
				rects = append(rects, patch)
			}
		}
		next.paint(lastImg)
		if len(rects) > 0 {
			if e := p.updateRects(lastImg, rects); e != nil {
				return fmt.Errorf("glow update: %w", e)
			}
			lastWrite = time.Now()
		}
		phase = nextPhase
		if phase != glowOff {
			cadence.count(lastWrite)
			if elapsed := lastWrite.Sub(cadence.first); elapsed >= reportAfter {
				appLog.Printf("%s animation over %.1fs: %.2f fps, min %d frames/1s, gaps >50ms %d/%d, max %.1fms", d.port, elapsed.Seconds(), float64(cadence.frames)/elapsed.Seconds(), cadence.minSec, cadence.over50, cadence.frames, float64(cadence.maxGap)/float64(time.Millisecond))
				cadence = frameCadence{}
				cadence.count(lastWrite)
				reportAfter = 5 * time.Minute
			}
		} else {
			cadence = frameCadence{}
		}
		if !extra.Empty() {
			if err := p.updateRects(lastImg, []image.Rectangle{extra}); err != nil {
				return fmt.Errorf("dashboard update %v: %w", extra, err)
			}
			lastWrite = time.Now()
			if isRefresh {
				refreshY = extra.Max.Y
				if refreshY == dispH {
					appLog.Printf("%s periodic full frame sent in strips", d.port)
				}
			}
		}
		if k == "" {
			continue
		}
		if k == "cpu" || k == "gpu" || k == "ram" {
			fastN++
			fastStart = nextKeyIndex(fastKeys, k)
		} else {
			fastN = 0
			slowStart = nextKeyIndex(slowKeys, k)
		}
		shown = nextShown
	}
}

// Send at most 1920 RGB565 bytes per tick for metrics (two full-width rows).
func takeMetricPatch(pending []image.Rectangle) (image.Rectangle, []image.Rectangle) {
	r := pending[0]
	rows := (dispW * 2 / r.Dx()) &^ 1
	if r.Dy() <= rows {
		return r, pending[1:]
	}
	r.Max.Y = r.Min.Y + rows
	pending[0].Min.Y = r.Max.Y
	return r, pending
}
