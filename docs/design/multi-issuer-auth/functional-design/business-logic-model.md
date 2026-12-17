---
unit: M6 internal/auth, pkg/jwtauth, internal/config, internal/httpx/middleware, Helm chart
stage: Functional Design
status: Complete
---

# Business Logic Model — multiple internal JWT issuers

This document tells the implementer how to build the rules of [`business-rules.md`](business-rules.md). The external contract (texts, names, values) is in [`interface-spec.md`](interface-spec.md). The tests are in [`test-plan.md`](test-plan.md).

The public API of `pkg/jwtauth` (interface specification, section 8) is a contract. The other Go signatures in this document are recommendations. You can change an unexported or internal signature if all the rules and tests stay true.

## 1. Work sequence

1. ADR-0043 and ADR-0044 are already written with the status `proposed`. Change them only if the implementation finds a fact that is not correct.
2. For each step that follows, write the tests of the step first ([`test-plan.md`](test-plan.md), section 0). Make sure that they fail for the correct reason. Then write the code.
3. Steps:
   1. `pkg/jwtauth/jwtauthtest` (the fake IdP, section 7). The other tests need it.
   2. `pkg/jwtauth` (section 4), with the v3 dependency (section 9).
   3. `internal/config` (section 2).
   4. `internal/auth` (section 5).
   5. `internal/httpx/middleware` and `internal/server` (section 6).
   6. `cmd/opentams` (section 3).
   7. `internal/httpx/health` (section 8).
   8. Helm chart (section 10).
   9. API description, documents, and runbook (sections 11, 12).
4. Run `make build vet lint test`, `make integration`, `make helm-test`, and `make perf` (section 13).
5. When the code is merged, change the status of ADR-0043 and ADR-0044 to `accepted`, and add the rows to `docs/adr/README.md` (the steps in that file).

## 2. `internal/config`

### 2.1 The `Process` type

```go
type Process int

const (
	ProcessServe Process = iota + 1
	ProcessGC
	ProcessMigrate
)

func Load(p Process) (*Config, error)
```

The zero value is not a valid process. Thus a caller that forgets the argument gets `config: unknown process 0`.

### 2.2 Scope of each group

Keep the current structure of `Load`: read all fields, collect errors with `add`, and return `errors.Join`. Put each group of BR-MIA-11 in an `if` block:

```go
serve := p == ProcessServe
gc := p == ProcessGC
if serve || gc { /* listener group, object-store group */ }
if serve       { /* TLS and rate limit, idempotency, authentication */ }
if gc          { /* GC group */ }
/* database and application groups: always */
```

A group that does not run leaves its fields at the zero value. Move both the read and the validation of a group into its block. A read outside the block can return a parse error for a variable that the process ignores.

The current `getStringSlice` helper reads only `AUTH_INTERNAL_ALLOWED_SUBJECTS` today. If no other caller remains, remove it (the `unused` linter reports it).

`Redacted()` needs no change. `AuthInternalIssuers` contains no secret. `Redacted()` makes a shallow copy and must not change the slice.

### 2.3 The issuers file

Add the fields of interface specification section 2.3 to `Config`. Remove `AuthInternalIssuerURL`, `AuthInternalAudience`, and `AuthInternalAllowedSubjects`, and their rules (`config.go:194-206` today).

In the authentication block:

```go
c.AuthIssuersFile = getString("AUTH_ISSUERS_FILE", "")
if c.AuthIssuersFile != "" {
	issuers, err := loadIssuersFile(c.AuthIssuersFile, c.AuthExternalIssuerURL, c.AuthExternalAudience)
	add(err)
	c.AuthInternalIssuers = issuers
}
```

`loadIssuersFile` is unexported, in a new file `internal/config/issuers.go`:

```go
type issuersFile struct {
	Internal []InternalIssuer `yaml:"internal"`
}

func loadIssuersFile(path, extURL, extAud string) ([]InternalIssuer, error)
```

Algorithm:

1. **Access.** `data, err := os.ReadFile(path)`. If `err != nil`, return `fmt.Errorf("AUTH_ISSUERS_FILE: %w", err)`. The `*fs.PathError` text contains the path.
2. **Decode.**
   1. `dec := yaml.NewDecoder(bytes.NewReader(data))`, then `dec.KnownFields(true)`.
   2. `var f issuersFile`. `err := dec.Decode(&f)`.
   3. If `errors.Is(err, io.EOF)`, the file has no document. Continue with zero entries.
   4. If `err != nil`, return `fmt.Errorf("AUTH_ISSUERS_FILE: %w", err)`.
   5. Decode a second time into a `yaml.Node`. If that call does not return `io.EOF`, return the "exactly one YAML document" error.
3. **Rules.** Apply BR-MIA-04 to `f.Internal`, in index sequence. Collect all errors. Return `errors.Join` of them. Use the texts of interface specification section 2.3. Each text starts with `AUTH_ISSUERS_FILE: `.
   - Rule 2 (DNS label): `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`, as a package-level `regexp.MustCompile`.
   - Rule 4: `u, err := url.Parse(s)`. The URL passes if `err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && !strings.ContainsAny(s, "?#") && u.String() == s`.
   - Rules 3 and 5: keep a map from value to first index.
   - Rule 8: only if `extURL != ""`.
   - An entry with an empty `name` gets only `internal[<i>]` in its errors.
4. Return `f.Internal` and the joined error. The caller ignores the slice if the error is not nil.

`yaml.v3` (`gopkg.in/yaml.v3`) is already a direct dependency (`go.mod:29`).

### 2.4 `AUTH_JWKS_TTL`

After `getDuration("AUTH_JWKS_TTL", 15*time.Minute)` (`config.go:120` today), in the authentication block:

```go
if c.AuthJWKSTTL < 30*time.Second || c.AuthJWKSTTL > time.Hour {
	add(fmt.Errorf("AUTH_JWKS_TTL: must be between 30s and 1h, got %s", c.AuthJWKSTTL))
}
```

