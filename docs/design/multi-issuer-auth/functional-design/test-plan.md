---
unit: M6 internal/auth, pkg/jwtauth, internal/config, internal/httpx/middleware, Helm chart
stage: Functional Design
status: Complete
---

# Test Plan — multiple internal JWT issuers

## 0. Rules for these tests

- Write each test before its code. The test must first fail for the correct reason (AGENTS.md, CONTRIBUTING.md). For the middleware bug (TC-MIA-131), first record the current behaviour with the current signature `middleware.Auth(p)`: a stub provider that returns `apperror.New(apperror.ErrForbidden, "x")` gets 401 `unauthorized` "authentication failed", not 403. Write this as row 0 of TC-MIA-131 and see it fail. Then change the signature and write the rows with `*auth.Failure`.
- Name each test function `Test_TC_MIA_<NNN>_<Name>`, as `cmd/opentams/cmd_test.go` does for GC (`Test_TC_GC_123_HelpText`). Put the label in a comment above the function, for example `// TC-MIA-084: a kid miss does not block requests with a known kid`. The labels are local to this design (`docs/README.md`, "Identifier conventions").
- A table test can cover several rows. Each row is a subtest with `t.Run`.
- Levels:
  - **Unit**: no infrastructure. Runs with `make test` (`-race`). The fake IdP (F1) is a local `httptest` server, so it is unit level.
  - **Helm**: build tag `helm`, runs with `make helm-test`. Needs `helm` on `PATH`.
  - **Perf**: build tag `perf`, runs with `make perf`. No `-race`.
  - **Benchmark**: a `Benchmark*` function, run by hand for `benchstat`.
  - **Command**: a shell command in the pull request checklist.
  - **Review**: a reviewer examines a document against a list.
- In an HTTP handler of a fake server, and in a goroutine that a test starts, do not call `t.Fatal`, `t.FailNow`, or `require`. Use `t.Errorf` or send the error on a channel.
- Clocks. `WithClockForTest` (F2) controls only the cache state: `refreshAt`, `expiresAt`, `staleUntil`, and `cooldownUntil`. The wait (`maxWait`) and the fetch timeout use real timers, and `WithTimingsForTest` (F3) makes them short. Expiry of a token uses the real clock (logic model section 4.5). Thus make tokens with `exp` relative to `time.Now()`.
- The completeness rule: each rule `BR-MIA-*`, each requirement `NFR-MIA-*`, and each acceptance criterion `AC-MIA-*` has one or more tests. Section 12 gives the map. A change to a rule without a change to its tests is not complete.

### 0.1 Fixtures

| ID | Fixture | Value |
|---|---|---|
| F1 | Fake IdP | `jwtauthtest.NewIDP(t)` (logic model section 7). TLS. One RS256 key `k1` unless the test gives others. Discovery at `/.well-known/openid-configuration`, JWKS at `/jwks`. |
| F2 | Test clock | A struct with `Now()` and `Advance(d)`, start `2026-01-01T00:00:00Z`. Given with `WithClockForTest(clk.Now)`. |
| F3 | Short timings | `WithTimingsForTest(fetchTimeout: 1s, maxWait: 200ms, cooldown: 30s)` unless the test gives others. |
| F4 | Token | `idp.Sign("k1", claims, nil)` with `iss = idp.IssuerURL()`, `aud = "opentams"`, `sub = "svc-a"`, `exp = time.Now()+5m`, `iat = time.Now()`, header `alg = RS256`, `kid = k1`. |
| F5 | Issuers file | `writeIssuersFile(t, yaml string) string` writes to `t.TempDir()` and returns the path. |
| F6 | Valid environment | `setValidEnv(t, p config.Process)` sets the minimum variables for process `p` with `t.Setenv`, and `APP_ENV=production`. It clears each other variable that `Load` reads. |
| F7 | Log observer | `zaptest/observer` at level DEBUG. |
| F8 | Metrics | `prometheus.NewRegistry()`, and `prometheus/testutil` (`ToFloat64`, `CollectAndCount`). For names with the prefix, `metrics.New(metrics.WithNamespace("opentams"))` and `NamespacedRegisterer()`. |
| F9 | Helm render | `render(t, setArgs...)` and `lint(t, setArgs...)` of `chart_test.go`. |
| F10 | Two internal issuers | `cluster-a` (IdP A, subjects `["svc-a"]`) and `cluster-b` (IdP B, subjects `["svc-b"]`), audience `opentams`. External: IdP E, audience `opentams-ext`. |

### 0.2 Existing tests

The change breaks or replaces these tests of the current code. Change them in the same step as the code of their package (logic model, section 1). A test marked "Delete" has no value after the change, and the named TC-MIA tests cover its behaviour.

| File | Tests | Action | Covered by |
|---|---|---|---|
| `pkg/jwtauth/jwtauth_test.go` | TC-JWT-01 `TestValidate_SingleIssuerMatch` (`:49`), TC-JWT-11 `TestValidate_ValidatedClaimsSubject` (`:288`) | Delete | TC-MIA-051 |
| `pkg/jwtauth/jwtauth_test.go` | TC-JWT-02 `TestValidate_FallbackToSecondIssuer` (`:70`), TC-JWT-03 `TestValidate_StopsOnFirstMatch` (`:96`) | Delete. The sequential try of all issuers is removed (BR-MIA-30). | TC-MIA-044, TC-MIA-049, TC-MIA-050 |
| `pkg/jwtauth/jwtauth_test.go` | TC-JWT-04 `TestValidate_ExpiredToken` (`:121`) | Delete | TC-MIA-052, TC-MIA-053 |
| `pkg/jwtauth/jwtauth_test.go` | TC-JWT-05 `TestValidate_InvalidTokenFutureExp` (`:147`) | Delete. The result changes from `ErrNoMatch` to `ErrInvalid` (BR-MIA-37). | TC-MIA-054 |
| `pkg/jwtauth/jwtauth_test.go` | TC-JWT-06 `TestValidate_ZeroIssuers` (`:173`) | Delete | TC-MIA-042 |
| `pkg/jwtauth/jwtauth_test.go` | TC-JWT-07 `TestValidationError_Error` (`:190`) | Delete | TC-MIA-056 |
| `pkg/jwtauth/jwtauth_test.go` | TC-JWT-08 `TestIsExpiredToken` (`:200`) | Delete with `isExpiredToken`. The parse of the token (logic model, section 4.4) replaces it. | TC-MIA-048, TC-MIA-052 |
| `pkg/jwtauth/jwtauth_test.go` | TC-JWT-09 `TestNew_Success` (`:254`), TC-JWT-10 `TestNew_ValidatorError` (`:270`) | Delete. `namedValidator` and `newValidatorFn` are removed (logic model, section 4.1). | TC-MIA-040, TC-MIA-043 |
| `pkg/jwtauth/jwtauth_test.go` | TC-JWT-12 `TestValidate_UnknownResultType` (`:308`) | Delete. `Validate` reads the subject from the claims of jwx, so no result type exists to examine (logic model, section 4.5, step 5). | — |
| `internal/auth/auth_test.go` | TC-AUTH-01 to TC-AUTH-06 (`:29`, `:51`, `:73`, `:86`, `:99`, `:121`, `:143`, `:165`). They call `NewJWTProvider(mv, …)` with a stub validator and read `IssuerType`. | Delete | TC-MIA-110, TC-MIA-111, TC-MIA-112, TC-MIA-114 (row 4 covers TC-AUTH-02c), TC-MIA-117, TC-MIA-118, TC-MIA-120 |
| `internal/httpx/middleware/middleware_test.go` | TC-MW-AUTH-01 to TC-MW-AUTH-06 (`:42` to `:141`) | Keep. Change each `middleware.Auth(p)` (`:36`, `:70`, `:124`) to `middleware.Auth(p, nil)`. The expected status codes stay true: the stub returns `*apperror.AppError`, not `*auth.Failure`, so BR-MIA-61 gives 401. | TC-MIA-130 to TC-MIA-133 add the new behaviour |
| `internal/server/server_test.go` | `allowAllAuth` (`:94`) | Change `IssuerType: "test"` to `IssuerName: "test"`. | — |
| `internal/config/config_test.go` | `setRequiredEnv` (`:13-27`) | Remove the three `AUTH_INTERNAL_*` lines (`:24-26`). | — |
| `internal/config/config_test.go` | Each call `config.Load()` (37 calls) | Change to `config.Load(config.ProcessServe)`, or to the process of the test. | TC-MIA-021, TC-MIA-022 |
| `internal/config/config_test.go` | TC-CFG-16 `TestLoad_InternalAuthOptionalInProduction` (`:517`), TC-CFG-17 `TestLoad_InternalAuthBothOrNeither` (`:537`), TC-CFG-17b `TestLoad_InternalAuthRequiresAllowlist` (`:567`), TC-CFG-17c `TestLoad_InternalAllowedSubjectsParsing` (`:582`) | Delete. The variables are removed (BR-MIA-07). | TC-MIA-001, TC-MIA-002, TC-MIA-014, TC-MIA-019 |
| `cmd/opentams/gc_integration_test.go` (build tag `integration`) | `config.Load()` at `:90` and `:358` | Change to `config.Load(config.ProcessGC)`. `make test` does not compile this file. Run `make integration`. | TC-MIA-033 |
| `cmd/opentams/cmd_test.go` | `TestServeCmd_MissingConfig` (`:114`) | See TC-MIA-035. | TC-MIA-035 |
| `internal/httpx/health/health_test.go` | TC-HLTH-03, TC-HLTH-08, TC-HLTH-12, TC-HLTH-13, `fakeJWKSProbe`, `baseOpts` | See logic model, section 8. | TC-MIA-160, TC-MIA-161 |

## 1. Configuration (`internal/config`, unit)

**TC-MIA-001: A valid file with two entries loads.** Unit, `internal/config`.
- Given: F6 for serve. A file (F5) with the example of interface specification section 2.3. `AUTH_ISSUERS_FILE` = its path.
- When: `config.Load(config.ProcessServe)`.
- Then: no error. `AuthIssuersFile` = the path. `AuthInternalIssuers` has 2 entries, equal to the file, in file sequence.
- Rules: BR-MIA-01, BR-MIA-02.

**TC-MIA-002: Without `AUTH_ISSUERS_FILE`, there are no internal issuers.** Unit, `internal/config`.
- Given: F6 for serve. `AUTH_ISSUERS_FILE` not set. Second row: set to `""`.
- When: `Load(ProcessServe)`.
- Then: no error. `AuthInternalIssuers` is nil.
- Rules: BR-MIA-01.

