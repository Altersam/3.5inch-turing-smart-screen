//go:build windows

package main

import (
	"fmt"
	"sync"
	"time"
)

// Repeated identical lines (a missing screen, a provider that is not signed in)
// are written once and then suppressed; a summary is added when the message
// changes or after the quiet period expires. This keeps the log small and
// readable instead of filling it with the same line every minute.
const logQuietPeriod = 10 * time.Minute

type logState struct {
	msg        string
	suppressed int
	last       time.Time
}

var (
	logMu     sync.Mutex
	logStates = map[string]logState{}
)

func logf(key, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	logMessage(key, msg, msg)
}

func logMessage(key, signature, msg string) {
	if appLog == nil {
		return
	}
	now := time.Now()
	logMu.Lock()
	st := logStates[key]
	if st.msg == signature && now.Sub(st.last) < logQuietPeriod {
		st.suppressed++
		logStates[key] = st
		logMu.Unlock()
		return
	}
	if st.suppressed > 0 {
		msg = fmt.Sprintf("%s (previous message repeated %d times)", msg, st.suppressed)
	}
	logStates[key] = logState{msg: signature, last: now}
	logMu.Unlock()
	appLog.Print(msg)
}