## 3. `cmd/opentams`

| File | Change |
|---|---|
| `setup.go` | `loadConfig(p config.Process)` passes `p` to `config.Load`. |
| `serve.go` | `serve` calls `loadConfig(config.ProcessServe)`. After the logger exists, call `logInternalIssuers(log, cfg)`, a new unexported function that writes the log line of BR-MIA-06. |
| `gc.go` | `loadConfig(config.ProcessGC)`. |
| `migrate.go` | The four calls (`:76`, `:117`, `:147`, `:183` today) become `config.Load(config.ProcessMigrate)`. |
| `serve.go` `newAPIServer` | Make the auth metrics (`auth.NewMetrics(reg.NamespacedRegisterer())`). Give them to `server.Deps.AuthMetrics`. Give `buildAuth` the logger and `reg.NamespacedRegisterer()`. After `buildAuth`, call `Prefetch(context.Background())` if the provider has that method (BR-MIA-56). |
| `serve.go` `buildAuth` | See section 3.1. |
| `cmd_test.go` | `:114` lists `AUTH_INTERNAL_ISSUER_URL` and `AUTH_INTERNAL_AUDIENCE`. Replace them with `AUTH_ISSUERS_FILE`. |

### 3.1 `buildAuth`

```go
func buildAuth(cfg *config.Config, log *zap.Logger, reg prometheus.Registerer) (auth.Provider, error) {
	if cfg.AppEnv == "development" {
		return &auth.DevProvider{}, nil
	}
	extURL, err := url.Parse(cfg.AuthExternalIssuerURL)
	// ... error as today
	internal := make([]auth.InternalIssuer, 0, len(cfg.AuthInternalIssuers))
	for _, ii := range cfg.AuthInternalIssuers {
		u, err := url.Parse(ii.IssuerURL)
		// config already examined the URL; still return the error
		internal = append(internal, auth.InternalIssuer{
			Name: ii.Name, IssuerURL: u, Audience: ii.Audience, AllowedSubjects: ii.AllowedSubjects,
		})
	}
	p, err := auth.NewJWTProvider(auth.Config{
		ExternalIssuerURL: extURL,
		ExternalAudience:  cfg.AuthExternalAudience,
		Internal:          internal,
		CacheTTL:          cfg.AuthJWKSTTL,
		Logger:            log,
		Registerer:        reg,
	})
	if err != nil {
		return nil, fmt.Errorf("build JWT validator: %w", err)
	}
	return p, nil
}
```

## 4. `pkg/jwtauth`

### 4.1 Files

| File | Content |
|---|---|
| `jwtauth.go` | Public types, `New`, `NewWithOptions`, `Validate`, `Prefetch` |
| `options.go` | `Option`, `WithCacheTTL`, `WithHTTPClient`, `WithLogger`, `WithMetrics`, defaults |
| `keycache.go` | `keyCache`, `snapshot`, `keys`, `trigger`, `refresh`, `fetchKeys`, `publish` |
| `transport.go` | `bodyLimitTransport` (section 4.8) |
| `metrics.go` | The three metrics of BR-MIA-77 |
| `doc.go` | Package documentation |
| `example_test.go` | `ExampleNewWithOptions` |
| `export_test.go` | Test hooks (section 4.10) |

Remove `newValidatorFn` (`jwtauth.go:69-72` today), `namedValidator`, and the unexported interface `tokenValidator`. Tests use the fake IdP (section 7), not a stub validator. Only the internal test TC-MIA-192 wraps the field `issuer.verify` (`func([]byte, jwk.Set) error`) to count the signature checks.

### 4.2 Types

```go
type MultiIssuerValidator struct {
	byURL   map[string][]*issuer // key: IssuerURL.String()
	ordered []*issuer            // registration sequence
	maxWait time.Duration        // 2s; the wait deadline of each token (BR-MIA-51)
}

type issuer struct {
	cfg    IssuerConfig
	alg    jwa.SignatureAlgorithm         // RS256 if cfg.Algorithm == ""
	url    string                         // cfg.IssuerURL.String()
	verify func([]byte, jwk.Set) error    // verifySignature; TC-MIA-192 wraps it
	cache  *keyCache
}

type snapshot struct {
	set           jwk.Set // github.com/lestrrat-go/jwx/v3/jwk; nil before the first success
	kids          []string
	fetchedAt     time.Time
	refreshAt     time.Time // fetchedAt + ttl*4/5
	expiresAt     time.Time
	staleUntil    time.Time
	cooldownUntil time.Time
	lastErr       error
	generation    uint64 // old.generation + 1 on each success; a failure keeps it
}

type keyCache struct {
	name, issuerURL string
	ttl             time.Duration
	tm              timings
	now             func() time.Time
	fetch           func(context.Context) (any, error) // (*jwks.Provider).KeyFunc of v3
	cur             atomic.Pointer[snapshot]
	sf              singleflight.Group
	inFlight        atomic.Bool
	expiredLogged   atomic.Uint64 // the generation of the last key set reported as expired
	log             *zap.Logger
	m               *cacheMetrics // nil-safe
}

type timings struct {
	fetchTimeout  time.Duration // 15s
	maxWait       time.Duration // 2s
	cooldown      time.Duration // 30s
	staleFactor   int           // 4
	retryInFlight time.Duration // 5s
	retryIdle     time.Duration // 30s
}
```

The constructor stores `&snapshot{}` in `cur`. Thus `cur.Load()` is never nil, and the zero `cooldownUntil` lets the first fetch start.

Make the times of a snapshot only from `c.now()` and `Add`. Do not store the result of `UTC()`, `In()`, `Round()`, or `Truncate()`: these remove the monotonic clock reading (`go doc time`), and then a change of the system clock changes the state of the keys. Use `UTC()` only for the text of a log field or the value of a metric.

### 4.3 `NewWithOptions`