**TC-MIA-003: A missing file is an access error with the path.** Unit, `internal/config`.
- Given: F6 for serve. `AUTH_ISSUERS_FILE=<tempdir>/nope.yaml`.
- When: `Load(ProcessServe)`.
- Then: the error contains `AUTH_ISSUERS_FILE: open <tempdir>/nope.yaml: no such file or directory`. `errors.Is(err, fs.ErrNotExist)` is true.
- Rules: BR-MIA-05.

**TC-MIA-004: A directory is an access error.** Unit, `internal/config`.
- Given: `AUTH_ISSUERS_FILE=<tempdir>`.
- Then: the error starts its line with `AUTH_ISSUERS_FILE: ` and contains the path. No rule error appears.
- Rules: BR-MIA-05.

**TC-MIA-005: A YAML syntax error keeps the line.** Unit, `internal/config`.
- Given: a file whose line 4 is `    audience: [opentams` (no `]`).
- Then: the error contains `AUTH_ISSUERS_FILE: ` and `line `. No rule error appears.
- Rules: BR-MIA-05.

**TC-MIA-006: Unknown keys are refused.** Unit, `internal/config`. Table:

| Row | Content | Error contains |
|---|---|---|
| top level | `issuers: []` | `field issuers not found` |
| entry | an entry with `audiences: [x]` | `field audiences not found` |
| wrong case | an entry with `issuerUrl:` in place of `issuerURL:` | `field issuerUrl not found` |
| external | `external: {}` next to `internal:` | `field external not found` |

- Then: each error starts with `AUTH_ISSUERS_FILE: ` and contains `line `.
- Rules: BR-MIA-03.

**TC-MIA-007: Two documents are refused.** Unit, `internal/config`.
- Given: a valid document, then `---`, then a second valid document.
- Then: the error is `AUTH_ISSUERS_FILE: the file must contain exactly one YAML document`.
- Rules: BR-MIA-03.

**TC-MIA-008: Zero entries are refused.** Unit, `internal/config`. Rows: an empty file, only a comment, `internal:`, and `internal: []`.
- Then: each error is `AUTH_ISSUERS_FILE: internal: at least one issuer is required`.
- Rules: BR-MIA-03, BR-MIA-04 (rule 1).

**TC-MIA-009: The name is a DNS label.** Unit, `internal/config`. Table of `name` values:

| Value | Result |
|---|---|
| `a`, `cluster-a`, `a1`, 63 × `a` | Accepted |
| `""` | `internal[0]: name: is required` |
| `A`, `a_b`, `-a`, `a-`, `a.b`, 64 × `a`, `_unmatched` | `internal[0] (<value>): name: must be a DNS label (…)` |

- Rules: BR-MIA-04 (rule 2).

**TC-MIA-010: A duplicate name names the first entry.** Unit, `internal/config`.
- Given: three entries. Entries 0 and 2 have the name `a`.
- Then: one name error: `AUTH_ISSUERS_FILE: internal[2] (a): name: duplicates internal[0]`.
- Rules: BR-MIA-04 (rule 3).

**TC-MIA-011: The issuer URL is absolute `http` or `https`.** Unit, `internal/config`. Rows:

| Value | Result |
|---|---|
| `https://oidc.example.com`, `http://idp:8080/realms/x`, `https://oidc.example.com/` | Accepted |
| `""` | `issuerURL: is required` |
| `oidc.example.com`, `ftp://x`, `https://`, `/path`, `://x`, `https://x/y?a=1`, `https://x/y?`, `https://x/y#`, `https://x/y#f` | `issuerURL: must be an absolute http or https URL with no query or fragment, got "<value>"` |

- Rules: BR-MIA-04 (rule 4).

**TC-MIA-012: Duplicate issuer URLs use an exact comparison.** Unit, `internal/config`.
- Given row 1: two entries with `https://a.example.com`. Row 2: `https://a.example.com` and `https://a.example.com/`.
- Then: row 1 gives `internal[1] (<n>): issuerURL: duplicates internal[0]`. Row 2 gives no error.
- Rules: BR-MIA-04 (rule 5).

**TC-MIA-013: The audience is required.** Unit, `internal/config`. Rows: `audience: ""`, and no `audience` key.
- Then: `internal[0] (<n>): audience: is required`.
- Rules: BR-MIA-04 (rule 6).

**TC-MIA-014: The subject list is not empty and has no empty item.** Unit, `internal/config`. Rows:

| `allowedSubjects` | Error |
|---|---|
| (key absent) | `allowedSubjects: at least one subject is required` |
| `[]` | same |
| `[""]` | `allowedSubjects[0]: must not be empty` |
| `["a", ""]` | `allowedSubjects[1]: must not be empty` |

- Rules: BR-MIA-04 (rule 7).

**TC-MIA-015: An entry equal to the external issuer is refused.** Unit, `internal/config`. Rows:

| External | Entry | Result |
|---|---|---|
| `https://e`, `aud1` | `https://e`, `aud1` | `issuerURL and audience: must not equal AUTH_EXTERNAL_ISSUER_URL and AUTH_EXTERNAL_AUDIENCE` |
| `https://e`, `aud1` | `https://e`, `aud2` | Accepted |
| `https://e`, `aud1` | `https://e/`, `aud1` | Accepted |
| not set (`APP_ENV=development`) | `https://e`, `aud1` | Accepted |

- Rules: BR-MIA-04 (rule 8), BR-MIA-08.

**TC-MIA-016: All rule errors come together, and a decode error stops the rules.** Unit, `internal/config`.
- Given row 1: entry 0 with an empty audience, entry 1 with an empty subject list. Row 2: an unknown key and an empty audience.
- Then: row 1 has both rule errors, each on its own line, each starting with `AUTH_ISSUERS_FILE: `. Row 2 has only the decode error.
- Rules: BR-MIA-05.

**TC-MIA-017: File errors join the other configuration errors.** Unit, `internal/config`.
- Given: F6 for serve, `DB_HOST=""`, and a file with an empty audience.
- Then: the error contains the `DB_HOST` error and the audience error.
- Rules: BR-MIA-05.

**TC-MIA-018: `Test_TC_MIA_018_IssuerNameCannotCollideWithUnmatchedSentinel`.** Unit, `internal/config`.
- Given: an entry with the name `auth.UnmatchedIssuer` (`_unmatched`). Import the constant. Do not copy the text.
- Then: the DNS-label error.
- Rules: BR-MIA-04 (rule 2), BR-MIA-76.

**TC-MIA-019: The old variables have no effect.** Unit, `internal/config`.
- Given: F6 for serve, no `AUTH_ISSUERS_FILE`. Row 1: `AUTH_INTERNAL_ISSUER_URL=https://i`, `AUTH_INTERNAL_AUDIENCE=a`, `AUTH_INTERNAL_ALLOWED_SUBJECTS=s`. Row 2: only `AUTH_INTERNAL_ISSUER_URL` (the old both-or-neither error case).
- Then: no error. `AuthInternalIssuers` is nil. The `Config` type has no field with `Internal` in its name other than `AuthInternalIssuers` (reflection).
- Rules: BR-MIA-07.

**TC-MIA-020: Development mode reads and examines the file.** Unit, `internal/config`.
- Given: `APP_ENV=development`, no `AUTH_EXTERNAL_*`. Row 1: a valid file. Row 2: a file with an empty audience.
- Then: row 1: no error, 1 entry. Row 2: the audience error.
- Rules: BR-MIA-08.

**TC-MIA-021: An unknown process is refused.** Unit, `internal/config`. Rows: `Process(0)`, `Process(99)`.
- Then: `config: unknown process 0`, `config: unknown process 99`.
- Rules: BR-MIA-10.

**TC-MIA-022: Each process examines only its groups.** Unit, `internal/config`. Table. Each row starts from F6 for the process, then sets one value that is not valid:

| Variable and bad value | `serve` | `gc` | `migrate` |
|---|---|---|---|
| `DB_POOL_MAX=0` | error | error | error |
| `LOG_LEVEL=loud` | error | error | error |
| `SERVER_PORT=0` | error | error | no error |
| `OBJECT_STORE_REGION=""` | error | error | no error |
| `OBJECT_STORE_PRESIGN_EXPIRY=10s` | error | error | no error |
| `SERVER_TLS_CERT_FILE=/x` (no key) | error | no error | no error |
| `IDEMPOTENCY_KEY_TTL=bad` | error | no error | no error |
| `AUTH_EXTERNAL_ISSUER_URL=""` | error | no error | no error |
| `AUTH_JWKS_TTL=10s` | error | no error | no error |
| `AUTH_ISSUERS_FILE=/nope` | error | no error | no error |
| `GC_BATCH_SIZE=0` | no error | error | no error |

- Then: "error" means the joined error names the variable. "no error" means `Load` returns nil.
- Rules: BR-MIA-11, BR-MIA-13.

**TC-MIA-023: Fields of an ignored group keep their zero value.** Unit, `internal/config`.
- Given: F6 for gc, plus `AUTH_JWKS_TTL=20m`, `AUTH_ISSUERS_FILE=<valid file>`, `IDEMPOTENCY_KEY_TTL=2h`.
- Then: `AuthJWKSTTL == 0`, `AuthIssuersFile == ""`, `AuthInternalIssuers == nil`, `IdempotencyKeyTTL == 0`. For migrate, also the object-store fields are zero.
- Rules: BR-MIA-11.

**TC-MIA-024: `AUTH_JWKS_TTL` limits.** Unit, `internal/config`. Rows:

| Value | Result |
|---|---|
| not set | `15m` |
| `30s`, `1h`, `15m` | Accepted |
| `29s` | `AUTH_JWKS_TTL: must be between 30s and 1h, got 29s` |
| `1h0m1s` | `… got 1h0m1s` |
| `15h` | `… got 15h0m0s` |

- Rules: BR-MIA-12.

**TC-MIA-025: `serve` in production needs the external issuer.** Unit, `internal/config`.
- Given: F6 for serve, `AUTH_EXTERNAL_ISSUER_URL=""`.
- Then: the current external-issuer error. Rows for gc and migrate with the same setting: no error.
- Rules: BR-MIA-13.

## 2. Commands (`cmd/opentams`, unit)

**TC-MIA-030: Development uses the dev provider.** Unit, `cmd/opentams`.
- Given: a `Config` with `AppEnv = "development"` and two internal issuers.
- When: `buildAuth(cfg, zap.NewNop(), prometheus.NewRegistry())`.
- Then: the result is `*auth.DevProvider`.
- Rules: BR-MIA-08.

