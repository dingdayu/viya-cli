# Authentication and environment selection

`viya-cli` supports these authentication inputs:

| Source | Use |
| --- | --- |
| `--access-token` / `VIYA_ACCESS_TOKEN` | Explicit bearer token, for CI or a short-lived secret |
| `--client-secret` + `--client-id` | OAuth client credentials |
| `--username` + `--password` | Password grant; depends on the deployment's SAS Logon policy |
| Official `sas-viya` cache | Read-only compatibility with `~/.sas/config.json` and `~/.sas/credentials.json` |

## Official CLI cache

- Human path: use `sas-viya --profile clinical auth loginCode` in your own
  terminal where browser authorization is supported, or use the deployment's
  approved login method. Enter the code in the official CLI prompt, never in
  Agent chat. Verify the same profile afterwards with `auth status --check`.
- CI path: inject credentials from a managed secret store. Do not copy a
  developer cache into CI.
- The CLI does not write, refresh, repair, or log out the official cache.
- Supported profile selectors, in priority order: `--profile`,
  `SAS_CLI_PROFILE`, `VIYA_PROFILE`/`SAS_PROFILE`, the cache's preferred
  profile, then `Default`. If several profiles exist and none is selected, the
  command fails and lists them rather than choosing by file order.
- Cached bearer tokens are accepted read-only. This is not native SSO, automatic
  refresh, or logout support. A cached token and its expiry are taken from the
  same source; a legacy-layout token does not borrow an official profile expiry.
- An expired cached token fails with an actionable error. Obtain a fresh login
  or secret; do not guess.
- If both the endpoint and credentials are supplied explicitly (flags or
  environment), the official cache is not read, so an unrelated corrupt cache
  cannot override the explicit group.

The exact cache layout is tied to the installed official CLI version. Verify it
against the target version before relying on it in unattended automation.

## Environment selection

Endpoint and authentication are resolved as one group. The CLI refuses:

- a profile token combined with a different explicit endpoint; the redacted
  diagnostic keeps the actionable profile mismatch but omits raw endpoint URLs
  (user info, credentials, query strings, and fragments) and sends no request;
- a profile name that is missing from the cache;
- ambiguous profiles selected by map order;
- mixing an explicit endpoint with a lower-priority cached profile.

Use `viya-cli auth status --profile clinical` for a side-effect-free summary:
`configParseable`, `ready`, `remoteVerified`, `--profile`, endpoint source, auth
method, token presence/expiry, selected Compute context, and profile warnings.
A missing endpoint or credentials is parseable but not ready and returns a
non-zero authentication exit. Add `--profile clinical --check` for one read-only
`/identities/users/@currentUser` request; it does not assume the first directory
user is the caller and does not require directory listing permission. Never print
the token value.

Enterprise TLS: pass `--ca-cert /path/to/ca.pem`. The CA applies to both the SAS
Logon OAuth token request and Viya API calls. Verification stays enabled;
`viya-cli` has no insecure-skip-verify option.

`api` reuses the same profile/endpoint/OAuth/CA/timeout resolution and uses the
same normalized base URL (including gateway path prefixes, with or without a
trailing `/`) for both service and SAS Logon token requests. Service requests
and token requests never follow redirects; the bearer token is injected only
after the target passes the configured origin/path-prefix validation.
Authentication failures exit 3 and do not print token values or OAuth response
bodies. After an HTTP 401/403 response, a later body timeout, cancellation, or
truncation still exits 3 and reports both the status and body read failure.
Prefer `-X GET` for query examples because fields infer `POST`.

## Compute contexts

Discover contexts without creating a session:

```bash
viya-cli compute contexts -o json
```

Resolution priority is flags, then plan/project run defaults,
environment, and profile. An explicit `--context-name` is never overridden by a
lower-priority ID. If a name matches several contexts, the command fails and
lists the candidates. If no selector is supplied and several contexts exist, it
also fails instead of taking the first one.

Reusing `--session-id` never deletes the session. The CLI reads the session and
checks its context when the deployment exposes a context link; otherwise it
reports the context as unverified.