1. Apply the options over the defaults. If the TTL is 0 or less, or less than the cooldown (30 s), return the error. Store the `maxWait` of the timings in `MultiIssuerValidator.maxWait`.
2. If `WithMetrics` was given, register the metrics. Make the gauge series of each issuer, and the `jwks_fetch_total` series of each issuer for `success`, `error`, and `panic`, with the value 0 (BR-MIA-77).
3. Make the HTTP client: the given client or `&http.Client{}`. Copy the client struct, and set its `Transport` to `bodyLimitTransport{base: <the transport of the client, or a clone of http.DefaultTransport>, limit: 1 << 20}`.
4. For each `IssuerConfig`, in sequence:
   1. Examine `Name` (not empty, not a duplicate), `IssuerURL` (not nil, not empty), `Audience` (at least one value, no empty value), and `Algorithm` (BR-MIA-35). Return the errors of interface specification section 8.3.
   2. `prov, err := jwks.NewProvider(jwks.WithIssuerURL(cfg.IssuerURL), jwks.WithCustomClient(client))`.
   3. Keep the values of this issuer in its `issuer` value: the `jwa.SignatureAlgorithm` of `Algorithm`, `IssuerURL.String()`, and `Audience` (BR-MIA-39). Set `verify` to the method value `is.verifySignature`.
   4. Make the `keyCache` with `fetch: prov.KeyFunc`.
   5. Append to `ordered` and to `byURL[cfg.IssuerURL.String()]`.

`New(ttl, issuers...)` calls `NewWithOptions(issuers, WithCacheTTL(ttl))`.

### 4.4 The parse of the token

`Validate` parses the token one time with jwx (BR-MIA-30):

1. `msg, err := jws.Parse([]byte(raw), jws.WithCompact())`. If `err != nil`, return `malformed`.
2. `claims := jwt.New()`, then `json.Unmarshal(msg.Payload(), claims)`. If `err != nil`, return `malformed`. Do not use `jwt.Parse` on the payload (tech-stack decisions, section 1a).
3. The header is `msg.Signatures()[0].ProtectedHeaders()`. A compact JWS has exactly one signature.

The parse does not verify a signature. jwx decides which values it refuses. The tech-stack decisions, section 1a, list the edge cases.

### 4.5 `Validate`

```go
func (m *MultiIssuerValidator) Validate(ctx context.Context, rawToken string) (*ValidatedToken, error) {
	raw := []byte(rawToken)
	msg, err := jws.Parse(raw, jws.WithCompact())
	if err != nil {
		return nil, &ValidationError{Code: ErrMalformed}
	}
	claims := jwt.New()
	if err := json.Unmarshal(msg.Payload(), claims); err != nil {
		return nil, &ValidationError{Code: ErrMalformed}
	}
	iss, _ := claims.Issuer()
	cands := m.byURL[iss]
	if iss == "" || len(cands) == 0 {
		return nil, &ValidationError{Code: ErrNoMatch}
	}
	hdr := msg.Signatures()[0].ProtectedHeaders()
	deadline := time.Now().Add(m.maxWait) // one wait deadline for all candidates (BR-MIA-51)
	var worst *ValidationError
	for _, is := range cands {
		tok, verr := is.validate(ctx, raw, hdr, claims, deadline)
		if verr == nil {
			return tok, nil
		}
		worst = higher(worst, verr) // rank: keys_unavailable > unknown_kid > expired > invalid
	}
	return nil, worst
}
```

`issuer.validate`:

1. If `hdr.Algorithm()` is absent or is not the algorithm of the issuer, return `invalid` (BR-MIA-38).
2. `kid, hasKID := hdr.KeyID()`. `set, verr := is.cache.keys(ctx, kid, hasKID, deadline)` (section 4.6). If `verr != nil`, return it (`keys_unavailable` or `unknown_kid`).
3. Examine the token (BR-MIA-39): `is.verify(raw, set)`, then `jwt.Validate(claims, jwt.WithIssuer(is.url))`, then the audience of the issuer.
4. If step 3 fails: if `claims.Expiration()` is present and earlier than `time.Now()`, return `expired`. Else return `invalid`. Use the real clock (`time.Now`), because jwx uses it too. The test clock of section 4.10 applies only to the cache.
5. Else: `sub, _ := claims.Subject()`. Return `&ValidatedToken{Subject: sub, MatchedIssuer: is.cfg.Name}`.

Each `ValidationError` from step 1, 2, or 4 has `Issuer: is.cfg.Name`.

The signature check:

```go
func (is *issuer) verifySignature(raw []byte, set jwk.Set) error {
	var used jwk.Key
	if _, err := jws.Verify(raw, jws.WithCompact(), jws.WithKeyUsed(&used),
		jws.WithKeySet(set, jws.WithUseDefault(true), jws.WithInferAlgorithmFromKey(true))); err != nil {
		return err
	}
	if alg, ok := used.Algorithm(); ok && alg.String() != is.alg.String() {
		return errKeyAlgorithm
	}
	return nil
}
```

jwx verifies with the `alg` of the key when the key has one (tech-stack decisions, section 1a). The check of `used` makes the issuer algorithm the only algorithm that can pass (BR-MIA-39 step 2).

*Reason: the signature check uses exactly the set that step 2 examined. A second `cur.Load()` can see a newer snapshot, and then the classification of step 2 and the result of step 3 can disagree.*

### 4.6 `keyCache.keys`

```go
func (c *keyCache) keys(ctx context.Context, kid string, hasKID bool, deadline time.Time) (jwk.Set, *ValidationError)
```