**TC-MIA-031: An internal issuer named `external` stops the start.** Unit, `cmd/opentams`.
- Given: production `Config` with the external issuer on an F1 IdP and one internal entry named `external` (a second F1 IdP).
- When: `buildAuth(...)`.
- Then: the error text is `build JWT validator: jwtauth: duplicate issuer name "external"`. Both IdPs have 0 discovery hits and 0 JWKS hits (the constructor does not fetch).
- Rules: BR-MIA-24, BR-MIA-31.

**TC-MIA-032: The load log line.** Unit, `cmd/opentams`.
- Given: F7. Row 1: a `Config` with 2 internal issuers and `AuthIssuersFile=/etc/x.yaml`. Row 2: none.
- When: `logInternalIssuers(log, cfg)` (logic model section 3).
- Then: row 1: one INFO line `internal issuers loaded`, `path=/etc/x.yaml`, `count=2`, `issuers=[{name, issuerURL}, …]`, and no field contains a subject or an audience. Row 2: one INFO line `internal issuers: none configured`.
- Rules: BR-MIA-06.

**TC-MIA-033: `gc` does not read the authentication variables.** Unit, `cmd/opentams`.
- Given: `APP_ENV=production`, `DB_HOST=""`, `AUTH_JWKS_TTL=1s`, `AUTH_EXTERNAL_ISSUER_URL=""`.
- When: `newRootCmd()` with args `gc --once`.
- Then: the error names `DB_HOST`. It does not contain `AUTH_`.
- Rules: BR-MIA-10, BR-MIA-11.

**TC-MIA-034: `migrate` reads only the database and application groups.** Unit, `cmd/opentams`.
- Given: `APP_ENV=production`, `DB_HOST=""`, `OBJECT_STORE_REGION=""`, `GC_BATCH_SIZE=0`, `AUTH_EXTERNAL_ISSUER_URL=""`, `SERVER_PORT=0`.
- When: args `migrate version`. Repeat for `up`, `down 1`, `force 1`.
- Then: the error names `DB_HOST` and no other variable of the list.
- Rules: BR-MIA-10, BR-MIA-11.

**TC-MIA-035: `serve` without its required variables.** Unit, `cmd/opentams`. Replaces the list at `cmd_test.go:114`. TC-MIA-019 covers a configuration with only the old variables.
- Given: the list of `TestServeCmd_MissingConfig` with `AUTH_ISSUERS_FILE` in place of `AUTH_INTERNAL_*`.
- Then: `serve` returns an error (as today).
- Rules: BR-MIA-07, BR-MIA-10.

## 3. Validator: constructor, routing, and classes (`pkg/jwtauth`, unit)

**TC-MIA-040: Constructor errors.** Unit, `pkg/jwtauth`. Table, with the texts of interface specification section 8.3:

| Input | Error |
|---|---|
| `Name: ""` | `jwtauth: issuer name is required` |
| two issuers named `a` | `jwtauth: duplicate issuer name "a"` |
| `IssuerURL: nil`, `IssuerURL: &url.URL{}` | `jwtauth: issuer "a": issuer URL is required` |
| `Audience: nil` | `jwtauth: issuer "a": audience is required` |
| `Audience: []string{"x", ""}` | `jwtauth: issuer "a": audience must not be empty` |
| `Algorithm: "HS256"`, `"none"`, `"rs256"` | `jwtauth: issuer "a": algorithm "<alg>" is not supported` |
| `WithCacheTTL(0)`, `WithCacheTTL(-1s)`, `WithCacheTTL(5s)`, `WithCacheTTL(29s)`, `New(5s, …)` | `jwtauth: cache TTL must be at least 30s, got <value>` |
| `New(30s, …)` | success |
| `WithMetrics` twice on one registry | starts with `jwtauth: register metrics: ` |

- Rules: BR-MIA-31, BR-MIA-35, BR-MIA-39, BR-MIA-42, BR-MIA-77.

**TC-MIA-041: Each permitted algorithm verifies a token.** Unit, `pkg/jwtauth`. Run with `-race`.
- Given: for each of `RS256`, `RS384`, `RS512`, `PS256`, `PS384`, `PS512`, `ES256`, `ES384`, `ES512`, `EdDSA`: F1 with one key of that type, and an issuer with `Algorithm` = that value (`RS256` also with `""`).
- When: `Validate` of an F4 token signed with that key, from 8 goroutines at the same time.
- Then: each call returns `Subject = "svc-a"`. The race detector reports nothing.
- Rules: BR-MIA-35, BR-MIA-91. NFR-MIA-R5.

**TC-MIA-042: Zero issuers.** Unit, `pkg/jwtauth`.
- Given: `NewWithOptions(nil)`.
- Then: no constructor error. An F4 token gives `no_match`. `"abc"` gives `malformed`.
- Rules: BR-MIA-37.

**TC-MIA-043: `New` and `NewWithOptions` agree.** Unit, `pkg/jwtauth`.
- Given: F1. `New(time.Minute, cfg)` and `NewWithOptions([]IssuerConfig{cfg}, WithCacheTTL(time.Minute), WithHTTPClient(idp.Client()))`. (`New` uses the default client, so this row uses an F1 with `PlainHTTP()`.)
- Then: both accept the F4 token with the same `ValidatedToken`.
- Rules: BR-MIA-37.

**TC-MIA-044: A token goes only to the issuer of its `iss`.** Unit, `pkg/jwtauth`.
- Given: three F1 IdPs (A, B, C), three issuers in that sequence. No prefetch.
- When: `Validate` of a token from C.
- Then: success, `MatchedIssuer = "c"`. `JWKSHits` and `DiscoveryHits` of A and B are 0.
- Rules: BR-MIA-30. NFR-MIA-R1.

**TC-MIA-045: An unknown `iss` does no key work.** Unit, `pkg/jwtauth`.
- Given: two F1 IdPs, registered. A token signed by a third IdP that is not registered.
- Then: `ErrNoMatch`, `Issuer = ""`. No hits on the two IdPs.
- Rules: BR-MIA-30, BR-MIA-32. NFR-MIA-P4.

**TC-MIA-046: The `iss` comparison is exact.** Unit, `pkg/jwtauth`.
- Given: issuer URL `https://127.0.0.1:<port>`. A token with `iss` = the same URL plus `/`.
- Then: `ErrNoMatch`.
- Rules: BR-MIA-30.

**TC-MIA-047: A token without `iss` is `no_match`.** Unit, `pkg/jwtauth`. Rows: no `iss`, `"iss": ""`, and `"iss": null` (jwx reads `null` as absent).
- Then: `ErrNoMatch`. No hits.
- Rules: BR-MIA-32.

**TC-MIA-048: Malformed tokens.** Unit, `pkg/jwtauth`. Rows: `a.b`, `a.b.c.d`, a header that is not base64 (`%%%`), header `not-json`, header `null`, header `[]`, payload `null`, `"iss": 5`, `"kid": 5`, `"alg": 5`, `"alg": null`, `"alg": ""`, `"typ": 5`, and, in a token signed by F1, `"aud": null`, `"exp": null`, `"exp": true`, `"nbf": null`, `"iat": null`, and `"jti": 5`.
- Then: each gives `ErrMalformed`, `Issuer = ""`. No hits on F1 (0 discovery and 0 JWKS requests).
- Rules: BR-MIA-32. NFR-MIA-P4.

**TC-MIA-049: Three entries with one issuer URL.** Unit, `pkg/jwtauth`.
- Given: one F1 IdP. Issuers `x` (audience `aud-x`), `y` (audience `aud-y`), and `z` (audience `aud-z`), same URL. No prefetch.
- When: a token with `aud = aud-z`.
- Then: `MatchedIssuer = "z"`. F1 got 3 JWKS requests (one for each cache).
- Rules: BR-MIA-31, BR-MIA-34, BR-MIA-40.

**TC-MIA-050: The result rank of the candidates.** Unit, `pkg/jwtauth` (internal test of `higher`).
- Rows: every pair of the classes `keys_unavailable`, `unknown_kid`, `expired`, `invalid`, in both sequences, and a pair with the same class.
- Then: the higher class wins. For the same class, the first argument wins.
- Also: the fold of `higher` over four errors in the sequence `invalid` (`a`), `unknown_kid` (`b`), `keys_unavailable` (`c`), `unknown_kid` (`d`) gives `keys_unavailable` with `Issuer = "c"`. The fold over three `invalid` errors gives `Issuer` of the first.
- Rules: BR-MIA-34.

**TC-MIA-051: A valid token.** Unit, `pkg/jwtauth`.
- Then: `Subject = "svc-a"`, `MatchedIssuer = <name>`, `err == nil`.
- Rules: BR-MIA-37.

**TC-MIA-052: An expired token of a known issuer.** Unit, `pkg/jwtauth`. Rows:
  - F4 with `exp = time.Now()-1m`.
  - F4 with `"exp": "1"` (jwx reads a string with a number as a time).
  - F4 with `exp` an RFC 3339 string one minute in the past.
  - F4 with `exp = time.Now()-1m` and `aud = "other"`.
  - F4 with `exp = time.Now()-1m` and a signature that is not valid.
- Then: each gives `ErrExpired`, `Issuer = <name>`.
- Rules: BR-MIA-33, BR-MIA-92.

**TC-MIA-053: An expired token of an unknown issuer.** Unit, `pkg/jwtauth`.
- Given: a token from an IdP that is not registered, `exp` in the past.
- Then: `ErrNoMatch`.
- Rules: BR-MIA-33.

**TC-MIA-054: Wrong audience, bad signature, future `nbf`, future `iat`.** Unit, `pkg/jwtauth`. Rows:
  - `aud = "other"`.
  - `aud` absent.
  - Signed with a new RSA key that F1 does not publish, header `kid = k1`.
  - `nbf = time.Now()+5m`.
  - `iat = time.Now()+5m`.
  - Signature part empty (the token ends with `.`).
- Then: each gives `ErrInvalid`, `Issuer = <name>`. F1 has 1 JWKS hit in total (no kid miss).
- Rules: BR-MIA-32.

**TC-MIA-055: A wrong `alg` does no key work.** Unit, `pkg/jwtauth`.
- Given: F1, no prefetch. Row 1: header `alg = RS384` and `kid = "random"`. Row 2: a header without `alg`.
- Then: `ErrInvalid`. F1 has 0 hits.
- Rules: BR-MIA-38.

