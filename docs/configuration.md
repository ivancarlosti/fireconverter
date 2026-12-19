# Configuration

FireConverter reads `.env` and `docker/.env` (best effort) and then the real
environment. Existing environment variables always win. Nothing else reads
`os.Getenv`; every value is validated at boot and the process exits with all
problems listed.

## Variables

| Variable | Default | Description |
| :-- | :-- | :-- |
| `APP_PORT` | `3000` | HTTP listen port. |
| `APP_URL` | `http://localhost:<port>` | Public origin. Used for secure cookies and as the default Keycloak redirect base. |
| `WORK_DIR` | `/tmp/fireconverter` | Root for per-job directories. Must be writable by the runtime user. |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |
| `APP_TRUST_PROXY` | `false` | Read the first `X-Forwarded-For` address for the per-IP cap. Only enable behind a proxy that overwrites the header. |
| `MAX_UPLOAD_MB` | `2048` | Largest server upload (MiB). |
| `MAX_DURATION_SECONDS` | `21600` | Longest server media (6 h). |
| `JOB_TTL_MINUTES` | `60` | Age after which a job that never finished is swept; also the retention fallback. |
| `JOB_RETENTION_HOURS` | `JOB_TTL_MINUTES` | How long a finished output stays downloadable. `0` deletes the file as soon as the encode finishes. |
| `MAX_CONCURRENT_JOBS` | `2` | ffmpeg processes in parallel. |
| `MAX_JOBS_PER_IP` | `4` | Non-finished jobs per client. |
| `TARGET_SIZE_MAX_MB` | `4096` | Largest target the API accepts. |
| `AUTH_METHOD` | `none` | `none`, `account` or `keycloak`. Only server conversion is protected. |
| `AUTH_SESSION_HOURS` | `24` | How long a browser stays signed in (1–720). |
| `FFMPEG_PATH` | `ffmpeg` | ffmpeg binary. |
| `FFPROBE_PATH` | `ffprobe` | ffprobe binary. |

`MAX_UPLOAD_MB` and `TARGET_SIZE_MAX_MB` use MiB for uploads and decimal MB for
targets — the target math is decimal (`0.5 MB = 500,000 bytes`).

With Docker Compose, the `APP_PORT` in `docker/.env` is the **host** port only.
The container is fixed at `3000`, the healthcheck targets `3000`, and the compose
port mapping publishes `${APP_PORT:-3069}:3000`. For a source run, set the port
explicitly (`APP_PORT=3000 go run ./cmd/server`) so a compose `.env` does not move
the dev server away from Vite's proxy target.

## Disabling server conversion

Point `FFMPEG_PATH` at a missing binary (for example
`FFMPEG_PATH=/nonexistent`) or run the binary without ffmpeg installed. The
health endpoint reports `server_conversion: false`; the UI disables the server
engine and keeps local conversion. The Docker image always includes ffmpeg.

## Authentication

`AUTH_METHOD` protects **server conversion only**. The SPA, `/api/health`,
`/api/formats` and every on-device path stay public, so an instance can require
an account for uploads without breaking local conversion. The job API returns
`401 unauthorized` until the browser has a session; the SPA sends it to
`/login?next=<current path>` and the login page returns to that path.

```dotenv
# none | account | keycloak
AUTH_METHOD=account
AUTH_SESSION_HOURS=24
```

### account mode

```dotenv
ACCOUNT_LOGIN=admin@example.com
# At least 12 characters, different from the login, not a known default.
ACCOUNT_PASSWORD=
# Optional; leave both empty to disable the captcha.
RECAPTCHA_CLIENTID=
RECAPTCHA_CLIENTSECRET=
```

There is one account, stored only in the environment. The password is compared
in constant time and the process refuses to boot with a short password, a
password equal to the login, or a publicly known default. When the reCAPTCHA
keys are present, the login form loads Google reCAPTCHA and the server verifies
the token before opening a session; the CSP is widened only for those hosts.

### keycloak (OIDC) mode

```dotenv
KEYCLOAK_BASE_URL=https://sso.example.com
KEYCLOAK_REALM=sync-realm
KEYCLOAK_CLIENT_ID=sync-client
KEYCLOAK_CLIENT_SECRET=
# Optional; derived from APP_URL when empty.
KEYCLOAK_REDIRECT_URI=${APP_URL}/api/auth/callback
# Exact e-mails, @domains or bare domains. Empty accepts any realm account.
KEYCLOAK_ACCOUNTS=admin@example.com @company.com domain2.uk
```

