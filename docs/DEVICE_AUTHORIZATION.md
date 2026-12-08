# Native Viewer Device Authorization

This implements the native desktop Viewer login boundary using OAuth 2.0 Device Authorization Grant (RFC 8628). SL Grid credentials are never accepted as InRealm credentials.

## Server configuration

Enable the native Viewer device flow by setting both environment variables:

- `INREALM_DEVICE_CLIENT_ID`: public native Viewer client identifier (for example, `sl-hybrid-viewer`).
- `INREALM_PUBLIC_BASE_URL`: the externally reachable HTTPS origin of the InRealm API, with no path, query or fragment (for example, `https://api.example.com`).

Both values are required together. The service refuses to start if only one is configured, or if device authorization is enabled without the primary OIDC issuer/client ID and an authorization-code client secret/redirect URL. When these variables are absent, native device authorization remains disabled. The server registers the device-code and token endpoints only when the feature is configured, and passes the same SQL authorization store to the browser verification flow.

## Flow

1. Viewer calls `POST /api/v1/auth/device/code` over HTTPS with its configured public `client_id` form parameter.
2. InRealm returns a high-entropy `device_code`, a short human-readable `user_code`, a configured HTTPS `verification_uri`, `expires_in` and `interval`.
3. Viewer opens the verification URI in the system browser. The user enters the code and explicitly submits the authorize form.
4. The browser is redirected through the configured OIDC authorization-code flow (state, nonce, PKCE and browser-bound state cookie).
5. The OIDC callback binds the pending device authorization to the authenticated InRealm account. It returns a confirmation page, not tokens.
6. Viewer polls `POST /api/v1/auth/device/token`. Pending, slow-down, denied, expired and consumed states are distinct OAuth errors.
7. Only the native polling response receives the opaque InRealm access token and rotating refresh token. The poll request uses `grant_type=urn:ietf:params:oauth:grant-type:device_code`, `device_code` and `client_id` as form parameters.

## Security properties

- Device and user codes are cryptographically random. Only SHA-256 digests are stored.
- User-code attempts are rate-limited by a digest of the TCP peer address.
- Approval binds to the identity resolved from the verified OIDC issuer/subject; no client-supplied user ID is accepted.
- Polling interval is enforced server-side and increases on early polling.
- Token issuance and one-time consumption happen in one database transaction.
- Device tokens are never placed in a browser URL, HTML, redirect, logs or clipboard.
- All device responses are `Cache-Control: no-store`; deployment must configure an HTTPS public base URL.
- The device flow is enabled only alongside configured OIDC authorization-code login.

The browser confirmation endpoint is intentionally a small server-rendered form, not a separate account-management frontend. A user who closes the page does not approve the device; the grant expires naturally.