1. `s := c.cur.Load()`. `now := c.now()`.
2. `usable := s.set != nil && len(s.kids) > 0 && now.Before(s.staleUntil)`. Use `len(s.kids)`, not a method of `s.set`: `kids` has one item for each key.
3. `hit := usable && (!hasKID || hasKey(s.set, kid))`. `hasKey` uses `set.LookupKeyID(kid)`.
4. If `hit` and `now.Before(s.refreshAt)`, return `s.set`. (Fresh.)
5. If `hit` and `now.Before(s.expiresAt)`, call `c.trigger(ctx)` and do not wait. Return `s.set`. (Due: BR-MIA-50 case 3.)
6. If `hit` and `s.lastErr != nil` (stale keys, and a fetch failed since the last success: BR-MIA-50 case 5), call `c.trigger(ctx)` and do not wait. Return `s.set`.
7. Else (stale keys with `s.lastErr == nil`, no usable keys, or a kid miss: cases 5, 2, and 4): `ch := c.trigger(ctx)`. If `ch != nil` and `d := time.Until(deadline); d > 0` and `ctx` is not done, wait for the first of: `<-ch`, a timer of `d`, `<-ctx.Done()`. Stop the timer. If `ch != nil` and the deadline has passed or `ctx` is done, read `ch` without a block. If `ch != nil` and the call did not receive from `ch`, set `fetchRunning = true`. If `ch == nil` (the cooldown blocks a fetch, and no fetch runs), do not wait.
8. `s = c.cur.Load()`. `now = c.now()`. Compute `usable` again.
9. If `usable`: if `hasKID && !hasKey(s.set, kid)`, return `unknown_kid`. Else return `s.set`. (Stale keys are still usable here. Thus after a failed or slow refresh, the request uses the old keys: BR-MIA-42.)
10. Else (no usable keys):
    1. `c.reportExpired(s)`: if `len(s.kids) > 0` (an old key set with keys, past the stale limit), `s.generation` is the generation of the published snapshot, and `s.generation` is higher than `c.expiredLogged`, set `c.expiredLogged` to `s.generation` with a compare-and-swap loop and write `jwks keys expired` (BR-MIA-72). Thus a request that loaded a snapshot before a successful fetch writes no line for the replaced key set, and the next expired key set still writes its line. A set with zero keys does not write this line. `last_error` is `s.lastErr.Error()` cut to 1,024 bytes, or `""` if `s.lastErr` is nil.
    2. If `fetchRunning` or `c.inFlight.Load()`, return `keys_unavailable` with `RetryAfter: c.tm.retryInFlight`. Else with `RetryAfter: c.tm.retryIdle`. (`fetchRunning` is necessary: the fetch goroutine sets `inFlight` only when it starts, so a call that does not wait can see `inFlight == false` for the fetch that it started.)

A kid miss (case 4) waits also when `s.lastErr != nil`: step 6 applies only to a token whose `kid` is in the stale keys. The cooldown limits these waits to one fetch each 30 s.

The wait timer of step 7 uses the real clock (`time.Until`), as the deadline does. The test clock (section 4.10) controls only the times of the snapshot.

### 4.7 Trigger, refresh, fetch, and publish

```go
// trigger starts a fetch or joins the running one. It returns nil if the
// cooldown blocks a new fetch and no fetch runs.
func (c *keyCache) trigger(ctx context.Context) <-chan singleflight.Result {
	if !c.inFlight.Load() && c.now().Before(c.cur.Load().cooldownUntil) {
		return nil
	}
	return c.sf.DoChan(c.name, func() (any, error) {
		c.refresh(ctx)
		return nil, nil
	})
}

func (c *keyCache) refresh(ctx context.Context) {
	c.inFlight.Store(true)
	defer c.inFlight.Store(false)
	if c.now().Before(c.cur.Load().cooldownUntil) {
		return // a fetch completed after the check in trigger
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.tm.fetchTimeout)
	defer cancel()
	start := time.Now()
	set, kids, err := c.fetchKeys(fctx)
	c.publish(set, kids, err, time.Since(start))
}
```

The `DoChan` channel has a buffer of 1 (`singleflight.go:122`). Thus a caller that does not read it (steps 5, 6, and 7 of section 4.6, and `Prefetch`) does not block a goroutine.

`refresh` stores the snapshot (in `publish`) before it returns. `DoChan` releases the waiters only after the function returns (BR-MIA-47). The deferred `inFlight.Store(false)` also runs before the release.

```go
var errFetchPanicked = errors.New("jwks: fetch panicked")

func (c *keyCache) fetchKeys(ctx context.Context) (set jwk.Set, kids []string, err error) {
	defer func() {
		if r := recover(); r != nil {
			set, kids = nil, nil
			err = fmt.Errorf("%w: %v", errFetchPanicked, r)
			c.log.Error("jwks fetch panicked", /* issuer, issuer_url, panic, stack: string(debug.Stack()) */)
		}
	}()
	raw, ferr := c.fetch(ctx)
	if ferr != nil {
		err = fmt.Errorf("jwks: fetch %s: %w", c.issuerURL, ferr)
		return
	}
	if raw == nil {
		err = errNoKeys // "jwks: fetch returned no keys"
		return
	}
	s, ok := raw.(jwk.Set)
	if !ok {
		err = fmt.Errorf("jwks: key provider returned %T, want jwk.Set", raw)
		return
	}
	kids = sortedKIDs(s) // a key without kid gives ""; zero keys gives an empty slice, not an error (BR-MIA-48)
	set = s
	return
}
```

Rules for `fetchKeys` (BR-MIA-54):

- Named results. Each assignment to them uses `=`. Do not declare `set, err := ...` inside the function: that makes new variables, and the deferred `recover` then sets the wrong ones.
- `recover()` result is examined with `r != nil` only. Do not recover `runtime.Goexit`.
- The function has no nested closures other than the deferred one.
- `sortedKIDs` runs inside `fetchKeys`, so a panic in it is recovered.

```go
func (c *keyCache) publish(set jwk.Set, kids []string, err error, dur time.Duration)
```

