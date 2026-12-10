//go:build windows

package main

import "time"

// Count completed transfers of all highlights. Track whole one-second
// windows as well as individual frame intervals, including stalls.
type frameCadence struct {
	first, last                   time.Time
	frames, over50, inSec, minSec int
	maxGap                        time.Duration
}

func (s *frameCadence) count(now time.Time) {
	if s.first.IsZero() {
		s.first, s.last, s.inSec, s.minSec = now, now, 1, glowFPS+1
		return
	}
	gap := now.Sub(s.last)
	s.maxGap = max(s.maxGap, gap)
	if gap > 50*time.Millisecond {
		s.over50++
	}
	sec := now.Sub(s.first) / time.Second
	prev := s.last.Sub(s.first) / time.Second
	if sec > prev {
		s.minSec = min(s.minSec, s.inSec)
		if sec-prev > 1 {
			s.minSec = 0
		}
		s.inSec = 0
	}
	s.inSec++
	s.frames++
	s.last = now
}
