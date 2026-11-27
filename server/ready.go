package server

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

const (
	readyCacheTTL    = time.Second
	readyPingTimeout = time.Second
)

var errNoPostgres = errors.New("PostgreSQL is not configured")

type readyCache struct {
	mu      sync.Mutex
	checked time.Time
	ready   bool
	errMsg  string
	pending chan struct{}
}

func (c *readyCache) check(ctx context.Context, ping func(context.Context) error) (bool, string) {
	if ctx.Err() != nil {
		return false, "request cancelled"
	}

	c.mu.Lock()
	if !c.checked.IsZero() && time.Since(c.checked) < readyCacheTTL {
		ready, errMsg := c.ready, c.errMsg
		c.mu.Unlock()
		return ready, errMsg
	}
	if done := c.pending; done != nil {
		c.mu.Unlock()
		select {
		case <-done:
			c.mu.Lock()
			ready, errMsg := c.ready, c.errMsg
			c.mu.Unlock()
			return ready, errMsg
		case <-ctx.Done():
			return false, "request cancelled"
		}
	}
	done := make(chan struct{})
	c.pending = done
	c.mu.Unlock()

	pingCtx, cancel := context.WithTimeout(context.Background(), readyPingTimeout)
	err := ping(pingCtx)
	cancel()

	c.mu.Lock()
	c.ready = err == nil
	if err != nil {
		c.errMsg = "database unavailable"
	} else {
		c.errMsg = ""
	}
	c.checked = time.Now()
	c.pending = nil
	close(done)
	ready, errMsg := c.ready, c.errMsg
	c.mu.Unlock()
	return ready, errMsg
}

// ready reports PostgreSQL reachability without exposing connection details.
// Its cached ping is bounded to one second and never runs application work.
func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ok, errMsg := s.readyPG.check(r.Context(), func(ctx context.Context) error {
		if s.m == nil || s.m.pg == nil {
			return errNoPostgres
		}
		return s.m.pg.PingContext(ctx)
	})
	if ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ready": true})
		return
	}
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"ok":    false,
		"ready": false,
		"error": errMsg,
	})
}
