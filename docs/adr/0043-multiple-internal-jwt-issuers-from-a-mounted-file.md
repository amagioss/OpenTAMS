---
status: "proposed"
date: 2026-12-11
decision-makers: OpenTAMS maintainers
consulted: OpenTAMS maintainers
informed: OpenTAMS contributors
---

# Read the internal JWT issuers from a mounted file

## Context and Problem Statement

OpenTAMS accepts tokens from one external issuer and from at most one internal issuer. The internal issuer is set with three environment variables: `AUTH_INTERNAL_ISSUER_URL`, `AUTH_INTERNAL_AUDIENCE`, and `AUTH_INTERNAL_ALLOWED_SUBJECTS` (a comma-separated list).

Services in more than one Kubernetes cluster need more than one internal issuer, because each cluster has its own ServiceAccount issuer. Each issuer needs a name, an issuer URL, an audience, and its own list of permitted subjects. Two clusters can issue the same subject text, so a subject is only permitted for the issuer that lists it.

[ADR-0030](0030-configuration-from-the-environment-only.md) says that configuration comes from environment variables only, and that `config.Load` examines it at startup. A list of entries, each with its own list of subjects, does not fit in flat variables.

Also, `config.Load` examines the authentication variables for each command, also for `gc` and `migrate`, which do not authenticate requests. If the new configuration is a file, the Helm migrate Job (a `pre-install` hook) must not need it, because the hook runs before the chart makes a ConfigMap.

How does the operator give N internal issuers, and what happens to the current variables?

**What the code does today:** one internal issuer from `AUTH_INTERNAL_*` (`internal/config/config.go:194-206`, `cmd/opentams/serve.go:263-291`). `config.Load()` has no argument and examines all variables for all commands. This ADR is `proposed`: no code implements it yet.

## Considered Options

* A JSON list in one environment variable (`AUTH_INTERNAL_ISSUERS='[{…}]'`)
* Numbered variables (`AUTH_INTERNAL_0_ISSUER_URL`, `AUTH_INTERNAL_0_AUDIENCE`, …)
* A YAML file, mounted in the container, and named by the environment variable `AUTH_ISSUERS_FILE`

## Decision Outcome

Chosen option: "A YAML file, mounted in the container, and named by the environment variable `AUTH_ISSUERS_FILE`", because it holds the nested lists in a readable form, the Helm chart can make it from a values list, and a strict decode refuses each misspelled key.

The decision has these parts. The design gives the full rules: [`docs/design/multi-issuer-auth/`](../design/multi-issuer-auth/README.md).

1. The file has one top-level key, `internal`, with a list of entries `{name, issuerURL, audience, allowedSubjects}`. A later change can add `external` to the file without a break.
2. The decode is strict (`yaml.v3`, `KnownFields(true)`). `config.Load` examines each entry at startup: a unique DNS-label name, a unique absolute issuer URL, an audience, and a non-empty subject list. Thus the startup validation of ADR-0030 stays.
3. `config.Load` takes the process (`serve`, `gc`, or `migrate`) as an argument, and reads and examines only the variables of that process. Only `serve` reads the file.
4. The external issuer stays in `AUTH_EXTERNAL_ISSUER_URL` and `AUTH_EXTERNAL_AUDIENCE`, with the name `external`.
5. The file replaces `AUTH_INTERNAL_*`. The server does not read the old variables and does not warn about them.
6. A token of an issuer other than `external` needs a subject on the list of that issuer, else 403. The test is "not `external`", so an issuer without a list fails closed.
7. The Helm chart renders `auth.internal.issuers` into a ConfigMap, mounts it only in the `serve` Deployment, and adds a checksum annotation so that a change restarts the pods. The server reads the file once. A change needs a restart, as ADR-0030 says.

This ADR changes ADR-0030 in one point: the internal issuers come from a file. The path of the file comes from an environment variable, as `SERVER_TLS_CERT_FILE` does today. Each other setting stays in the environment.

### Consequences

* Good, because one deployment can accept service accounts from several clusters or IdPs, each with its own subject list.
* Good, because a misspelled key or a bad entry stops `serve` at startup with an error that names the entry.
* Good, because `gc` and `migrate` no longer need the authentication, TLS, and idempotency variables, and the migrate hook does not need the ConfigMap.
* Bad, because there are now two configuration sources: the environment and one file. ADR-0030 named "one source" as a benefit.
* Bad, because the change breaks each deployment that sets `AUTH_INTERNAL_*`. After an upgrade that keeps only the old variables, each internal caller gets 401 `unauthorized`, and the server gives no warning. The maintainers control all current deployments and clients, and they move together. The release notes must state this consequence.
* Bad, because the Helm values change: `auth.internal.enabled`, `issuerURL`, `audience`, and `allowedSubjects` are replaced by `auth.internal.issuers`. The chart does not stop on the old keys.
* Neutral, because a change of the issuers needs a restart. The checksum annotation makes Helm do it.

## More Information

* Design, rules, and tests: [`docs/design/multi-issuer-auth/`](../design/multi-issuer-auth/README.md) (BR-MIA-01 to BR-MIA-13, BR-MIA-20 to BR-MIA-24, BR-MIA-80 to BR-MIA-85).
* Requirement: REQ-SEC-01 in [`../requirements.md`](../requirements.md). The implementation changes it for N internal issuers.
* Related: [ADR-0029](0029-authentication-behind-a-provider-interface.md) (authentication behind a `Provider`), [ADR-0030](0030-configuration-from-the-environment-only.md) (configuration from the environment), [ADR-0044](0044-own-jwks-key-cache-on-go-jwt-middleware-v3.md) (the key cache).
* Rejected options:
  * JSON in one variable: hard to quote in Docker and Compose, and hard to read and change by hand.
  * Numbered variables: the code must scan all variables, and a typing error in the prefix removes an issuer with no startup error. Its callers then get 401.
  * Keep `AUTH_INTERNAL_*` next to the file: two ways to configure one thing, with documents and tests for both.
  * Detect the old variables and stop at startup: code with value for one upgrade only.