1. If `err == nil && set == nil`, set `err = errNoKeys`.
2. `old := c.cur.Load()`. `now := c.now()`.
3. If `err == nil`: `next := &snapshot{set, kids, now, now + ttl*4/5, now + ttl, now + staleFactor*ttl, now + cooldown, nil, old.generation + 1}` (fields in the sequence of section 4.2).
4. Else: `cp := *old`. `cp.cooldownUntil = now + cooldown`. `cp.lastErr = err`. `next := &cp`.
5. `c.cur.Store(next)`.
6. Metrics: `jwks_fetch_total{result}` (`success`, `panic` if `errors.Is(err, errFetchPanicked)`, else `error`), `jwks_fetch_duration_seconds` with `dur`, and on success `jwks_last_success_timestamp_seconds` = `now.Unix()`.
7. Logs: on success with `len(kids) == 0`, `jwks keys empty` at WARN. On another success, `jwks keys updated` at INFO if `!slices.Equal(old.kids, kids) || old.set == nil`, else at DEBUG. On an error that is not a panic, `jwks fetch failed` at WARN with the error text cut to 1,024 bytes (BR-MIA-72).

`publish` must not panic. Do not call methods of `set` in `publish`.

### 4.8 `bodyLimitTransport`

```go
type bodyLimitTransport struct {
	base  http.RoundTripper
	limit int64
}

func (t bodyLimitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &limitedBody{rc: resp.Body, left: t.limit}
	return resp, nil
}
```

`limitedBody.Read` reads from `rc` and subtracts from `left`. If a read makes the total more than `limit`, it returns `errBodyTooLarge` ("jwks: response body exceeds 1 MiB"). It reads at most `limit + 1` bytes. `Close` closes `rc`.

### 4.9 `Prefetch`

```go
func (m *MultiIssuerValidator) Prefetch(ctx context.Context) {
	for _, is := range m.ordered {
		_ = is.cache.trigger(ctx)
	}
}
```

### 4.10 Test hooks (`export_test.go`)

```go
package jwtauth

func WithClockForTest(now func() time.Time) Option
func WithTimingsForTest(fetchTimeout, maxWait, cooldown time.Duration) Option
```

`export_test.go` compiles only in the test binary of `pkg/jwtauth`. The production API does not contain these options.

## 5. `internal/auth`

```go
type Principal struct {
	Subject    string
	IssuerName string
}

type InternalIssuer struct {
	Name            string
	IssuerURL       *url.URL
	Audience        string
	AllowedSubjects []string
}

type Config struct {
	ExternalIssuerURL *url.URL
	ExternalAudience  string
	Internal          []InternalIssuer
	CacheTTL          time.Duration
	Logger            *zap.Logger           // nil: zap.NewNop()
	Registerer        prometheus.Registerer // nil: no metrics
	HTTPClient        *http.Client          // nil: the jwtauth default; tests give the client of the fake IdP
}

func NewJWTProvider(cfg Config) (*JWTProvider, error)
func (p *JWTProvider) Authenticate(ctx context.Context, raw string) (*Principal, error)
func (p *JWTProvider) Prefetch(ctx context.Context)

type Outcome string // "ok" and the eight failure values of BR-MIA-71; one exported constant for each

type Failure struct {
	Outcome    Outcome
	Issuer     string        // configured name; "" when no issuer matched
	Subject    string        // only for not_allowed
	RetryAfter time.Duration // only for keys_unavailable
	AppErr     *apperror.AppError
}

func (f *Failure) Error() string // AppErr.Error(), or "auth: <outcome>" if AppErr is nil
func (f *Failure) Unwrap() error  // AppErr, or nil (not a typed nil) if AppErr is nil
```

`Unwrap` lets `errors.As(err, &appErr)` in `middleware.ErrorHandler` find the `AppError`.

`JWTProvider` has the unexported fields `v jwtauth.Validator`, `allowed`, and `issuerURL`. The type `jwtauth.Validator` lets the internal test TC-MIA-118 put a stub in `v`.

`NewJWTProvider`:

1. Build `[]jwtauth.IssuerConfig`: first `{Name: "external", IssuerURL: cfg.ExternalIssuerURL, Audience: []string{cfg.ExternalAudience}}`, then one for each internal entry with `Audience: []string{e.Audience}`.
2. `jwtauth.NewWithOptions(issuers, WithCacheTTL(cfg.CacheTTL), WithLogger(...), WithMetrics(cfg.Registerer, "auth") if not nil, WithHTTPClient(cfg.HTTPClient) if not nil)`. Return its error without a change.
3. Build `allowed map[string]map[string]struct{}`, keyed by internal name, then by subject.
4. Keep `issuerURL map[string]string` (name to URL text) for the 403 detail.

`Authenticate`:

1. `tok, err := p.v.Validate(ctx, raw)`.
2. If `err != nil`: `errors.As` to `*jwtauth.ValidationError`. Map the code to the outcome and the `AppErr` of BR-MIA-25. Return `&Failure{Outcome, Issuer: ve.Issuer, RetryAfter: ve.RetryAfter, AppErr}`. An error that is not a `ValidationError` gives `invalid`.
3. If `tok.MatchedIssuer != "external"`: if `tok.Subject` is not in `allowed[tok.MatchedIssuer]` (a missing map is also "not in"), return `&Failure{Outcome: "not_allowed", Issuer: tok.MatchedIssuer, Subject: tok.Subject, AppErr: apperror.New(apperror.ErrForbidden, fmt.Sprintf("subject %q is not permitted for issuer %q", tok.Subject, p.issuerURL[tok.MatchedIssuer]))}`.
4. Return `&Principal{Subject: tok.Subject, IssuerName: tok.MatchedIssuer}`.

`DevProvider.Authenticate` returns `&Principal{Subject: "dev", IssuerName: "dev"}`.

### 5.1 `auth.Metrics`

```go
const UnmatchedIssuer = "_unmatched"

func NewMetrics(reg prometheus.Registerer) (*Metrics, error)
func (m *Metrics) Observe(issuer string, outcome Outcome) // nil receiver: no-op; issuer "" → UnmatchedIssuer
```

