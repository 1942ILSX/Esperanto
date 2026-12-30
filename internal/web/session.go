package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/1942ILSX/Esperanto/core"
)

const (
	codeTTL           = 5 * time.Minute
	sessionTTL        = 8 * time.Hour
	maxSessions       = 128
	maxFailedLogins   = 15
	failedLoginWindow = 60 * time.Second
	maxTrackedSources = 256
)

// sessionCapabilities is an allowlist. In particular the browser never
// receives the host config, its bearer credentials, or file paths.
type sessionCapabilities struct {
	Plugins      bool  `json:"plugins,omitempty"`
	HeartbeatMS  int64 `json:"heartbeat_ms"`
	CanQuit      bool  `json:"can_quit"`
	CompactReads bool  `json:"compact_reads"`
	ThreadPages  bool  `json:"thread_pages"`
	ReviewQueues bool  `json:"review_queues"`
	History      bool  `json:"history"`
	FoldByTrack  bool  `json:"fold_by_track"`
}

type browserSession struct {
	Capabilities sessionCapabilities `json:"capabilities"`
	Project      core.Project        `json:"project"`
	Token        string              `json:"session_token"`
	Ephemeral    bool                `json:"ephemeral"`
}

type grant struct {
	origin  string
	expires time.Time
}

type loginResult struct {
	key        string
	active     int
	changed    bool
	throttled  bool
	retryAfter int
	err        *core.Error
}

// sessions holds only short-lived grants for this project and process.
// A tab sends its token explicitly because cookies cross loopback ports.
type sessions struct {
	mu           sync.Mutex
	active       map[string]grant
	failedLogins map[string][]time.Time
	hasCode      bool
	codeDigest   [sha256.Size]byte
	codeExpires  time.Time
	now          func() time.Time
}

func (s *sessions) init(code string) {
	s.active = make(map[string]grant)
	s.failedLogins = make(map[string][]time.Time)
	s.hasCode = code != ""
	if s.hasCode {
		s.codeDigest = sha256.Sum256([]byte(code))
	} else {
		s.codeDigest = [sha256.Size]byte{}
	}
	s.now = time.Now
	s.codeExpires = s.now().Add(codeTTL)
}

func (s *sessions) timeNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *sessions) pruneLocked(now time.Time) (int, bool) {
	pruned := false
	for key, g := range s.active {
		if !now.Before(g.expires) {
			delete(s.active, key)
			pruned = true
		}
	}
	return len(s.active), pruned
}

func clientSource(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "unknown"
	}
	return host
}

func (s *sessions) pruneFailedLoginsLocked(now time.Time) {
	cutoff := now.Add(-failedLoginWindow)
	for source, times := range s.failedLogins {
		keep := 0
		for _, ts := range times {
			if ts.After(cutoff) {
				times[keep] = ts
				keep++
			}
		}
		if keep == 0 {
			delete(s.failedLogins, source)
			continue
		}
		clear(times[keep:])
		s.failedLogins[source] = times[:keep]
	}
}

func retryAfterSeconds(oldest, now time.Time) int {
	return durationToRetryAfter(oldest.Add(failedLoginWindow).Sub(now))
}

func durationToRetryAfter(remaining time.Duration) int {
	wait := int((remaining + time.Second - 1) / time.Second)
	if wait < 1 {
		return 1
	}
	return wait
}

func (s *sessions) recordFailedLoginLocked(source string, now time.Time) {
	if s.failedLogins == nil {
		s.failedLogins = make(map[string][]time.Time)
	}
	if _, exists := s.failedLogins[source]; !exists && len(s.failedLogins) >= maxTrackedSources {
		var victim string
		var oldest time.Time
		for k, times := range s.failedLogins {
			if len(times) >= maxFailedLogins {
				continue
			}
			if len(times) == 0 {
				victim = k
				break
			}
			last := times[len(times)-1]
			if victim == "" || last.Before(oldest) || (last.Equal(oldest) && k < victim) {
				victim = k
				oldest = last
			}
		}
		if victim == "" {
			return
		}
		delete(s.failedLogins, victim)
	}
	s.failedLogins[source] = append(s.failedLogins[source], now)
}