**TC-MIA-056: `ValidationError` fields.** Unit, `pkg/jwtauth`.
- Then: `(&ValidationError{Code: ErrInvalid}).Error()` is `jwtauth: validation failed: invalid`. `errors.As` to `*ValidationError` works on each error of this section. `RetryAfter` is 0 for each class other than `keys_unavailable`.
- Rules: BR-MIA-36, BR-MIA-37.

**TC-MIA-057: An issuer does not accept the audience or the algorithm of another issuer.** Unit, `pkg/jwtauth`.
- Given: two F1 IdPs. Issuer `a` (IdP A, audience `aud-a`, algorithm `RS256`). Issuer `b` (IdP B, audience `aud-b`, algorithm `ES256`). IdP A also publishes an ES256 key: `kES := idpA.AddKey("ES256")`. The ID is `k2`. Use the returned value.
- When:
  - Row 1: IdP A signs with `k1` (RS256): `iss` = A, `aud = aud-b`.
  - Row 2: IdP A signs with `kES` (ES256): `iss` = A, `aud = aud-a`.
  - Row 3 (control): IdP A signs with `k1`: `iss` = A, `aud = aud-a`.
- Then: rows 1 and 2 give `ErrInvalid` with `Issuer = "a"`. Row 3 gives `MatchedIssuer = "a"`. IdP B has 0 hits in all rows.
- Reason: this test fails if a later change puts all issuers in one check with flat audience and algorithm lists.
- Rules: BR-MIA-35, BR-MIA-38, BR-MIA-39.

**TC-MIA-058: The candidates of one token share one wait.** Unit, `pkg/jwtauth`.
- Given: one F1 IdP, cold, gate held. Three `IssuerConfig` values with this IdP URL: `a` (audience `aud-a`), `b` (audience `aud-b`), and `c` (audience `aud-c`). F3 with `maxWait = 500ms`.
- When: `Validate` of a token of the IdP.
- Then: `ErrKeysUnavailable` with `Issuer = "a"` and `RetryAfter = 5s`, in 500 ms to 900 ms. Without one shared deadline, the call takes 1.5 s or more (500 ms for each candidate).
- Rules: BR-MIA-31, BR-MIA-34, BR-MIA-51.

**TC-MIA-059: An issuer with two audiences.** Unit, `pkg/jwtauth`.
- Given: F1. Issuer `a` with the audiences `aud-1` and `aud-2`.
- Rows:
  - `aud = "aud-2"`: success.
  - `aud = ["other", "aud-1"]`: success.
  - `aud = ["other", "x"]`: `ErrInvalid`, `Issuer = "a"`.
  - `aud = []`: `ErrInvalid`, `Issuer = "a"`.
- Rules: BR-MIA-39.

**TC-MIA-060: The signature check uses the algorithm of the issuer, whatever `alg` the key has.** Unit, `pkg/jwtauth`.
- Given: F1 with a JWKS body from `SetJWKSBody` that has one key with `kid` `k1`. Issuer `a` with `RS256`. Each token has the header `{"alg":"RS256","kid":"k1"}`.
- Rows:
  - An RSA key without `alg`, a token signed with RS256 by that key: success.
  - An RSA key with `"alg": "PS256"`, a token signed with PS256 by that key: `ErrInvalid`, `Issuer = "a"`.
  - An `oct` key with `"alg": "HS256"`, a token signed with HMAC-SHA256 and that secret: `ErrInvalid`, `Issuer = "a"`.
  - An `oct` key without `alg`, the same HMAC token: `ErrInvalid`, `Issuer = "a"`.
- Rules: BR-MIA-35, BR-MIA-39, BR-MIA-91.

## 4. Key cache (`pkg/jwtauth`, unit)

All tests of this section use F1, F2, and F3 unless the test gives other values.

**TC-MIA-070: A cold cache fetches once and the request succeeds.** Unit.
- When: one `Validate` of F4.
- Then: success. F1: 1 discovery hit, 1 JWKS hit.
- Rules: BR-MIA-43, BR-MIA-50 (case 2), BR-MIA-51.

**TC-MIA-071: A fresh cache does not fetch.** Unit.
- When: 100 `Validate` calls. Advance the clock by 0.8 × TTL − 1s. 100 more calls.
- Then: all succeed. F1: 1 JWKS hit.
- Rules: BR-MIA-42.

**TC-MIA-072: Due keys answer at once and refresh in the background.** Unit.
- Given: a warm cache. Advance the clock by 0.8 × TTL + 1s (less than TTL). Hold the F1 gate.
- When: `Validate` of F4.
- Then: success within 100 ms, while the gate is held. F1 has 1 new JWKS request waiting. Release the gate. Within 2 s (`require.Eventually`), F1 has 2 JWKS hits in total.
- Rules: BR-MIA-42, BR-MIA-50 (case 3), BR-MIA-51.

**TC-MIA-073: Keys stop at 4 × TTL, and the ERROR line comes only after the wait.** Unit. Each row starts with a warm cache at T0 and no request after it.
- Row 1 (IdP fails): `idp.FailJWKS(500)`. Advance by 4 × TTL. Two `Validate` calls.
  - Then: both give `ErrKeysUnavailable` with `RetryAfter = 30s`. The first call made 1 new JWKS request (it failed). The second made none (cooldown). F7 has exactly one ERROR line `jwks keys expired` with `issuer`, `issuer_url`, `last_success` (the time of the warm fetch), and a `last_error` that is not empty. After `FailJWKS(0)` and a clock advance of 31 s, `Validate` succeeds. After 4 × TTL again with failures, a second `jwks keys expired` line appears.
- Row 2 (idle issuer, IdP healthy): advance by 8 × TTL. One `Validate`.
  - Then: success, after 1 new JWKS hit. F7 has no ERROR line `jwks keys expired`.
- Row 3 (IdP slow): hold the gate. Advance by 4 × TTL. One `Validate`.
  - Then: `ErrKeysUnavailable` with `RetryAfter = 5s`, after the wait of F3. F7 has one ERROR line `jwks keys expired` with `last_error = ""`.
- Row 4 (internal test of `reportExpired`, one line for each key set): publish a set with `k1`, report it twice: 1 line. Publish a failed fetch, report the current snapshot: still 1 line. Publish a new set with `k1`, report the first (replaced) snapshot: still 1 line. Report the new snapshot twice: 2 lines.
- Rules: BR-MIA-42, BR-MIA-48, BR-MIA-50 (case 2), BR-MIA-72.

**TC-MIA-074: Each fetch does discovery.** Unit.
- When: a warm fetch, then advance 31 s and a kid miss (a token with `kid = k2` after `idp.AddKey("")`).
- Then: F1 has 2 discovery hits and 2 JWKS hits.
- Rules: BR-MIA-43.

**TC-MIA-075: A discovery issuer mismatch is a fetch error.** Unit.
- Given: `idp.SetDiscoveryIssuer("https://other.example.com")`.
- When: `Validate`.
- Then: `ErrKeysUnavailable`. F7 has a WARN `jwks fetch failed` whose `error` contains `issuer mismatch`. F1 has 0 JWKS hits.
- Rules: BR-MIA-43, BR-MIA-72.

**TC-MIA-076: An `https` issuer with an `http` JWKS URL is a fetch error.** Unit.
- Given: F1 (TLS) whose discovery gives `jwks_uri = http://127.0.0.1:<port>/jwks`.
- Then: `ErrKeysUnavailable`. F1 has 0 JWKS hits.
- Rules: BR-MIA-43.

**TC-MIA-077: The fetch continues after the request stops waiting.** Unit.
- Given: cold cache. Hold the gate.
- When: `Validate`.
- Then: `ErrKeysUnavailable`, `RetryAfter = 5s`, in 200 ms to 1 s. Release the gate. `require.Eventually` (2 s): `Validate` succeeds. F1 has 1 JWKS hit in total.
- Second row: the request context is cancelled after 50 ms. Same result, and the call returns in less than 200 ms.
- Rules: BR-MIA-44, BR-MIA-47, BR-MIA-51, BR-MIA-53.

**TC-MIA-078: The fetch timeout.** Unit.
- Given: F3 with `fetchTimeout = 300ms`, `maxWait = 2s`. Hold the gate and never release it in the test body (release in cleanup).
- When: `Validate`.
- Then: `ErrKeysUnavailable` in 300 ms to 1.5 s, with `RetryAfter = 30s` (no fetch runs, cooldown). F7 WARN `error` contains `context deadline exceeded`.
- Rules: BR-MIA-44, BR-MIA-49, BR-MIA-53.

**TC-MIA-079: The default client uses a clone of the standard transport.** Unit (internal test).
- Then: the base transport of the default client is a `*http.Transport`. It is not the same pointer as `http.DefaultTransport`. Its `Proxy` is not nil. Its `TLSHandshakeTimeout` is 10 s.
- Rules: BR-MIA-45.

**TC-MIA-080: A JWKS body of more than 1 MiB fails.** Unit.
- Given: `idp.SetJWKSBody(<valid JWKS followed by 2 MiB of spaces>)`.
- Then: `ErrKeysUnavailable`. F7 WARN `error` contains `jwks: response body exceeds 1 MiB`.
- Rules: BR-MIA-45.

**TC-MIA-081: The body limit reads at most limit + 1 bytes.** Unit (internal test of `limitedBody`).
- Given: a source reader of 2 MiB that counts the bytes read. Row 2: a source of exactly 1 MiB.
- When: `io.ReadAll` of `limitedBody{limit: 1 << 20}`.
- Then: row 1: `errBodyTooLarge`, and the source gave at most `1<<20 + 1` bytes. Row 2: no error, 1 MiB returned.
- Rules: BR-MIA-45.

**TC-MIA-082: `WithHTTPClient` keeps the limit.** Unit.
- Given: `WithHTTPClient(idp.Client())` and the body of TC-MIA-080.
- Then: as TC-MIA-080. The client that the test gave is not changed (its `Transport` is the same pointer after the constructor).
- Rules: BR-MIA-45.

**TC-MIA-083: Concurrent requests on a cold cache share one fetch.** Unit.
- Given: F3 with `maxWait = 5s`. Hold the gate.
- When: 50 goroutines call `Validate`. Wait until F1 has 1 JWKS request waiting. Release the gate.
- Then: all 50 succeed. F1: 1 JWKS hit.
- Rules: BR-MIA-46, BR-MIA-47. NFR-MIA-R3.