The authorization-code flow validates the `state` cookie, the ID-token
signature against the realm JWKS, `iss`, `aud`, `exp` and `nonce`, then checks
the e-mail/domain allow-list. `KEYCLOAK_REDIRECT_URI` must also be registered in
the Keycloak client. Behind a TLS proxy set `APP_URL=https://…` so the session
cookie is `Secure`.

Signing out ends the Keycloak SSO session through its `end_session_endpoint`
(using the ID token as `id_token_hint`) and then returns to the current page via
`KEYCLOAK_REDIRECT_URI`, which must be allowed as a Valid Redirect URI or Valid
Post Logout Redirect URI in the Keycloak client. The next sign-in can then pick
another account.

Sessions are opaque random tokens in memory, delivered in an HttpOnly,
SameSite=Lax cookie. A restart signs everyone out; no token is stored in
JavaScript. Sign-in returns to the current page in the same tab; selected files
and per-file settings are snapshotted in IndexedDB for that navigation and
restored when the login redirect comes back.

## Docker Compose

```bash
cd docker
cp .env.example .env
docker compose up --build -d
docker compose logs -f
```

The compose file:

- publishes `${APP_PORT:-3069}` on the host, forwarding to container port `3000`;
- keeps `WORK_DIR` on the `fireconverter-work` named volume;
- runs with `init: true`, `no-new-privileges`, and a 30-second stop grace period;
- passes every limit through environment variables.

The compose file also has a `build` section pointing at the repository root, so
`docker compose up --build` works on a fresh checkout. To use a different host
port, change `APP_PORT` in `docker/.env`; do not change the container port or
the healthcheck.

The image creates `/tmp/fireconverter` owned by the unprivileged `app` user, so
the named volume inherits the right owner on first use.

If a rootless builder rejects `docker compose up --build` with a Bake sandbox
error, build the image first and start the stack without `--build`:

```bash
docker build -t ghcr.io/ivancarlosti/fireconverter:local .
cd docker && docker compose up -d
```

## Reverse proxy

The SPA and API share one origin, so a proxy only needs to forward everything
to the published host port (`3069` with the default compose file). Requirements:

1. **Do not buffer or cap the wasm core** below ~32 MB. `/ffmpeg/ffmpeg-core.wasm`
   must be served as `application/wasm`.
2. **Allow long uploads and downloads** (large videos, progress polling).
3. **Set `APP_TRUST_PROXY=true`** only if the proxy overwrites
   `X-Forwarded-For`.
4. **Do not cache `/sw.js`.** It is a one-time cleanup worker for browsers that
   still have a service worker from an older deployment. The server sends
   `Cache-Control: no-cache`; a proxy cache or an `expires` rule must not
   override it, or those registrations cannot update.
5. **Add authentication** before exposing the instance. FireConverter can gate
   server conversion itself with `AUTH_METHOD`; a proxy-level login remains a
   good extra layer or an alternative if you do not want per-user accounts.

### Caddy

```caddy
convert.example.com {
    reverse_proxy 127.0.0.1:3069 {
        flush_interval -1
    }
    request_body {
        max_size 2GB
    }
}
```

### Nginx

```nginx
server {
    listen 443 ssl http2;
    server_name convert.example.com;
    client_max_body_size 2g;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;

    location / {
        proxy_pass http://127.0.0.1:3069;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_request_buffering off;
    }
}
```

If you use Nginx basic auth:

```nginx
auth_basic "FireConverter";
auth_basic_user_file /etc/nginx/.htpasswd;
```

## Work directory

Each job gets `WORK_DIR/<32 hex>/` with `input.<ext>` and `output.<ext>`.
Inputs are removed after encoding. Outputs follow `JOB_RETENTION_HOURS`: the
sweeper (every 2 minutes) removes them at the deadline, `0` removes the file as
soon as the encode finishes, and `DELETE /api/jobs/{id}` removes it immediately.
A restart loses in-memory jobs but the next sweep removes orphaned directories
after the TTL.

## Logging

Logs are structured text on stderr:

```
time=… level=INFO msg="http request" method=POST path=/api/jobs status=202 duration_ms=12 remote=…
```

Uploads are counted in bytes but never logged as content. Filenames are logged
only as part of errors that the user already sees.

## Localisation and theme

The server advertises the seven locale codes and three theme preferences; the
SPA owns the catalogs and the persisted choice. The optional login page is
served by the server in English because it must load before the SPA bundle.