`NewMetrics` registers `auth_requests_total` (`Subsystem: "auth"`, `Name: "requests_total"`), as `internal/gc/metrics.go` does for GC.

## 6. `internal/httpx/middleware` and `internal/server`

`Auth(provider auth.Provider, m *auth.Metrics) gin.HandlerFunc`:

1. Read the bearer token as today. If missing: `m.Observe("", "missing_token")`, `httplog.AddFields(ctx, zap.String("auth_failure", "missing_token"))`, the current 401, abort.
2. `p, err := provider.Authenticate(ctx, token)`.
3. If `err != nil`:
   1. `var f *auth.Failure`. If `errors.As(err, &f)` and `f.AppErr != nil`, use `f`. Else (also for a `*auth.Failure` with a nil `AppErr`) use `&auth.Failure{Outcome: "invalid", AppErr: apperror.New(apperror.ErrUnauthorized, "token is not valid")}`.
   2. If `f.Outcome == "keys_unavailable"`, `c.Header("Retry-After", strconv.Itoa(int(f.RetryAfter / time.Second)))`.
   3. `m.Observe(f.Issuer, f.Outcome)`.
   4. Log fields: `auth_failure`, and for `not_allowed` also `auth_subject` (`f.Subject`) and `auth_issuer` (`f.Issuer`).
   5. `_ = c.Error(f.AppErr)`. `c.Abort()`.
4. Else: `m.Observe(p.IssuerName, "ok")`, log fields `auth_subject` and `auth_issuer`, `c.Set(authSubjectKey, p.Subject)`, `c.Next()`.

Put `f.AppErr` on the gin context, not `f`. `ErrorHandler` then works without a change.

`httplog.Middleware` runs before the auth middleware (`internal/server/server.go:140-143`). Thus `AddFields` reaches the request log line.

`internal/server`: add `AuthMetrics *auth.Metrics` to `Deps`. It is optional (nil means no metrics). Change the comment "Every pointer/interface field is REQUIRED" to name this exception. Change `server.go:188` to `middleware.Auth(d.AuthProvider, d.AuthMetrics)`.

## 7. `pkg/jwtauth/jwtauthtest`

A fake OIDC IdP for tests. It is in `pkg/` because tests in `pkg/jwtauth` cannot import `internal/`, and tests in `internal/auth` and `internal/httpx/middleware` need it too. It is not a production package. Only `_test.go` files import it.

```go
type IDP struct{ /* httptest.Server, keys, counters, gate */ }

func NewIDP(t testing.TB, opts ...IDPOption) *IDP // registers t.Cleanup; one RS256 key "k1"
func PlainHTTP() IDPOption                         // httptest.NewServer, for New() with the default client
func SharedClient(c *http.Client) IDPOption        // add this server's certificate to c's root pool

func (p *IDP) IssuerURL() string                   // https://127.0.0.1:<port>
func (p *IDP) Client() *http.Client                // trusts the test certificate
func (p *IDP) AddKey(alg string) (kid string)      // "" means RS256; also PS256, ES256, EdDSA, and more
func (p *IDP) RemoveKey(kid string)
func (p *IDP) Sign(kid string, claims map[string]any, header map[string]any) string
func (p *IDP) SignWith(key crypto.Signer, alg, kid string, claims, header map[string]any) string // key not published
func (p *IDP) DiscoveryHits() int64
func (p *IDP) JWKSHits() int64                     // requests received, including waiting ones
func (p *IDP) JWKSWaiting() int64                  // requests held by the gate now
func (p *IDP) Gate() (release func())             // the next JWKS requests block until release
func (p *IDP) FailJWKS(status int)                 // 0 turns failure off
func (p *IDP) FailDiscovery(status int, body []byte)
func (p *IDP) SetJWKSBody(b []byte)                // raw body, for size and parse tests; nil restores
func (p *IDP) SetDiscoveryIssuer(iss string)       // for the issuer-mismatch test
func (p *IDP) SetJWKSURI(uri string)               // for the http jwks_uri test
func (p *IDP) SetHeader(key, value string)         // added to discovery and JWKS responses
func (p *IDP) Close()                              // stop the server now
```

Key IDs: `NewIDP` makes the key `k1`. Each `AddKey` makes the next ID in sequence: `k2`, `k3`, and more. `RemoveKey` does not free an ID. `AddKey("")` makes an RS256 key. Tests that need the ID of a new key use the return value of `AddKey`.

`Sign` sets `alg` from the key and `kid` from the argument. A `header` entry overrides them. A `nil` value removes the header field. `Sign` and `SignWith` build the compact JWS by hand: encode the header JSON and the claims JSON with `base64.RawURLEncoding`, join them with `.`, sign this text with the private key and the algorithm of the key, and append the encoded signature. Do not use `jws.Sign` of jwx for tokens: it always sets `alg` from the signing algorithm (`jws/signature_builder.go:60`) and `kid` from the key (`:64-69`), so a test cannot make a token with a wrong or absent `alg` (TC-MIA-055) or a `kid` that is not the key ID. Use the jwx v3 `jwk` package to build the JWKS.

Rules:

- Use `httptest.NewTLSServer`, so the discovery document can have an `https` `jwks_uri` (BR-MIA-43).
- Each `RemoveKey`, `AddKey`, and `SetJWKSBody` builds a new JWKS document. The server never changes a document that a response uses.
- `Gate` holds requests on a channel. `NewIDP` registers the release in `t.Cleanup` after the server close, so the release runs first (cleanups run in reverse sequence).
- A handler never calls `t.Fatal`, `t.FailNow`, or `require`. A handler that finds a fault uses `t.Errorf`.

## 8. `internal/httpx/health`