**TC-MIA-084: A kid miss does not block requests with a known kid.** Unit.
- Given: warm cache with `k1`. Advance 31 s. `idp.AddKey("")` gives `k2`. F3 with `maxWait = 5s`. Hold the gate.
- When: 50 goroutines with `k2` tokens and 50 goroutines with `k1` tokens.
- Then: all `k1` calls succeed within 1 s, while the gate is held. Release the gate. All `k2` calls succeed. F1: exactly 1 new JWKS hit. No call returns an error.
- Rules: BR-MIA-41, BR-MIA-46, BR-MIA-50 (case 4), BR-MIA-51. NFR-MIA-R3.

**TC-MIA-085: A failed fetch keeps the old keys and does not extend them.** Unit.
- Given: warm cache at T0. `FailJWKS(500)`.
- When: `Validate` at T0 + TTL + 1s, at T0 + 3 × TTL, and at T0 + 4 × TTL.
- Then: the first call succeeds with the old keys after one failed fetch (case 5 of BR-MIA-50: `lastErr` is nil, so the request waits for the refresh, and the refresh fails). The second call succeeds at once with the old keys, and starts one fetch without a wait (`lastErr` is not nil). The third gives `ErrKeysUnavailable`.
- Rules: BR-MIA-42, BR-MIA-48, BR-MIA-53. NFR-MIA-R2.

**TC-MIA-086: An empty key set removes the keys.** Unit. F8 with `WithMetrics(reg, "auth")`.
- Row 1: warm cache with `k1`. `idp.SetJWKSBody({"keys":[]})`. Advance 0.8 × TTL + 1s. One `k1` request (it succeeds with the old keys and starts a fetch). Wait until F1 has one more JWKS hit and the fetch completed.
  - Then: the next `k1` request gives `ErrKeysUnavailable` with `RetryAfter = 30s` (no fetch runs, cooldown), not `ErrUnknownKID`. F7 has a WARN `jwks keys empty` and no ERROR `jwks keys expired`. `auth_jwks_fetch_total{result="success"}` increased by 1.
  - Then: `idp.SetJWKSBody(nil)` (the JWKS with `k1` again). Advance 31 s. A `k1` request succeeds after 1 new JWKS hit.
- Row 2: warm cache with `k1`. `idp.SetJWKSBody({"keys":[{"kty":"XYZ","kid":"u"}]})` (only a key type that jwx does not support). Advance TTL + 1s. One `k1` request.
  - Then: success with the old keys. F7 has a WARN `jwks fetch failed`. The fetch is a failure, and the old keys stay.
- Rules: BR-MIA-48.

**TC-MIA-087: Fetch results: failures, and the empty set.** Unit (internal test of `fetchKeys` and `publish`). Rows of the `fetch` function result:

| `fetch` returns | `lastErr` text |
|---|---|
| `nil, nil` | `jwks: fetch returned no keys` |
| `jwk.NewSet()` (zero keys), `nil` | no error: `publish` stores the empty set with `kids` empty and `lastErr` nil |
| `"x", nil` | `jwks: key provider returned string, want jwk.Set` |
| `nil, errors.New("boom")` | `jwks: fetch <issuerURL>: boom` |

- Also: `publish(nil, nil, nil, 0)` stores a snapshot with `lastErr` = `jwks: fetch returned no keys` and keeps the old set.
- Rules: BR-MIA-48, BR-MIA-54.

**TC-MIA-088: The cooldown after a success.** Unit.
- Given: warm cache at T0 (1 JWKS hit).
- When: a `kid = zz` token at T0 + 10s, at T0 + 20s, and at T0 + 31s.
- Then: the first two give `ErrUnknownKID` with no new hit. The third gives `ErrUnknownKID` after 1 new hit.
- Rules: BR-MIA-49, BR-MIA-50 (case 4), BR-MIA-53. NFR-MIA-R3.

**TC-MIA-089: The cooldown after a failure, and `Retry-After` 30.** Unit.
- Given: cold cache. `FailJWKS(500)`.
- When: `Validate`. Then 100 more calls at the same clock time. Then advance 31 s and `Validate`.
- Then: the first call gives `ErrKeysUnavailable` with `RetryAfter = 30s`, after 1 JWKS hit. The 100 calls give the same, with no new hit. After the advance, 1 new hit.
- Rules: BR-MIA-49, BR-MIA-53. NFR-MIA-R3, NFR-MIA-R7.

**TC-MIA-090: `Retry-After` 5 while a fetch runs.** Unit.
- Given: cold cache. Hold the gate. F3 with `maxWait = 100ms`.
- Then: `ErrKeysUnavailable`, `RetryAfter = 5s`.
- Also (internal test of `keys`, fetch function that blocks, `GOMAXPROCS(1)` so that the fetch goroutine does not start before `keys` returns, 20 times for each row): row 1, a deadline 1 s in the past; row 2, a cancelled `ctx` and a deadline 1 min in the future. Each call gives `ErrKeysUnavailable` with `RetryAfter = 5s`, not `30s`.
- Rules: BR-MIA-53.

**TC-MIA-091: The refresh examines the cooldown again.** Unit (internal test).
- Given: a cache whose snapshot has `cooldownUntil = now + 10s`.
- When: `refresh(ctx)` directly.
- Then: the `fetch` function is not called. The snapshot pointer does not change.
- Rules: BR-MIA-49.

**TC-MIA-092: A removed key fails only after the swap.** Unit.
- Given: warm cache with `k1`. `idp.RemoveKey("k1")`, `idp.AddKey("")` gives `k2`. Advance 31 s.
- When: a `k1` token, then a `k2` token (kid miss, fetch), then a `k1` token.
- Then: the first `k1` call succeeds (the swap did not occur). The `k2` call succeeds. The last `k1` call gives `ErrUnknownKID`.
- Rules: BR-MIA-41, BR-MIA-50 (case 4).

**TC-MIA-093: Swaps during validations have no data race.** Unit, `-race`.
- Given: warm cache with `k1`. F3 with `cooldown = 0`.
- When: one swapper goroutine loops: `idp.AddKey("ES256")` (an extra key, fast to make under `-race`), advance the clock by TTL + 1s, then wait until F1 has one more JWKS hit and the fetch published (at most 1 s for each wait). It stops when 6 fetches have completed, with an overall limit of 10 s. Do not advance the clock again before the fetch completes: four advances with no completed fetch make the keys expire. At the same time, 8 goroutines call `Validate` with `k1` tokens until the swapper stops, and call `runtime.Gosched()` once in each loop. A fixed 500 ms window starved the fetch goroutine at `GOMAXPROCS=1`.
- Then: no call returns an error. F1 has more than 5 JWKS hits. The race detector reports nothing.
- Rules: BR-MIA-41. NFR-MIA-R5.

**TC-MIA-094: A panic in the fetch is contained.** Unit.
- Given: `WithHTTPClient` with a `RoundTripper` that panics with `"boom"` for the path `/jwks` and forwards other requests to F1. F8 with `WithMetrics(reg, "auth")`.
- When: `Validate`. Then advance 31 s and `Validate`.
- Then: both give `ErrKeysUnavailable`. The test process is still running. `auth_jwks_fetch_total{result="panic"} = 2`. F7 has 2 ERROR lines `jwks fetch panicked` with `panic = boom` and a `stack` that contains `RoundTrip`. F7 has no WARN `jwks fetch failed`. The second call made a second fetch (the cooldown started after the panic).
- Rules: BR-MIA-54. NFR-MIA-R6.

**TC-MIA-095: `Cache-Control` has no effect.** Unit.
- Given: F1 sends `Cache-Control: max-age=1` and `Expires` in the past on discovery and JWKS.
- When: warm the cache. Advance 10 s. Do 10 `Validate` calls.
- Then: F1 has 1 JWKS hit.
- Rules: BR-MIA-55.

**TC-MIA-096: `Prefetch` returns at once and fetches once for each issuer.** Unit.
- Given: two F1 IdPs, both gates held.
- When: `Prefetch(context.Background())`.
- Then: it returns in less than 100 ms. Each IdP has 1 JWKS request waiting. A `Validate` for IdP A (F3 `maxWait = 5s`) started now joins: after the release of A, it succeeds, and A has 1 JWKS hit in total.
- Rules: BR-MIA-56.

**TC-MIA-097: A token without `kid`.** Unit. Rows:

| Set | Token | Result | New fetches |
|---|---|---|---|
| one key `k1` | signed by `k1`, no `kid` | success | 0 |
| keys `k1`, `k2` | signed by `k1`, no `kid` | `ErrInvalid` | 0 |
| keys `k1`, `k2`, advance 31 s | signed by `k1`, no `kid` | `ErrInvalid` | 0 |
| one key `k1` | signed by `k1`, `"kid": ""` | `ErrUnknownKID` | 0 (cooldown) |
| one key `k1`, advance 31 s | signed by `k1`, `"kid": null` | `ErrUnknownKID` | 1 (kid miss) |

- Rules: BR-MIA-52.

**TC-MIA-098: A slow IdP does not delay another issuer.** Unit.
- Given: IdP A, cold, gate held, F3 `maxWait = 5s`. IdP B, warm.
- When: a goroutine calls `Validate` for A. Then the test calls `Validate` for B.
- Then: the B call succeeds in less than 100 ms, while A still waits.
- Rules: BR-MIA-30, BR-MIA-40. NFR-MIA-R1, NFR-MIA-P5.

**TC-MIA-099: Stale keys wait for a refresh.** Unit. Each row starts with a warm cache with `k1` at T0, no request after it, and then the clock at T0 + TTL + 1s.

| Row | Given | Token | Then |
|---|---|---|---|
| 1 | `idp.RemoveKey("k1")`, `k2 := idp.AddKey("")` | `k1` | `ErrUnknownKID`, after 1 new JWKS hit. A removed key stops at once on an idle issuer, while the IdP is healthy. |
| 2 | Same as row 1 | `k2` | Success, after 1 new JWKS hit. |
| 3 | Hold the gate | `k1` | Success with the old keys in 200 ms to 1 s (the `maxWait` of F3). F1 has 1 JWKS request waiting. |
| 4 | `idp.FailJWKS(500)` | `k1` | Success with the old keys, after 1 new JWKS request (failed). F7 has a WARN `jwks fetch failed` and no ERROR. |
| 5 | `idp.FailJWKS(500)`. One `Validate` (it fails the fetch and starts the cooldown). Then a second `Validate` at the same clock time. | `k1` | The second call succeeds with the old keys in less than 50 ms, with no new JWKS request. |
| 6 | `idp.FailJWKS(500)`. One `Validate` (the fetch fails, and `lastErr` is set). Then `idp.FailJWKS(0)`, `idp.RemoveKey("k1")`, `k2 := idp.AddKey("")`. Advance the clock by 31 s (past the cooldown). Hold the gate. | `k1` | Success with the old keys in less than 50 ms (no wait after a failed fetch). F1 has 1 JWKS request waiting (the request started a fetch and did not wait for it). |
| 7 | Continue row 6: release the gate. `require.Eventually` (2 s): the fetch completed (F1 JWKS hits increased by 1). | `k1` | `ErrUnknownKID`. The trust in a removed key ends with the next successful fetch. |

