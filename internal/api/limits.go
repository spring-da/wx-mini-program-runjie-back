package api

import (
	"net/http"
	"net/netip"
	"sync"
	"time"
)

const maxRateEntries = 10000

type rateWindow struct {
	expires time.Time
	count   int
}

type requestLimits struct {
	mu        sync.Mutex
	windows   map[string]rateWindow
	nextSweep time.Time
	uploading map[string]bool
	requests  chan struct{}
	logins    chan struct{}
	downloads chan struct{}
}

func newRequestLimits() requestLimits {
	return requestLimits{
		windows: make(map[string]rateWindow), uploading: make(map[string]bool),
		requests: make(chan struct{}, 64), logins: make(chan struct{}, 6),
		downloads: make(chan struct{}, 8),
	}
}

func (l *requestLimits) allow(key string, limit int, period time.Duration) bool {
	return l.allowAt(key, limit, period, time.Now())
}

func (l *requestLimits) allowAt(key string, limit int, period time.Duration, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.nextSweep) {
		for k, v := range l.windows {
			if !now.Before(v.expires) {
				delete(l.windows, k)
			}
		}
		l.nextSweep = now.Add(10 * time.Second)
	}
	v, exists := l.windows[key]
	if !exists && len(l.windows) >= maxRateEntries {
		return false
	}
	if !now.Before(v.expires) {
		v = rateWindow{expires: now.Add(period)}
	}
	if v.count >= limit {
		return false
	}
	v.count++
	l.windows[key] = v
	return true
}

func (l *requestLimits) startUpload(userID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.uploading) >= 2 || l.uploading[userID] {
		return false
	}
	l.uploading[userID] = true
	return true
}

func (l *requestLimits) finishUpload(userID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.uploading, userID)
}

func tryAcquire(slots chan struct{}) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func release(slots chan struct{}) { <-slots }

func (s *Server) clientIP(r *http.Request) string {
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	ip := remote.Addr().Unmap()
	for _, trusted := range s.Config.TrustedProxyCIDRs {
		if trusted.Contains(ip) {
			values := r.Header.Values("X-Real-IP")
			if len(values) == 1 {
				if forwarded, err := netip.ParseAddr(values[0]); err == nil && forwarded.Zone() == "" {
					return forwarded.Unmap().String()
				}
			}
			break
		}
	}
	return ip.String()
}