| Remove | Where today |
|---|---|
| `JWKSProbe` interface and its comment | `health.go:54-59` |
| `Options.JWKS` | `health.go:70` |
| `run("jwtauth", c.opts.JWKS.Check)` | `health.go:161-163` |
| Comment text about JWKS | `health.go:5`, `:100`, `:122` |
| `fakeJWKSProbe`, `TestNew_NilJWKSIsAllowed` (TC-HLTH-03), `TestReady_DoesNotInvokeJWKSProbe` (TC-HLTH-08) | `health_test.go:28-32`, `:108-118`, `:192-` |
| The `JWKS` field in `baseOpts` | `health_test.go:68` |
| `TestDetails_OmitsJWKSWhenNil` (TC-HLTH-13) | `health_test.go:316-333` |

Change `TestDetails_AllHealthyComponents` (TC-HLTH-12, `health_test.go:293-313`): it expects the components `metastore`, `objectstore`, and `jwtauth`. After the change it expects only `metastore` and `objectstore`, and it asserts that `jwtauth` is absent.

TC-HLTH-08 asserted that `Ready` does not call JWKS. After the removal, the health package has no JWKS. TC-MIA-160 asserts the same fact at the HTTP level.

## 9. Dependencies

```bash
go get github.com/auth0/go-jwt-middleware/v3@v3.4.1
go mod tidy
make notices
```

After `go mod tidy`, `go.mod` must not contain `github.com/auth0/go-jwt-middleware/v2` or `gopkg.in/go-jose/go-jose.v2`. `github.com/lestrrat-go/jwx/v3` becomes a direct dependency, because `pkg/jwtauth` imports `jwk`. `golang.org/x/sync` is already direct. Run `make notices-check` and `make vuln`. `make vuln` fails on `main` today for other modules. Do not correct those advisories in this change (they are a separate change). Make sure that the change adds no new advisory.

## 10. Helm chart (`deployments/helm/opentams/`)

| File | Change |
|---|---|
| `values.yaml:60-72` | Replace `auth.internal` with the block of interface specification section 3. |
| `values.schema.json:84-105` | The schema of BR-MIA-83. |
| `templates/_helpers.tpl:119-126` | Remove the `fail` checks for `auth.internal`. Keep the `auth.external` checks. Add the helper `opentams.validateIssuers` (section 10.3) and call it from `opentams.validate` (BR-MIA-84). |
| `templates/_helpers.tpl:167-172` | Remove the `if .Values.auth.internal.enabled` block with the `AUTH_INTERNAL_*` entries from `opentams.env`. Keep the `AUTH_EXTERNAL_*` entries at `:164-165`. Do not add `AUTH_ISSUERS_FILE` to this helper: `gc-deployment.yaml` and `migrate-job.yaml` use it too. |
| `templates/auth-configmap.yaml` | New (section 10.1). |
| `templates/deployment.yaml` | Env, volume, mount, and annotation (section 10.2). |
| `templates/NOTES.txt:35-41` (the `if .Values.auth.internal.enabled` block, with its `else` and `end`) | One line for each issuer: `<name>: <issuerURL>`. |
| `examples/internal-client.yaml` | Use `auth.internal.issuers`. |
| `ci/full-values.yaml` | One list with two issuers. |
| `README.md:118-139`, `:205-208` | The list, the checklist and the caveat of interface specification section 10, and the section "Upgrading from one internal issuer". |
| `chart_test.go` | The tests of TC-MIA-170 to TC-MIA-179. |

### 10.1 `templates/auth-configmap.yaml`

```yaml
{{- if .Values.auth.internal.issuers }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ include "opentams.fullname" . }}-auth
  labels:
    {{- include "opentams.labels" . | nindent 4 }}
data:
  issuers.yaml: |
    {{- dict "internal" .Values.auth.internal.issuers | toYaml | nindent 4 }}
{{- end }}
```

### 10.2 `templates/deployment.yaml`

Pod annotations (today only `podAnnotations`, `:27-30`):

```yaml
      {{- if or .Values.podAnnotations .Values.auth.internal.issuers }}
      annotations:
        {{- with .Values.podAnnotations }}
        {{- toYaml . | nindent 8 }}
        {{- end }}
        {{- if .Values.auth.internal.issuers }}
        checksum/auth: {{ include (print $.Template.BasePath "/auth-configmap.yaml") . | sha256sum }}
        {{- end }}
      {{- end }}
```

Env, after the `opentams.env` include (`:68-69`):

```yaml
            {{- if .Values.auth.internal.issuers }}
            - name: AUTH_ISSUERS_FILE
              value: /etc/opentams/auth/issuers.yaml
            {{- end }}
```

Volume mount, before `extraVolumeMounts`:

```yaml
            {{- if .Values.auth.internal.issuers }}
            - name: auth
              mountPath: /etc/opentams/auth
              readOnly: true
            {{- end }}
```

Volume, before `extraVolumes`:

```yaml
        {{- if .Values.auth.internal.issuers }}
        - name: auth
          configMap:
            name: {{ include "opentams.fullname" . }}-auth
        {{- end }}
```

### 10.3 `opentams.validateIssuers` (`templates/_helpers.tpl`)

```
{{- define "opentams.validateIssuers" -}}
{{- $names := dict -}}
{{- $urls := dict -}}
{{- range $i, $e := .Values.auth.internal.issuers -}}
  {{- $p := printf "auth.internal.issuers[%d]" $i -}}
  {{- if hasKey $names $e.name -}}
    {{- fail (printf "%s: name %q duplicates issuers[%v]" $p $e.name (get $names $e.name)) -}}
  {{- end -}}
  {{- $_ := set $names $e.name $i -}}
  {{- if eq $e.name "external" -}}
    {{- fail (printf "%s: name \"external\" is reserved for the external issuer" $p) -}}
  {{- end -}}
  {{- $u := urlParse $e.issuerURL -}}
  {{- if or (not (has $u.scheme (list "http" "https"))) (eq $u.host "") (contains "?" $e.issuerURL) (contains "#" $e.issuerURL) -}}
    {{- fail (printf "%s: issuerURL must be an absolute http or https URL with no query or fragment, got %q" $p $e.issuerURL) -}}
  {{- end -}}
  {{- if or (not (hasPrefix (printf "%s://" $u.scheme) $e.issuerURL)) (not (regexMatch `^[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]+$` $e.issuerURL)) -}}
    {{- fail (printf "%s: issuerURL must have a lowercase scheme and only RFC 3986 URL characters, got %q" $p $e.issuerURL) -}}
  {{- end -}}
  {{- if hasKey $urls $e.issuerURL -}}
    {{- fail (printf "%s: issuerURL duplicates issuers[%v]" $p (get $urls $e.issuerURL)) -}}
  {{- end -}}
  {{- $_ := set $urls $e.issuerURL $i -}}
  {{- if and $.Values.auth.external.issuerURL (eq $e.issuerURL $.Values.auth.external.issuerURL) (eq $e.audience $.Values.auth.external.audience) -}}
    {{- fail (printf "%s: issuerURL and audience must not equal auth.external.issuerURL and auth.external.audience" $p) -}}
  {{- end -}}
{{- end -}}
{{- end -}}
```