- Rules: BR-MIA-42, BR-MIA-50 (case 5), BR-MIA-51, BR-MIA-53. NFR-MIA-R2.

## 5. Validator logs and metrics (`pkg/jwtauth`, unit)

**TC-MIA-100: Fetch metrics.** Unit.
- Given: F8 with `WithMetrics(reg, "auth")`, issuers `a` and `b`.
- Then, before any fetch: `auth_jwks_last_success_timestamp_seconds{issuer="a"} = 0` and the same for `b`. `auth_jwks_fetch_total{issuer="a",result="success"}`, `result="error"`, and `result="panic"` exist with the value 0, and the same for `b` (`testutil.CollectAndCount` gives 6 series).
- After one success for `a`: `auth_jwks_fetch_total{issuer="a",result="success"} = 1`, the histogram `auth_jwks_fetch_duration_seconds{issuer="a"}` has count 1, the gauge equals the Unix time of the test clock.
- After one failure for `b`: `result="error"} = 1`, histogram count 1, gauge still 0.
- The histogram buckets are those of interface specification section 6.
- Rules: BR-MIA-77, BR-MIA-78.

**TC-MIA-101: The level of `jwks keys updated`.** Unit.
- Steps: the first fetch (`k1`). Advance 31 s and do a kid-miss fetch with the same set. `idp.AddKey("")` (`k2`), advance 31 s, and do a kid-miss fetch.
- Then: F7 has these lines in sequence: INFO with `kids = ["k1"]`, DEBUG with `kids = ["k1"]`, and INFO with `kids = ["k1","k2"]`.
- Rules: BR-MIA-72.

**TC-MIA-102: The fetch error in the log is cut at 1,024 bytes.** Unit.
- Given: F1 discovery answers 500 with a body of 5,000 `x` characters.
- Then: F7 WARN `jwks fetch failed` with `issuer`, `issuer_url`, `duration_ms`, and `error` of exactly 1,024 bytes plus `...(truncated)`. A row with a short error (status 404, empty body) has no `...(truncated)`.
- Rules: BR-MIA-72.

**TC-MIA-103: The metric name without a subsystem.** Unit.
- Given: `WithMetrics(reg, "")`.
- Then: the registry has `jwks_fetch_total`, `jwks_fetch_duration_seconds`, `jwks_last_success_timestamp_seconds`.
- Rules: BR-MIA-77.

**TC-MIA-104: The example compiles and runs.** Unit.
- `ExampleNewWithOptions` in `example_test.go` makes a validator for one issuer. It has an `// Output:` comment, so `go test` runs it.
- Rules: NFR-MIA-U6.

## 6. Provider (`internal/auth`, unit)

These tests use F10 and `auth.Config{HTTPClient: <a client that trusts the three IdPs>}`. Use one `httptest` TLS certificate pool for the three IdPs, or give each IdP the same client (`jwtauthtest` option `SharedClient`).

**TC-MIA-110: The external issuer accepts each subject.** Unit.
- Then: a token from IdP E with `sub = anything` gives `Principal{Subject: "anything", IssuerName: "external"}`.
- Rules: BR-MIA-21, BR-MIA-25.

**TC-MIA-111: An internal issuer accepts an allowed subject.** Unit.
- Then: IdP A, `sub = svc-a` gives `Principal{Subject: "svc-a", IssuerName: "cluster-a"}`.
- Rules: BR-MIA-20, BR-MIA-21. AC-MIA-01.

**TC-MIA-112: An internal issuer refuses another subject.** Unit.
- Given: IdP A, `sub = svc-x`.
- Then: `*auth.Failure` with `Outcome = not_allowed`, `Issuer = cluster-a`, `Subject = svc-x`. `AppErr.Code = forbidden`, status 403, detail `subject "svc-x" is not permitted for issuer "<URL of A>"`.
- Rules: BR-MIA-21, BR-MIA-26, BR-MIA-63.

**TC-MIA-113: Each allowlist applies only to its issuer.** Unit.
- Given: IdP B signs `sub = svc-a` (allowed only on A).
- Then: `not_allowed`, `Issuer = cluster-b`.
- Rules: BR-MIA-22. AC-MIA-02.

**TC-MIA-114: The subject comparison is exact.** Unit. Row 1: `SVC-A`. Row 2: `svc-a ` (trailing space). Row 3: allowlist `["system:serviceaccount:*"]` and `sub = system:serviceaccount:x`. Row 4: a token with `sub = ""` (and a row with no `sub` claim).
- Then: each gives `not_allowed`.
- Rules: BR-MIA-22.

**TC-MIA-115: An internal issuer with no subjects refuses each token.** Unit.
- Given: `InternalIssuer{AllowedSubjects: nil}` (the config rules prevent this, but the provider must still fail closed).
- Then: each token of that issuer gives `not_allowed`.
- Rules: BR-MIA-21. NFR-MIA-R7.

**TC-MIA-116: An internal issuer named `external` is refused.** Unit.
- Then: `NewJWTProvider` returns `jwtauth: duplicate issuer name "external"`.
- Rules: BR-MIA-23, BR-MIA-24.

**TC-MIA-117: Each validator class maps to one outcome.** Unit. Table with real tokens:

| Token | Outcome | Code | Status | Detail |
|---|---|---|---|---|
| `"abc"` | `malformed` | `unauthorized` | 401 | `token is not valid` |
| unknown `iss` | `unknown_issuer` | `unauthorized` | 401 | `token is not valid` |
| wrong `aud` | `invalid` | `unauthorized` | 401 | `token is not valid` |
| `kid = zz` (warm cache) | `unknown_kid` | `unauthorized` | 401 | `token is not valid` |
| expired | `expired` | `token-expired` | 401 | `token has expired` |
| IdP A failing, cold | `keys_unavailable` | `dependency-unavailable` | 503 | `signing keys for the token issuer are not available` |

- Then: `Failure.Issuer` is `""` for rows 1 and 2, `cluster-a` for the others. `RetryAfter` is `30s` for the last row, 0 for the others.
- Rules: BR-MIA-25, BR-MIA-26, BR-MIA-92.

**TC-MIA-118: An error that is not a `ValidationError` is `invalid`.** Unit (internal test, with `JWTProvider{v: stub}`, where `stub.Validate` returns `errors.New("x")`).
- Then: `Outcome = invalid`, 401 `unauthorized`, `token is not valid`.
- Rules: BR-MIA-25.

**TC-MIA-119: `Failure` unwraps to the `AppError`.** Unit.
- Then: `errors.As(failure, &appErr)` is true, and `appErr == failure.AppErr`.
- Row: a `Failure` with `Outcome: invalid` and a nil `AppErr`. `Error()` gives `auth: invalid` and does not panic. `errors.Unwrap` gives `nil`, and `errors.As(failure, &appErr)` is false.
- Rules: BR-MIA-26.

**TC-MIA-120: The dev provider.** Unit.
- Then: `DevProvider.Authenticate` gives `Principal{Subject: "dev", IssuerName: "dev"}`. The type `Principal` has no field `IssuerType` (reflection). `dev` is the `issuer` label value of a successful request in development mode (BR-MIA-78).
- Rules: BR-MIA-20, BR-MIA-78.

**TC-MIA-121: The request counter.** Unit.
- Given: F8 namespaced registry. `m, _ := auth.NewMetrics(reg.NamespacedRegisterer())`.
- When: `m.Observe("", "missing_token")`, `m.Observe("cluster-a", "ok")`. Also `(*auth.Metrics)(nil).Observe("x", "ok")`.
- Then: `opentams_auth_requests_total{issuer="_unmatched",outcome="missing_token"} = 1` and `{issuer="cluster-a",outcome="ok"} = 1`. The nil call does not panic.
- Rules: BR-MIA-76.

**TC-MIA-122: The provider passes `Prefetch` to the validator.** Unit.
- Given: F10 with all gates held.
- When: `p.Prefetch(ctx)`.
- Then: it returns in less than 100 ms. Each of the three IdPs has 1 JWKS request waiting.
- Rules: BR-MIA-56.

**TC-MIA-123: One constructor for validator and allowlists.** Unit.
- Then: `JWTProvider` has no exported field (reflection), and `NewJWTProvider` is the only exported function that returns `*JWTProvider` (compile-time: the test file uses only `NewJWTProvider`).
- Rules: BR-MIA-23.

## 7. HTTP middleware and server (`internal/httpx/middleware`, `internal/server`, unit)

These tests use a gin engine with `httplog.Middleware(F7 logger)`, `middleware.ErrorHandler()`, `middleware.Auth(provider, metrics)`, and one route that answers 200. "Stub provider" is a type that implements `auth.Provider` and returns a fixed value.

**TC-MIA-130: Without a bearer token, 401 and no provider call.** Unit. Rows: no header, `Basic abc`, and `Bearer ` (empty).
- Then: 401, `type` ends with `/unauthorized`, detail `missing or malformed Authorization header`. The stub provider was not called. Counter `{issuer="_unmatched",outcome="missing_token"}` increases by 1. Log field `auth_failure = missing_token`.
- Rules: BR-MIA-60.

**TC-MIA-131: The provider error reaches the client.** Unit. Table with a stub provider that returns `*auth.Failure` for each outcome of interface specification section 4.
- Then: status, `type`, `title`, and `detail` equal that table. `Content-Type` is `application/problem+json`.
- Against the current code, the rows `not_allowed`, `expired`, and `keys_unavailable` get 401 `unauthorized` "authentication failed". Record this before the correction.
- Rules: BR-MIA-61. AC-MIA-08.

**TC-MIA-132: `Retry-After` only for missing keys.** Unit. Rows: `keys_unavailable` with 5 s, `keys_unavailable` with 30 s, and each other outcome.
- Then: in the same sequence, header `Retry-After: 5`, header `Retry-After: 30`, and no `Retry-After` header.
- Rules: BR-MIA-62.

