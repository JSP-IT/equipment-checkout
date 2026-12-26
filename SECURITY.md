# Security policy

## Reporting a vulnerability

Please **do not open a public issue** for security problems. Report them privately through GitHub's
[private vulnerability reporting](https://github.com/JSP-IT/equipment-checkout/security/advisories/new) for this
repository. Include the affected version, a description and, if possible, steps to reproduce. Do not include real
people's information.

We aim to acknowledge reports within 5 business days and will agree on a fix and disclosure timeline with you.

## Supported versions

| Version | Supported |
| --- | --- |
| 0.5.x | Yes |
| 0.4.x | No: upgrade to 0.5 |
| 0.3.x | No: upgrade to 0.5 |
| 0.2.x | No: upgrade to 0.5 |
| 0.1.x | No: upgrade to 0.5 |

## Scope

Of particular interest: authentication or authorization bypass (including a standard user changing the equipment
register, exporting borrowers or reaching user management, settings, webhooks or API tokens; a read API token
lending or changing anything; and, through single sign-on, a forged or foreign token, a role from another app's
client, or linking to someone else's user), two open loans of the same item, session fixation or theft, cross-site
request forgery, cross-site scripting (including through equipment, borrower or CSV fields), SQL injection, borrowers'
personal data in API answers, webhook events, logs or error messages, webhook signatures that can be forged or
replayed, requests to internal addresses through webhooks, reminder emails sent to the wrong people or repeatedly,
header injection in emails, formula injection in CSV exports, and denial of service through a single request.

## How the register protects its data

- **Authentication:** every page except sign-in, the language switch, the health check and static files requires
  a signed-in user. Passwords are hashed with Argon2id (19 MiB, 2 iterations) and must be 10–200 characters. Five
  failed sign-ins per client address or per account within 15 minutes block further attempts for that address or
  account; unknown accounts take as long to check as known ones and get the same answer.
- **Single sign-on:** OpenID Connect authorization code flow with PKCE (S256), `state` and `nonce`. The ID token's
  signature, issuer, audience, expiry and nonce are checked. People are linked by the provider's subject, or by an
  email address only when the provider marks it verified and the user is not linked to another subject yet (never
  to a made-up demo user). The role comes only from the register's own client roles (`user`, `admin`). The suite
  endpoints (summary, feed, agenda, notifications, demo data, export and import) accept only access tokens from the
  configured issuer whose audience includes the register's client. For the suite's bell, the person's access and
  refresh tokens are kept in the server's memory only (never in the browser, the database or logs), sent only to the
  configured dashboard address without following redirects, and forgotten at sign-out; the dashboard's answer is
  checked and its texts are shown as text, its links only when `http` or `https`. The bell's own requests do not
  count as activity of the session. Only the `admin` role may add or remove demo data, export
  everything or import. The export never contains passwords, sessions, API tokens, webhook secrets or single sign-on
  subjects, and an import creates people without a password, with the `user` role, linked at their first single
  sign-on by verified email address.
- **Sessions:** 256-bit random tokens, stored only as SHA-256 hashes, in an `HttpOnly`, `SameSite=Lax` cookie
  (`Secure` and `__Host-` prefixed when `COOKIE_SECURE=true`), ended after `SESSION_IDLE_HOURS` without activity and
  after `SESSION_MAX_DAYS` in any case. Changing a password, an administrator setting a new one or deactivating a
  user ends the user's other sessions.
  A single sign-on session also ends when the provider sends a signed logout token for it
  (`POST /auth/oidc/backchannel-logout`).
- **CSRF:** every state-changing request needs the session's CSRF token (form field or `X-CSRF-Token` header for
  htmx), and requests with a foreign `Origin` or `Sec-Fetch-Site: cross-site` are refused. The versioned API and the
  suite's demo data, import and equipment endpoints are the exception: they accept only a bearer token, never the
  session cookie. So is the provider's sign-out, which needs a logout token that the provider has signed.
- **Authorization:** checked on the server for every action, in one place (`internal/auth`). Standard users lend
  and keep borrower records; administrators also manage the equipment, remove borrowers, export personal data,
  import, read the audit trail and manage users, settings, webhooks and API tokens.
- **No double checkout:** a checkout is one database transaction, and a unique index on the open loans of an item
  refuses a second one even when two requests arrive at the same moment.
- **API:** API tokens are random, shown once and stored only as SHA-256 hashes; read tokens cannot change anything.
  The API never returns borrowers' email addresses or notes. Answers to `Idempotency-Key` requests are kept per
  token or person for 24 hours.
- **Webhooks:** off until an administrator adds an endpoint. Only `https://` addresses, no credentials in the
  address, no redirects followed, no proxy, a 10-second timeout, and a per-endpoint secret for the Standard
  Webhooks signature, shown once and stored encrypted (AES-256-GCM, with a key file made at the first start).
  Against server-side request forgery, addresses on the server itself, link-local (cloud metadata), unspecified,
  multicast and other special-purpose addresses are always refused, and private networks unless
  `WEBHOOKS_ALLOW_PRIVATE_NETWORKS=true`: when an endpoint is saved, and again at every connection against the IP
  address the name resolved to. Events carry record IDs and the public representation of
  items and loans, never borrowers' names or email addresses. Receivers' answers are not stored.
- **Browser protections:** a strict Content Security Policy (`default-src 'self'`, no inline scripts or styles, no
  framing), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: same-origin`,
  `Cross-Origin-Opener-Policy: same-origin`, HSTS with secure cookies, and `Cache-Control: no-store` for pages. htmx
  runs with `allowEval` and `allowScriptTags` off and only to the same origin.
- **Input:** length limits on every field and a 256 KiB request body limit (4 MiB for CSV files, 64 MiB for a suite
  import). Email headers are built from validated addresses and a subject without line breaks. CSV cells that start
  with `=`, `+`, `-`, `@`, tab or carriage return are prefixed with an apostrophe.
- **Privacy:** borrowers need only a name; the reference, group and email address are optional. Logs contain no
  names, email addresses or record contents. A borrower with a lending history can be anonymised: the personal
  data goes and the loans stay. Demo data never sends email or events.
- **Email:** STARTTLS is required in `starttls` mode, certificates are verified, and credentials are refused
  without encryption.
- **Connections to other servers:** all go through one gate in the code (`internal/outbound`). With
  `ISOLATED_MODE=true` it refuses every one of them before it is opened, webhooks included, and the log names the
  ignored settings without their values. The mode does not weaken the sign-in: only `ADMIN_EMAIL` and `ADMIN_PASSWORD`
  at the start can give an administrator a password, and only when no administrator has one.
- **Container:** a distroless image without a shell or package manager, running as a non-root user.

## Operating it securely

- Serve the register over HTTPS through a reverse proxy, set `BASE_URL=https://…` (which turns on secure cookies and
  HSTS) and `TRUST_PROXY=true`, and pass the original `Host` header. Do not set `TRUST_PROXY` without a proxy:
  clients could then choose the address used for sign-in throttling.
- Remove `ADMIN_PASSWORD` after the first start, or use `ADMIN_PASSWORD_FILE`; keep `SMTP_PASSWORD` in a file or
  secret.
- With single sign-on, keep `OIDC_CLIENT_SECRET` in a file or secret (`OIDC_CLIENT_SECRET_FILE`), serve the provider
  over HTTPS, and set `AUTH_LOCAL_LOGIN=false` if everyone signs in through the provider.
- Give each system its own API token with the least access it needs, and revoke tokens that are no longer used.
  Webhook endpoints are chosen by administrators: point them only at receivers you trust.
- Never set `DEMO_DATA` in production.
- Keep the data volume private and backed up, and keep the image up to date; Dependabot proposes updates to the Go
  modules, the base images and the workflows.