func (s *sessions) login(origin, source, credential string, tokenDigest [sha256.Size]byte) loginResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.timeNow()
	s.pruneFailedLoginsLocked(now)
	if source == "" {
		source = "unknown"
	}
	if times := s.failedLogins[source]; len(times) >= maxFailedLogins {
		count, pruned := s.pruneLocked(now)
		return loginResult{
			active:     count,
			changed:    pruned,
			throttled:  true,
			retryAfter: retryAfterSeconds(times[0], now),
			err:        &core.Error{Code: core.ErrUnavailable, Message: "too many failed sign-in attempts; wait and try again"},
		}
	}
	if _, tracked := s.failedLogins[source]; !tracked && len(s.failedLogins) >= maxTrackedSources {
		allThrottled := true
		var minRemaining time.Duration
		haveRemaining := false
		for _, times := range s.failedLogins {
			if len(times) < maxFailedLogins {
				allThrottled = false
				break
			}
			remaining := times[0].Add(failedLoginWindow).Sub(now)
			if !haveRemaining || remaining < minRemaining {
				minRemaining = remaining
				haveRemaining = true
			}
		}
		if allThrottled {
			count, pruned := s.pruneLocked(now)
			return loginResult{
				active:     count,
				changed:    pruned,
				throttled:  true,
				retryAfter: durationToRetryAfter(minRemaining),
				err:        &core.Error{Code: core.ErrUnavailable, Message: "too many failed sign-in attempts; wait and try again"},
			}
		}
	}
	credDigest := sha256.Sum256([]byte(credential))
	tokenMatch := subtle.ConstantTimeCompare(credDigest[:], tokenDigest[:]) == 1
	codeMatch := subtle.ConstantTimeCompare(credDigest[:], s.codeDigest[:]) == 1
	validCode := s.hasCode && now.Before(s.codeExpires) && codeMatch
	if !tokenMatch && !validCode {
		s.recordFailedLoginLocked(source, now)
		count, pruned := s.pruneLocked(now)
		return loginResult{
			active:  count,
			changed: pruned,
			err:     &core.Error{Code: core.ErrUnauthorized, Message: "Invalid sign-in token or code."},
		}
	}
	count, pruned := s.pruneLocked(now)
	if count >= maxSessions {
		return loginResult{
			active:  count,
			changed: pruned,
			err:     &core.Error{Code: core.ErrUnavailable, Message: "Too many active sessions. Sign out of another tab and try again."},
		}
	}
	if !tokenMatch && validCode {
		s.hasCode = false
		s.codeDigest = [sha256.Size]byte{}
	}
	key := rand.Text()
	s.active[key] = grant{origin: origin, expires: now.Add(sessionTTL)}
	return loginResult{
		key:     key,
		active:  len(s.active),
		changed: true,
	}
}

func (s *sessions) check(key, origin string, revoke bool) (bool, int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.timeNow()
	count, changed := s.pruneLocked(now)
	g, found := s.active[key]
	if !found || g.origin != origin {
		return false, count, changed
	}
	if revoke {
		delete(s.active, key)
		count = len(s.active)
		changed = true
	}
	return true, count, changed
}

func (s *sessions) activeCount() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pruneLocked(s.timeNow())
}

func (h *handler) notifySessionChange(count int) {
	if h.config.OnSessionChange != nil {
		h.config.OnSessionChange(count)
	}
}

func (h *handler) notifyHeartbeat(count int) {
	if h.config.OnHeartbeat != nil {
		h.config.OnHeartbeat(count)
	}
}

func (h *handler) session(w http.ResponseWriter, r *http.Request, origin string) {
	var key string
	switch r.Method {
	case http.MethodPost:
		if len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values(SessionHeader)) != 0 {
			reject(w, core.ErrUnauthorized, "Unexpected credentials at sign-in.")
			return
		}
		var login struct {
			Token string `json:"token"`
		}
		if !readJSON(w, r, 4096, &login) {
			return
		}
		h.notifyMu.Lock()
		// Forwarded IP headers (e.g. X-Forwarded-For) are intentionally not
		// trusted by default; deployments behind a reverse proxy must enforce
		// per-client rate limiting at the proxy.
		res := h.sessions.login(origin, clientSource(r.RemoteAddr), login.Token, h.primaryTokenDigest)
		if res.changed {
			h.notifySessionChange(res.active)
		}
		if res.err == nil {
			h.notifyHeartbeat(res.active)
		}
		h.notifyMu.Unlock()
		if res.err != nil {
			if res.throttled {
				w.Header().Set("Retry-After", strconv.Itoa(res.retryAfter))
				respond(w, http.StatusTooManyRequests, failure{Error: res.err})
				return
			}
			reject(w, res.err.Code, res.err.Message)
			return
		}
		key = res.key
	case http.MethodGet, http.MethodDelete:
		revoke := r.Method == http.MethodDelete
		heartbeat := r.Method == http.MethodGet
		if _, ok := h.authorize(w, r, origin, false, true, revoke, heartbeat); !ok {
			return
		}
		if revoke {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		key = single(r.Header, SessionHeader)
	default:
		methodError(w, "GET, POST, DELETE")
		return
	}
	respond(w, http.StatusOK, browserSession{
		Project:   h.config.Project,
		Token:     key,
		Ephemeral: h.config.Ephemeral,
		Capabilities: sessionCapabilities{
			Plugins:      true,
			HeartbeatMS:  h.config.HeartbeatInterval.Milliseconds(),
			CanQuit:      h.config.OnQuit != nil,
			CompactReads: true,
			ThreadPages:  true,
			ReviewQueues: true,
			History:      true,
			FoldByTrack:  true,
		},
	})
}