**TC-MIA-133: A provider error that is not a `Failure`.** Unit.
- Given: rows: stub returns `errors.New("x")`; stub returns `apperror.New(apperror.ErrForbidden, "x")`; stub returns `&auth.Failure{Outcome: auth.OutcomeKeysUnavailable, Issuer: "a", RetryAfter: 5 * time.Second}` with a nil `AppErr`.
- Then: each row gives 401 `unauthorized`, detail `token is not valid`, counter `{issuer="_unmatched",outcome="invalid"}`, log `auth_failure = invalid`, and no `Retry-After` header. The row with a nil `AppErr` does not panic.
- Rules: BR-MIA-61.

**TC-MIA-134: The 403 body from a real provider.** Unit.
- Given: F10 with a real `JWTProvider`. IdP A token with `sub = system:serviceaccount:media:writer`.
- Then: 403 and the body of interface specification section 4, with the URL of IdP A.
- Rules: BR-MIA-63. AC-MIA-02.

**TC-MIA-135: Request log fields.** Unit. Rows for `ok`, `not_allowed`, and each other failure.
- Then: the access-log line (F7) has exactly the fields of BR-MIA-70 for the row, with the values of the stub. For `ok`: `auth_subject`, `auth_issuer`, and no `auth_failure`.
- Rules: BR-MIA-70, BR-MIA-71. AC-MIA-10.

**TC-MIA-136: No token and no unverified claim in the logs.** Unit.
- Given: F10 with a real provider. Tokens for each failure class except `not_allowed`, each with `sub = leak-sub-<n>` and, for the unknown-issuer row, `iss = https://leak-iss.example.com`.
- Then: no F7 entry (any level, any field) contains the raw token, `leak-sub-`, or `leak-iss`.
- Rules: BR-MIA-70.

**TC-MIA-137: Metric labels for each outcome.** Unit. Rows of BR-MIA-76.
- Then: after one request for each row, `opentams_auth_requests_total` has exactly one series for each row, with the `issuer` value of the table. The set of `outcome` values seen in the test is `ok` and the 8 values of BR-MIA-71.
- Rules: BR-MIA-71, BR-MIA-76, BR-MIA-78. AC-MIA-09.

**TC-MIA-138: The server works with and without auth metrics.** Unit, `internal/server`.
- Given: the current server test setup. Row 1: `Deps.AuthMetrics = nil`. Row 2: a real `*auth.Metrics`.
- Then: `server.New` returns no error. A request without a token gets 401. In row 2 the counter increases.
- Rules: BR-MIA-76.

## 8. Health (`internal/httpx/health`, `internal/server`, unit)

**TC-MIA-160: Readiness does not depend on the IdPs.** Unit, `internal/server`.
- Given: a server with fake DB and object probes that pass, and a real `JWTProvider` whose IdP is stopped (`idp.Close()` before the start).
- Then: `GET /readyz` gives 200. `GET /healthz` gives 200.
- Rules: BR-MIA-57.

**TC-MIA-161: `/health/details` has two components.** Unit, `internal/httpx/health`.
- Then: `Details` returns `components` with exactly the keys `metastore` and `objectstore`. `health.Options` has no field `JWKS` (reflection).
- Rules: BR-MIA-88.

## 9. Helm chart (`deployments/helm/opentams`, helm)

"Two issuers" means `--set` values for `auth.internal.issuers[0]` (`cluster-a`, `https://a.example.com`, `opentams`, `["svc-a"]`) and `[1]` (`cluster-b`, `https://b.example.com`, `opentams`, `["svc-b","svc-c"]`).

**TC-MIA-170: The default render has no internal authentication objects.** Helm.
- Then: no ConfigMap `rel-opentams-auth`. No container in any object has the env `AUTH_ISSUERS_FILE` or a name that starts with `AUTH_INTERNAL_`. No volume `auth`. No pod annotation `checksum/auth`.
- Rules: BR-MIA-80, BR-MIA-81, BR-MIA-82.

**TC-MIA-171: The ConfigMap holds the list.** Helm.
- Given: two issuers.
- Then: ConfigMap `rel-opentams-auth` has `data["issuers.yaml"]`. Decoded, it equals `{"internal": [<the two entries with the four keys>]}`.
- Rules: BR-MIA-81.

**TC-MIA-172: The rendered file passes the application loader.** Helm.
- Given: the `issuers.yaml` of TC-MIA-171, written to `t.TempDir()`. The minimum serve environment (as F6), with `AUTH_ISSUERS_FILE` = that path.
- When: `config.Load(config.ProcessServe)` (the chart test package can import `internal/config`, because it is in the same module).
- Then: no error. 2 issuers, equal to the values.
- Rules: BR-MIA-02, BR-MIA-81. AC-MIA-01.

**TC-MIA-173: Only the serve Deployment mounts the file.** Helm.
- Given: two issuers.
- Then: Deployment `rel-opentams`: env `AUTH_ISSUERS_FILE=/etc/opentams/auth/issuers.yaml`, volume `auth` from ConfigMap `rel-opentams-auth`, and mount `/etc/opentams/auth` with `readOnly: true`. Deployment `rel-opentams-gc` and the migrate Job: no `AUTH_ISSUERS_FILE`, no volume `auth`.
- Rules: BR-MIA-82.

**TC-MIA-174: The checksum changes with the list.** Helm.
- Given: render 1 with two issuers, render 2 with `svc-d` added to `cluster-b`, and render 3 equal to render 1.
- Then: `checksum/auth` is present on the serve pod template, is 64 hex characters, differs between 1 and 2, and is equal in 1 and 3. The gc pod template has no `checksum/auth`.
- Rules: BR-MIA-82. AC-MIA-13.

**TC-MIA-175: `podAnnotations` stay.** Helm.
- Given: two issuers and `podAnnotations.foo=bar`.
- Then: the serve pod template has both `foo: bar` and `checksum/auth`. Row 2 without issuers: only `foo: bar`.
- Rules: BR-MIA-82.

**TC-MIA-176: The schema refuses bad entries.** Helm (`lint`). Rows: no `name`, `name=Cluster_A`, an extra key `issuers[0].audiences[0]=x`, no `allowedSubjects`, `allowedSubjects[0]=""`, `audience=""`, and `issuerURL=""`.
- Then: each `helm lint` gives an error (the values schema stops lint). Two issuers: no error.
- Rules: BR-MIA-83.

**TC-MIA-177: Old keys do not stop the render.** Helm.
- Given: `auth.internal.enabled=true`, `auth.internal.issuerURL=https://x`, no `issuers`.
- Then: `helm lint` passes. The render has no `AUTH_INTERNAL_*` env and no ConfigMap `-auth`.
- Rules: BR-MIA-07, BR-MIA-83.

**TC-MIA-178: The templates refuse the rules across entries.** Helm (`render`). `helm lint` does not refuse these rows: in lint mode Helm replaces `fail` with an INFO log line and exits 0. Each row sets `auth.external.issuerURL=https://e.example.com` and `auth.external.audience=ext`. Rows:

| Issuers | Result |
|---|---|
| `a` and `a` (same name, different URLs) | `auth.internal.issuers[1]: name "a" duplicates issuers[0]` |
| `a` and `b` with the same `issuerURL` | `auth.internal.issuers[1]: issuerURL duplicates issuers[0]` |
| name `external` | `auth.internal.issuers[0]: name "external" is reserved for the external issuer` |
| `issuerURL=https://e.example.com`, `audience=ext` | `auth.internal.issuers[0]: issuerURL and audience must not equal auth.external.issuerURL and auth.external.audience` |
| `issuerURL` = `ftp://x`, `https://`, `/path`, `https://x/y?a=1`, `https://x/y?`, `https://x/y#f` | `auth.internal.issuers[0]: issuerURL must be an absolute http or https URL with no query or fragment, got "<value>"` |
| `issuerURL` = `://x`, `https://a b` | an error that contains `unable to parse url:` |
| `issuerURL` = `HTTPS://x.example.com`, `Https://x.example.com`, `https://x/a b`, `https://x/é`, `https://x/a<b`, `https://x/a\|b` | `auth.internal.issuers[0]: issuerURL must have a lowercase scheme and only RFC 3986 URL characters, got "<value>"` |
| Control: `issuerURL` = `https://x/%41`, `https://x/%7Euser`, `https://x/a!b`, `https://x/(a)`, `https://IDP.example.com/id/ABC` | success (Go does not change them) |
| Control: `issuerURL=https://e.example.com`, `audience=other` | success |
| Control: `https://a.example.com` and `https://a.example.com/` | success (exact comparison) |
| Control: `app.env=development`, `auth.external.issuerURL=""`, `auth.external.audience=""`, one entry with `issuerURL=https://e.example.com` and `audience=ext` | success (the rule-8 check applies only when `auth.external.issuerURL` is set) |

- Also: with two valid issuers, `templates/_helpers.tpl` contains no text `auth.internal.enabled` (file read in the test).
- Rules: BR-MIA-84.

**TC-MIA-179: Notes, example, and CI values.** Helm.
- Then: `renderNotes` with two issuers contains `cluster-a: https://a.example.com` and `cluster-b: https://b.example.com`.
- `helm lint` passes with `--values ci/full-values.yaml`, and `ci/full-values.yaml` has two internal issuers. The `lint` helper of F9 adds only `--set` arguments today (`chart_test.go:73-85`). Add a helper `lintValues(t, valuesFile, setArgs...)` that adds `--values <valuesFile>` after the default values.
- `examples/internal-client.yaml` is a Kubernetes manifest, not a values file (its first line says "NOT rendered by Helm"), so `helm lint` cannot examine it. The test reads the file as text: its comment block contains `auth.internal.issuers` and does not contain `auth.internal.enabled`.
- Rules: BR-MIA-85.

**TC-MIA-180: The chart and the application agree.** Helm (`chart_test.go` imports `internal/config` and `pkg/jwtauth`, as TC-MIA-172 does). Table of issuer lists, each with an external issuer `https://e.example.com` and audience `ext`:
- For each row of TC-MIA-178 that the chart refuses: the application refuses it too. Write the list as an issuers file and call `config.Load(config.ProcessServe)` with `AUTH_ISSUERS_FILE`, `AUTH_EXTERNAL_ISSUER_URL`, and `AUTH_EXTERNAL_AUDIENCE`. For the name `external`, `config.Load` succeeds, and `jwtauth.New` with the external issuer and the entries gives `duplicate issuer name "external"` (BR-MIA-24).
- For each control row of TC-MIA-178: both accept it.
- The rows of TC-MIA-178 with a scheme in uppercase or a character outside RFC 3986 (`HTTPS://x.example.com`, `https://x/a b`, `https://x/é`, `https://x/a<b`): both refuse them. The controls `https://x/%41`, `https://x/%7Euser`, `https://x/a!b`, `https://x/(a)`: both accept them.
- Known gap, asserted so that a change is visible: `issuerURL=https://a!b@x.example.com` (a userinfo part) passes the chart, and `config.Load` refuses it (BR-MIA-04 rule 4). The test name says "known gap".
- Rules: BR-MIA-04, BR-MIA-24, BR-MIA-83, BR-MIA-84. NFR-MIA-U3.

