//go:build windows

package main

import (
	"sync"
	"time"
)

// Keep one worker per source. After a long disconnect an overdue sample runs
// as soon as the first frame succeeds, without starting duplicate processes.
type displayActivity struct {
	mu     sync.Mutex
	ready  chan struct{}
	online bool
}

var displayOnline = displayActivity{ready: make(chan struct{})}

func (a *displayActivity) set(online bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.online == online {
		return
	}
	a.online = online
	if online {
		close(a.ready)
	} else {
		a.ready = make(chan struct{})
	}
}

func (a *displayActivity) sample(interval time.Duration, update func()) {
	for {
		a.mu.Lock()
		ready := a.ready
		a.mu.Unlock()
		select {
		case <-stopCh:
			return
		case <-ready:
		}
		update()
		if waitSerial(interval) != nil {
			return
		}
	}
}