Keep the exact texts of interface specification section 3.1. `dict` keys and `eq` compare strings exactly.

## 11. API description

`api/opentams-api-v1.yaml:34` and `:2456-2457` name `AUTH_INTERNAL_ISSUER_URL`. Change the text to name `AUTH_ISSUERS_FILE`. Add `503` with `Retry-After` to the description of the bearer scheme. Then:

```bash
make api-bundle && make api-gen && make api-check
```

`make api-check` passes on `main` (verified 2026-12-11). The warning in `AGENTS.md` about a known failure is stale. The change is a text change, so `gen/` changes only in the embedded spec. Do not edit `gen/` or `api/opentams-api-bundled.yaml` by hand.

## 12. Documents to change

These documents describe the current behaviour. Change them in the same pull request as the code (AGENTS.md: the code is the tie-breaker).

| Document | Lines today | Change |
|---|---|---|
| `docs/configuration.md` | `:66` | "fetches … at startup" is not true today and stays not true: the fetch is in the background (BR-MIA-56). |
| `docs/configuration.md` | `:68-70`, `:155` | Replace the `AUTH_INTERNAL_*` rows with `AUTH_ISSUERS_FILE`. Give the TTL limits and the meaning of the TTL (interface specification section 10, item 5). Remove the both-or-neither row. Add the file format and the upgrade section. |
| `docs/requirements.md` | `:11`, `:395-413` (REQ-SEC-01), `:488` (REQ-SEC-12), `:784-789`, `:820-839` (scope column), `:1068-1069` | Rewrite REQ-SEC-01 for N internal issuers. REQ-SEC-12 becomes implemented. In the scope column, `gc` and `migrate` no longer need `AUTH_*`. |
| `docs/conformance.md` | `:196-197` | The file, not the variables. |
| `docs/implementation-spec.md` | `:235`, `:253`, `:342` | The file, and the v3 library. |
| `docs/helm-chart-generation-spec.md` | `:6`, `:17`, `:39-45`, `:176-179`, `:316-324`, `:376-381`, `:468-520` | `auth.internal.issuers`, the ConfigMap, the checksum. |
| `docs/design/internal-auth/functional-design/business-rules.md` | BR-AUTH-02, -03, -04 | Point to BR-MIA-20 to BR-MIA-26. BR-AUTH-04 names `jwtauth.ErrInvalid`, which does not exist today. It exists after this change. |
| `docs/design/internal-auth/functional-design/business-logic-model.md` | Whole file | Point to this design. |
| `docs/design/pkg-jwtauth/functional-design/business-rules.md` | BR-JWT-03, -04, -07 | Routing by `iss` (BR-MIA-30), the cache (BR-MIA-40 to -56), the classes (BR-MIA-32). |
| `docs/design/pkg-jwtauth/nfr-requirements/tech-stack-decisions.md` | v2, go-jose | v3, jwx v3 (see [`../nfr-requirements/tech-stack-decisions.md`](../nfr-requirements/tech-stack-decisions.md)). |
| `docs/design/internal-config/functional-design/business-rules.md` | `:18`, `:21` | `Load(p Process)`, the scope table of BR-MIA-11. |
| `docs/design/internal-httpx-health/functional-design/business-rules.md` | BR-HLTH-02 rationale (`:29`), BR-HLTH-09 (`:59-60`), `:16`, `:44`, `:75`, `:91` | BR-HLTH-02: "JWKS failures surface per request as 401" becomes "as 401, or as 503 when no keys are usable (BR-MIA-53)". Mark BR-HLTH-09 as removed by BR-MIA-88. |
| `docs/design/internal-httpx-health/functional-design/business-logic-model.md` | `:23`, `:26`, `:35`, `:89` | Remove the JWKS probe. |
| `docs/design/internal-httpx-health/nfr-requirements/tech-stack-decisions.md` | `:19`, `:25` | Remove the JWKS probe. |
| `docs/design/internal-httpx-middleware/functional-design/functional-design.md` | Auth section | The error is passed through (BR-MIA-61), the metrics, the log fields. |
| `AGENTS.md` | "It currently fails, and the failure is known" | Stale: `make api-check` passes on `main`. Change the paragraph, or name it in the pull request for a separate change. |
| `docs/runbooks/auth.md` | New | Already written in this design change. |

## 13. Commands

| Command | Covers |
|---|---|
| `make test` | Unit tests, including `-race` (the `test` target) |
| `make integration` | Tests with Postgres and S3 (no new ones in this change) |
| `go test -tags=helm ./deployments/helm/...` (`make helm-test`) | Chart tests |
| `make perf` | `-tags=perf` budget tests (TC-MIA-190 to TC-MIA-193) |
| `go test -run '^$' -bench . -count 10 ./pkg/jwtauth/` | Benchmarks for `benchstat` (TC-MIA-194) |
| `make lint` | Zero findings |
| `make api-check`, `make notices-check`, `make vuln` | Sections 9 and 11 |
