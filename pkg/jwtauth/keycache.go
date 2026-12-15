package jwtauth

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sync/atomic"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwk"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"golang.org/x/sync/singleflight"
)

var (
	errFetchPanicked = errors.New("jwks: fetch panicked")
	errNoKeys        = errors.New("jwks: fetch returned no keys")
)

const maxLoggedError = 1024

// snapshot is one immutable state of a key cache. A published snapshot and
// its key set are never changed.
type snapshot struct {
	set           jwk.Set // nil before the first success
	kids          []string
	fetchedAt     time.Time
	refreshAt     time.Time
	expiresAt     time.Time
	staleUntil    time.Time
	cooldownUntil time.Time
	lastErr       error  // the last failed fetch since the last success
	generation    uint64 // counts the successful fetches; a failed fetch keeps it
}

type keyCacheConfig struct {
	name, issuerURL string
	ttl             time.Duration
	tm              timings
	now             func() time.Time
	fetch           func(context.Context) (any, error)
	log             *zap.Logger
	metrics         *cacheMetrics
}

type keyCache struct {
	keyCacheConfig
	cur           atomic.Pointer[snapshot]
	sf            singleflight.Group
	inFlight      atomic.Bool
	expiredLogged atomic.Uint64 // the generation of the last key set reported as expired
}

func newKeyCache(cfg keyCacheConfig) *keyCache {
	c := &keyCache{keyCacheConfig: cfg}
	c.cur.Store(&snapshot{})
	return c
}

func (s *snapshot) usable(now time.Time) bool {
	return s.set != nil && len(s.kids) > 0 && now.Before(s.staleUntil)
}

func hasKey(set jwk.Set, kid string) bool {
	_, ok := set.LookupKeyID(kid)
	return ok
}

// keys returns the key set to verify a token with kid, after a wait for a
// fetch until deadline where the rules ask for one.
func (c *keyCache) keys(ctx context.Context, kid string, hasKID bool, deadline time.Time) (jwk.Set, *ValidationError) {
	s := c.cur.Load()
	now := c.now()
	hit := s.usable(now) && (!hasKID || hasKey(s.set, kid))
	switch {
	case hit && now.Before(s.refreshAt):
		return s.set, nil
	case hit && (now.Before(s.expiresAt) || s.lastErr != nil):
		_ = c.trigger(ctx)
		return s.set, nil
	}

	fetchRunning := false
	if ch := c.trigger(ctx); ch != nil {
		fetchRunning = !waitFetch(ctx, ch, deadline)
	}

	s = c.cur.Load()
	if s.usable(c.now()) {
		if hasKID && !hasKey(s.set, kid) {
			return nil, &ValidationError{Code: ErrUnknownKID}
		}
		return s.set, nil
	}
	c.reportExpired(s)
	if fetchRunning || c.inFlight.Load() {
		return nil, &ValidationError{Code: ErrKeysUnavailable, RetryAfter: c.tm.retryInFlight}
	}
	return nil, &ValidationError{Code: ErrKeysUnavailable, RetryAfter: c.tm.retryIdle}
}

// reportExpired writes "jwks keys expired" for s, an unusable snapshot, once
// for each key set. It writes nothing for a key set older than the published
// one, or older than one already reported.
func (c *keyCache) reportExpired(s *snapshot) {
	if len(s.kids) == 0 || s.generation != c.cur.Load().generation {
		return
	}
	for {
		reported := c.expiredLogged.Load()
		if s.generation <= reported {
			return
		}
		if c.expiredLogged.CompareAndSwap(reported, s.generation) {
			break
		}
	}
	lastErr := ""
	if s.lastErr != nil {
		lastErr = truncate(s.lastErr.Error())
	}
	c.log.Error("jwks keys expired",
		zap.String("issuer", c.name),
		zap.String("issuer_url", c.issuerURL),
		zap.String("last_success", s.fetchedAt.UTC().Format(time.RFC3339)),
		zap.String("last_error", lastErr),
	)
}

