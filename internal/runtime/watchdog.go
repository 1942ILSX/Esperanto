package runtime

import (
	"sync"
	"time"
)

type uiWatchdog struct {
	mu               sync.Mutex
	startedAt        time.Time
	hadSession       bool
	activeSessions   int
	lastHeartbeat    time.Time
	zeroSince        time.Time
	startupGrace     time.Duration
	heartbeatTimeout time.Duration
	reconnectGrace   time.Duration
}

func (w *uiWatchdog) onSessionChange(count int) {
	now := time.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.activeSessions = count
	if count > 0 {
		w.hadSession = true
		w.zeroSince = time.Time{}
		if w.lastHeartbeat.IsZero() {
			w.lastHeartbeat = now
		}
		return
	}
	if w.hadSession && w.zeroSince.IsZero() {
		w.zeroSince = now
	}
}

func (w *uiWatchdog) onHeartbeat(count int) {
	now := time.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastHeartbeat = now
	w.activeSessions = count
	if count > 0 {
		w.hadSession = true
		w.zeroSince = time.Time{}
		return
	}
	if w.hadSession && w.zeroSince.IsZero() {
		w.zeroSince = now
	}
}

func (w *uiWatchdog) shouldExit(now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.hadSession {
		return now.Sub(w.startedAt) >= w.startupGrace
	}
	if w.activeSessions == 0 {
		return !w.zeroSince.IsZero() && now.Sub(w.zeroSince) >= w.reconnectGrace
	}
	return !w.lastHeartbeat.IsZero() && now.Sub(w.lastHeartbeat) >= w.heartbeatTimeout
}