## 10. Performance (`internal/auth`, `pkg/jwtauth`)

`internal/perftest` is in `internal/`, so the budget tests are in `internal/auth` (`auth_perf_test.go`, tag `perf`). They use `perftest.P99` and `perftest.EnvOverrideMS`.

**TC-MIA-190: Warm authentication p99 is less than 1 ms.** Perf, `internal/auth`.
- Given: F10 extended to 50 internal issuers (50 F1 IdPs, RS256, 2048-bit keys) and the external issuer. Warm caches (one call each).
- When: 10,000 sequential `Authenticate` calls with a token of the 50th issuer. Then 10,000 with the external issuer.
- Then: p99 of each run < `EnvOverrideMS("OPENTAMS_PERF_AUTH_VALIDATE_MS", 1)`.
- NFR: NFR-MIA-P2. AC-MIA-11.

**TC-MIA-191: The cost does not grow with the number of issuers.** Perf, `internal/auth`.
- Given: 1, 10, and 50 internal issuers.
- When: as TC-MIA-190, with a token of the last issuer.
- Then: each p99 is less than the budget of TC-MIA-190. The test logs the three p99 values.
- NFR: NFR-MIA-P3.

**TC-MIA-192: Unknown and malformed tokens do no signature check.** Unit, `pkg/jwtauth` (internal test).
- Given: 3 issuers. Wrap `issuer.verify` of each with a counter of calls (signature checks).
- When: 1,000 calls with an unknown-issuer token and 1,000 with `"a.b"`.
- Then: the counters are 0. F1 hits are 0.
- NFR: NFR-MIA-P4. Rules: BR-MIA-30, BR-MIA-32.

**TC-MIA-193: A dead IdP does not slow another issuer.** Perf, `internal/auth`.
- Given: issuer A with its gate held and 20 goroutines that wait on A in a loop. Issuer B warm.
- When: 10,000 calls for B.
- Then: p99 for B is less than the budget of TC-MIA-190.
- NFR: NFR-MIA-P5. Rules: BR-MIA-30.

**TC-MIA-194: v3 is not more than 25% slower than v2.** Benchmark, `pkg/jwtauth`.
- `BenchmarkValidate` (warm, one issuer, RS256) and `BenchmarkValidateParallel` (`b.RunParallel`). They use only `New`, `IssuerConfig{Name, IssuerURL, Audience}`, `Validate`, and an F1 IdP with `PlainHTTP()`. Thus they compile against the v2 code and against the v3 code.
- Procedure:
  1. Add `jwtauthtest` and the benchmarks in the first commit, before the v3 change.
  2. `go test -run '^$' -bench 'BenchmarkValidate' -count 10 ./pkg/jwtauth/ > old.txt`.
  3. After the v3 change, the same command `> new.txt`.
  4. `benchstat old.txt new.txt`. Put the output in the pull request description.
- Then: the `sec/op` change of `BenchmarkValidate` is +25% or less. If it is more, stop and ask the maintainers before the merge. Report `BenchmarkValidateParallel` (NFR-MIA-P6). It has no limit.
- NFR: NFR-MIA-P1, NFR-MIA-P6.

## 11. Dependency, contract, and document checks

**TC-MIA-200: Only v3 is in the module.** Command.
- `go list -m github.com/auth0/go-jwt-middleware/v2` and `go list -m gopkg.in/go-jose/go-jose.v2` fail (not in the module). `go list -m github.com/auth0/go-jwt-middleware/v3` gives `v3.4.1` or later.
- Rules: BR-MIA-90. AC-MIA-12.

**TC-MIA-201: Only `pkg/jwtauth` imports the JWT libraries.** Command.
- `git grep -lE '"github.com/(auth0/go-jwt-middleware|lestrrat-go/jwx)' -- '*.go' ':!pkg/jwtauth/'` gives no output. `git grep` reads only tracked files, so copies in untracked worktrees (for example under `.claude/worktrees/`) do not count, and it prints the same paths on each platform (as in TC-MIA-203).
- Rules: BR-MIA-90, BR-MIA-91.

**TC-MIA-202: The generated API is current.** Command.
- `make api-check` passes after the description change.
- Rules: logic model section 11.

**TC-MIA-203: No document names the old variables.** Command.
- Command (run from the repository root): `git grep -n -e 'AUTH_INTERNAL_' -e 'auth\.internal\.enabled' -- ':!*_test.go' ':!docs/adr/' ':!docs/design/multi-issuer-auth/' ':!docs/runbooks/auth.md' ':!docs/configuration.md' ':!deployments/helm/opentams/README.md'` gives no output. `git grep` prints paths without `./` on each platform.
- The exclusions: tests name the old variables on purpose (TC-MIA-019, TC-MIA-177). ADRs do not change after acceptance. This design and the runbook describe the change.
- Review: `git grep -n -e 'AUTH_INTERNAL_' -e 'auth\.internal\.enabled' -- docs/configuration.md deployments/helm/opentams/README.md` gives hits only inside the section "Upgrading from one internal issuer" of each file (interface specification, section 9).
- Rules: BR-MIA-07. Logic model section 12.

**TC-MIA-204: The operator documents have the required items.** Review.
- `docs/configuration.md` and the chart `README.md` contain each item of interface specification sections 9 and 10. They contain no guidance about the choice of audience values.
- NFR: NFR-MIA-U5.

**TC-MIA-205: The runbook matches the metrics and alerts.** Review.
- `docs/runbooks/auth.md` has the six scenarios of NFR-MIA-S4. Each alert of interface specification section 7 names a runbook section that exists. Each metric and log message that the runbook names exists in interface specification sections 5 and 6.
- NFR: NFR-MIA-S4, NFR-MIA-S5.

**TC-MIA-206: The release notes.** Review.
- The pull request description and the `BREAKING CHANGE:` footer contain the ten items of interface specification section 9.
- NFR: NFR-MIA-U5.

## 12. Traceability

### 12.1 Rules

| Rule | Tests |
|---|---|
| BR-MIA-01 | 001, 002 |
| BR-MIA-02 | 001, 172 |
| BR-MIA-03 | 006, 007, 008 |
| BR-MIA-04 | 008, 009, 010, 011, 012, 013, 014, 015, 018 |
| BR-MIA-05 | 003, 004, 005, 016, 017 |
| BR-MIA-06 | 032 |
| BR-MIA-07 | 019, 035, 177, 203 |
| BR-MIA-08 | 015, 020, 030 |
| BR-MIA-10 | 021, 033, 034, 035 |
| BR-MIA-11 | 022, 023, 033, 034 |
| BR-MIA-12 | 024 |
| BR-MIA-13 | 022, 025 |
| BR-MIA-20 | 111, 120 |
| BR-MIA-21 | 110, 111, 112, 115 |
| BR-MIA-22 | 113, 114 |
| BR-MIA-23 | 116, 123 |
| BR-MIA-24 | 031, 116 |
| BR-MIA-25 | 110, 117, 118 |
| BR-MIA-26 | 112, 117, 119 |
| BR-MIA-30 | 044, 045, 046, 098, 192, 193 |
| BR-MIA-31 | 031, 040, 049, 058 |
| BR-MIA-32 | 045, 047, 048, 052, 054, 192 |
| BR-MIA-33 | 052, 053 |
| BR-MIA-34 | 049, 050, 058 |
| BR-MIA-35 | 040, 041, 057, 060 |
| BR-MIA-36 | 056 |
| BR-MIA-37 | 042, 043, 051, 054, 056 |
| BR-MIA-38 | 055, 057 |
| BR-MIA-39 | 040, 054, 057, 059, 060 |
| BR-MIA-40 | 049, 098 |
| BR-MIA-41 | 084, 092, 093 |
| BR-MIA-42 | 040, 071, 072, 073, 085, 099 |
| BR-MIA-43 | 070, 074, 075, 076 |
| BR-MIA-44 | 077, 078 |
| BR-MIA-45 | 079, 080, 081, 082 |
| BR-MIA-46 | 083, 084 |
| BR-MIA-47 | 077, 083 |
| BR-MIA-48 | 073, 085, 086, 087 |
| BR-MIA-49 | 078, 088, 089, 091 |
| BR-MIA-50 | 070, 072, 073, 084, 088, 092, 099 |
| BR-MIA-51 | 058, 070, 072, 077, 084, 099 |
| BR-MIA-52 | 097 |
| BR-MIA-53 | 077, 078, 085, 086, 088, 089, 090, 099 |
| BR-MIA-54 | 087, 094 |
| BR-MIA-55 | 095 |
| BR-MIA-56 | 096, 122 |
| BR-MIA-57 | 160 |
| BR-MIA-60 | 130 |
| BR-MIA-61 | 131, 133 |
| BR-MIA-62 | 132 |
| BR-MIA-63 | 112, 134 |
| BR-MIA-70 | 135, 136 |
| BR-MIA-71 | 135, 137 |
| BR-MIA-72 | 073, 075, 086, 101, 102 |
| BR-MIA-76 | 018, 121, 130, 137, 138 |
| BR-MIA-77 | 040, 100, 103 |
| BR-MIA-78 | 100, 120, 137 |
| BR-MIA-80 | 170 |
| BR-MIA-81 | 170, 171, 172 |
| BR-MIA-82 | 170, 173, 174, 175 |
| BR-MIA-83 | 176, 177, 180 |
| BR-MIA-84 | 178, 180 |
| BR-MIA-85 | 179 |
| BR-MIA-88 | 161 |
| BR-MIA-90 | 200, 201 |
| BR-MIA-91 | 041, 060, 201 |
| BR-MIA-92 | 052, 117 |

### 12.2 Requirements and acceptance criteria

The map from each `NFR-MIA-*` and `AC-MIA-*` to its tests is in [`../nfr-requirements/nfr-requirements.md`](../nfr-requirements/nfr-requirements.md), sections 3 to 8.