// waitFetch reports whether the fetch of ch completed before deadline and before
// ctx is done. A false result means that the fetch still runs, even if it has
// not yet set inFlight.
func waitFetch(ctx context.Context, ch <-chan singleflight.Result, deadline time.Time) bool {
	d := time.Until(deadline)
	if d <= 0 || ctx.Err() != nil {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

// trigger starts a fetch or joins the running one. It returns nil if the
// cooldown blocks a new fetch and no fetch runs. The channel has a buffer of
// one, so a caller that does not read it blocks no goroutine.
func (c *keyCache) trigger(ctx context.Context) <-chan singleflight.Result {
	if !c.inFlight.Load() && c.now().Before(c.cur.Load().cooldownUntil) {
		return nil
	}
	return c.sf.DoChan(c.name, func() (any, error) {
		c.refresh(ctx)
		return nil, nil
	})
}

// refresh fetches and publishes the result before it returns, so each waiter
// that singleflight releases sees the new snapshot.
func (c *keyCache) refresh(ctx context.Context) {
	c.inFlight.Store(true)
	defer c.inFlight.Store(false)
	if c.now().Before(c.cur.Load().cooldownUntil) {
		return
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.tm.fetchTimeout)
	defer cancel()
	start := time.Now()
	set, kids, err := c.fetchKeys(fctx)
	c.publish(set, kids, err, time.Since(start))
}

// fetchKeys is the only place that recovers a panic. It uses named results,
// assigned with "=", so that the deferred recover sets the returned values.
func (c *keyCache) fetchKeys(ctx context.Context) (set jwk.Set, kids []string, err error) {
	defer func() {
		if r := recover(); r != nil {
			set, kids = nil, nil
			err = fmt.Errorf("%w: %v", errFetchPanicked, r)
			c.log.Error("jwks fetch panicked",
				zap.String("issuer", c.name),
				zap.String("issuer_url", c.issuerURL),
				zap.String("panic", fmt.Sprintf("%v", r)),
				zap.String("stack", string(debug.Stack())),
			)
		}
	}()
	raw, ferr := c.fetch(ctx)
	if ferr != nil {
		err = fmt.Errorf("jwks: fetch %s: %w", c.issuerURL, ferr)
		return set, kids, err
	}
	if raw == nil {
		err = errNoKeys
		return set, kids, err
	}
	s, ok := raw.(jwk.Set)
	if !ok {
		err = fmt.Errorf("jwks: key provider returned %T, want jwk.Set", raw)
		return set, kids, err
	}
	kids = sortedKIDs(s)
	set = s
	return set, kids, err
}

func sortedKIDs(s jwk.Set) []string {
	kids := make([]string, 0, s.Len())
	for i := range s.Len() {
		k, ok := s.Key(i)
		if !ok {
			continue
		}
		kid, _ := k.KeyID()
		kids = append(kids, kid)
	}
	slices.Sort(kids)
	return kids
}

// publish stores the snapshot that follows a fetch. It must not panic, so it
// calls no method of set.
func (c *keyCache) publish(set jwk.Set, kids []string, err error, dur time.Duration) {
	if err == nil && set == nil {
		err = errNoKeys
	}
	old := c.cur.Load()
	now := c.now()
	var next *snapshot
	if err == nil {
		next = &snapshot{
			set:           set,
			kids:          kids,
			fetchedAt:     now,
			refreshAt:     now.Add(c.ttl * 4 / 5),
			expiresAt:     now.Add(c.ttl),
			staleUntil:    now.Add(time.Duration(c.tm.staleFactor) * c.ttl),
			cooldownUntil: now.Add(c.tm.cooldown),
			generation:    old.generation + 1,
		}
	} else {
		cp := *old
		cp.cooldownUntil = now.Add(c.tm.cooldown)
		cp.lastErr = err
		next = &cp
	}
	c.cur.Store(next)
	c.metrics.record(err, dur, now)

	switch {
	case err == nil && len(kids) == 0:
		c.log.Warn("jwks keys empty", zap.String("issuer", c.name), zap.String("issuer_url", c.issuerURL))
	case err == nil:
		level := zapcore.DebugLevel
		if old.set == nil || !slices.Equal(old.kids, kids) {
			level = zapcore.InfoLevel
		}
		c.log.Log(level, "jwks keys updated",
			zap.String("issuer", c.name),
			zap.String("issuer_url", c.issuerURL),
			zap.Strings("kids", kids),
		)
	case !errors.Is(err, errFetchPanicked):
		c.log.Warn("jwks fetch failed",
			zap.String("issuer", c.name),
			zap.String("issuer_url", c.issuerURL),
			zap.String("error", truncate(err.Error())),
			zap.Int64("duration_ms", dur.Milliseconds()),
		)
	}
}

func truncate(s string) string {
	if len(s) <= maxLoggedError {
		return s
	}
	return s[:maxLoggedError] + "...(truncated)"
}
