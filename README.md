# Relay

A small, authenticated HTTP gateway for experiments with services you own or have permission to use. One Go binary serves the relay, sign-in page, dashboard and monitoring API. It uses the Go standard library, with no database, external JavaScript or package installation.

A request for `/relay/catalog/v1/items?limit=5` goes to `https://api.example.com/v1/items?limit=5` when the administrator has configured `catalog=https://api.example.com`. The caller can choose an alias, method, path, query and body. The configured origin determines the scheme, host and port.

## Quick start

Use Go 1.26 on Linux, macOS or Windows. Choose an approved public origin that accepts a small `HEAD` health check. Replace the example domain before starting. The server binds to all interfaces. For local tests use a trusted machine and network. Use an HTTPS endpoint for remote clients.

### PowerShell

```powershell
$bytes = New-Object byte[] 32
$rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
$rng.GetBytes($bytes)
$rng.Dispose()
$env:RELAY_TOKEN = [Convert]::ToBase64String($bytes)
$env:UPSTREAMS = 'catalog=https://api.example.com'
$env:PORT = '10000'
go run ./cmd/relay
```

### Linux or macOS

```sh
export RELAY_TOKEN="$(openssl rand -hex 32)"
export UPSTREAMS='catalog=https://api.example.com'
export PORT=10000
go run ./cmd/relay
```

Keep the generated token in a password manager or supply a pre-generated token through your environment. If you need to retrieve the generated value, inspect `$env:RELAY_TOKEN` in PowerShell or `$RELAY_TOKEN` in a private shell before starting. Avoid shared terminal logs. Open [the local dashboard](http://127.0.0.1:10000/) and enter the token. Reloading or signing out clears it. Only the theme preference is saved.

For a simple availability check, open [healthz](http://127.0.0.1:10000/healthz). To test the API, use another shell with the same token set and a path supported by your service.

```powershell
$headers = @{ Authorization = "Bearer $env:RELAY_TOKEN" }
Invoke-RestMethod -Headers $headers -Uri 'http://127.0.0.1:10000/api/stats'
Invoke-RestMethod -Headers $headers -Uri 'http://127.0.0.1:10000/relay/catalog/v1/items?limit=5'
```

```sh
curl -fsS -H "Authorization: Bearer $RELAY_TOKEN" http://127.0.0.1:10000/api/stats
curl -i -N -H "Authorization: Bearer $RELAY_TOKEN" 'http://127.0.0.1:10000/relay/catalog/v1/items?limit=5'
```

## Docker

Copy `.env.example` to `.env`, set a fresh token and replace the sample upstream. Keep `PORT=10000` for this port mapping. The Go binary reads process environment variables directly. Only the Docker command below loads the file.

```sh
docker build --pull -t relay:local .
docker run --rm --read-only --cap-drop=ALL --env-file .env -p 127.0.0.1:10000:10000 relay:local
```

The multi-stage build copies a stripped, statically linked binary and CA bundle into a scratch image running as UID/GID 65532. Rebuild periodically to pick up Go and root certificate updates. The runtime image has no shell. Configure HTTP health checks from outside the container.

## Deploy on Render

1. Push this directory, including `render.yaml` and `Dockerfile`, to your Git provider. Keep `.env` and any secrets out of Git.
2. In Render, choose **New → Blueprint**, connect the repository and select the branch. Review the free web service plan and choose a suitable region. For sustained benchmarks, choose compute appropriate to the load and check bandwidth allowances first.
3. When prompted, enter `UPSTREAMS`, for example `catalog=https://api.example.com,files=https://files.example.com`. The Blueprint generates a random `RELAY_TOKEN`. Retrieve it from the service environment and store it securely. Set `PROBE_PATH` if your services use a dedicated health route.
4. Deploy, check `/healthz` for `200` and open the service's HTTPS URL. Sign in, verify the upstream status and issue a small authorized request. Check that a request to `/api/stats` without the token returns `401`.
5. To rotate access, replace `RELAY_TOKEN` in the service environment, redeploy and update clients. Manage subsequent `UPSTREAMS` changes in the service environment.

The web service listens on `0.0.0.0` using Render's assigned `PORT`. Render handles public TLS. The health check only tests the relay process, so upstream outages do not trigger relay restarts. On SIGTERM or interrupt, probes stop and active calls have up to 20 seconds to drain.

See [Render web services](https://render.com/docs/web-services#port-binding) and the [Blueprint YAML reference](https://render.com/docs/blueprint-spec) for port binding, plans and generated secrets.

## Environment

| Variable | Default | Meaning |
| --- | --- | --- |
| `RELAY_TOKEN` | Required | 32–256 characters from letters, digits and `_~.+/=-`. Use at least 32 random bytes encoded as hex or Base64. |
| `UPSTREAMS` | Required | 1–32 comma-separated `alias=origin` entries. Aliases begin with a lowercase letter and allow lowercase letters, numbers and hyphens, up to 32 characters. |
| `PORT` | `10000` | Listening port, 1–65535. Leave unset on Render. |
| `REQUEST_TIMEOUT` | `30s` | Overall upstream budget including streaming, 1s–30m. The server allows a further 5s for socket deadlines. |
| `MAX_BODY_BYTES` | `8388608` | Request body limit, 1 byte–1 GiB. |
| `MAX_CONCURRENT` | `128` | Concurrent relay calls per process, 1–4096. |
| `RATE_LIMIT` | `100` | Token bucket refill rate in relay requests per second, 1–1000000. |
| `BURST` | `200` | Bucket capacity and initial balance, 1–1000000. |
| `PROBE_INTERVAL` | `30s` | Time between availability checks, 5s–1h. |
| `PROBE_PATH` | `/` | Shared absolute path for HEAD probes, without query or fragment. |

Invalid settings stop startup. Prefer HTTPS. Origins may include a port but cannot contain user information, a base path other than `/`, a query or a fragment. Domain names must use ASCII DNS labels. Local, internal and private destinations are unsupported.

## API and trust boundary

| Route | Access | Result |
| --- | --- | --- |
| `GET /`, `/style.css`, `/app.js` | Public | Static login shell with no operational data |
| `GET /healthz` | Public | Plain `ok` for liveness |
| `GET /api/stats` | Bearer | Aggregate counters, recent bandwidth and probe results |
| `/relay/{alias}/{path}` | Bearer | Streamed response for GET, HEAD, POST, PUT, DELETE, PATCH or OPTIONS |

- Supply exactly one `Authorization: Bearer <token>` header. Token digests are compared in constant time. The same bearer grants dashboard access and **all supported methods and paths on every configured origin**. Use separate deployments for separate trust groups. Never put credentials in URLs.
- Approve only trusted origins. Exclude services that themselves proxy arbitrary URLs, expose administrative operations to unintended callers, or trust only the relay's source IP. Path and query parameters are application data for the approved service. The relay cannot enforce its business rules.
- The dialer checks the configured host and port, resolves DNS for each new connection, rejects the entire answer if any IP fails policy, and dials a checked literal IP. TLS still verifies the configured hostname. The policy excludes loopback, private, link-local, shared, multicast, documentation and other special networks. No environment proxy, CONNECT, upgrades, absolute-form targets or redirect following. Use network egress controls as an additional layer where available. See the [OWASP SSRF prevention guidance](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html).
- The relay creates a fresh outbound request. It copies selected content negotiation, content metadata, range and conditional headers. It replaces Host and User-Agent, strips credentials, cookies and forwarding headers, and omits upstream Set-Cookie, Location and CORS policies. It applies a sandbox content security policy to relayed responses. See [the header lists](internal/relay/forward.go). Upstreams requiring additional credentials need a separate integration.
- Paths are decoded and re-encoded. Dot segments, repeated slashes, encoded slashes, backslashes, literal percent characters in decoded paths, invalid query encoding and declared trailers are rejected. The request target is limited to 8192 bytes. The server uses a 32 KiB header limit and a 5s header timeout.
- Rate limits apply across the instance. Auth failures have a separate bucket of 5/s with burst 20. Stats use 10/s with burst 20. Public assets and liveness are exempt. Add edge controls for broader denial-of-service protection.
- Known oversized uploads are rejected before forwarding. With chunked uploads, the upstream may receive a prefix before the limit is reached. Design mutations to tolerate interrupted requests. A failed stream after headers have been sent is terminated, so clients should detect truncated responses.

### Response codes

| Code | Meaning |
| --- | --- |
| 400 / 405 | Invalid target, unsupported method or malformed request |
| 401 / 404 | Missing or incorrect token, or unknown authenticated route or service |
| 413 / 429 | Upload too large or rate limit reached |
| 502 | Connection, DNS policy or TLS failure, or refused upstream redirect or upgrade |
| 503 / 504 | No free relay slot or upstream timeout |

Ordinary upstream responses, including 4xx and 5xx, retain their status. Redirects are refused. A 304 conditional response passes through.

## Reading the dashboard

- The dashboard polls every two seconds. Pause freezes the display. A lost connection leaves the last sample visible with a reconnecting indicator. The server samples bandwidth and CPU independently of the page.
- Request totals count completed, admitted calls. A completed 2xx or 304 counts as successful. Upstream errors, timeouts and interrupted copies count as failures. Authentication, admission rejections, static assets and probes are excluded. Average latency covers admission through response copying, including failures.
- Upload and download totals count body bytes read from the caller and written to the response writer. They exclude protocol overhead. The graph shows up to 30 two-second samples. There is no persistent storage.
- Active sockets are inbound connections serving requests, including the dashboard poll itself. Open sockets include idle keep-alive connections. In-flight calls count admitted relay work only.
- CPU measures process CPU time divided by wall time. One saturated core reads 100%. Go memory estimates runtime-managed bytes less released heap pages. It differs from whole-container RSS.
- Every origin receives a HEAD probe on startup and at the configured interval with a timeout of up to four seconds. Only 2xx counts as online. A 405 often means the chosen path needs HEAD support. Probes are advisory and never gate forwarding.
- Each replica has its own counters, limits and connection pools. Restarts clear measurements. Use one instance for reproducible comparisons.

## Tests and performance

```sh
go test ./...
go test -race -cover ./...
go vet ./...
go test -run '^$' -bench . -benchmem -benchtime 2s -cpu 4 ./internal/relay
```

The race detector requires a supported platform and C toolchain. Benchmarks use two loopback HTTP hops, a warmed connection pool, preallocated response payloads, and raised test-only admission limits. They require no external upstream. Latency is mean wall time for a sequential 64-byte response. Throughput uses 1 MiB responses. Concurrency uses 1 KiB responses with one or four workers per Go processor. Memory cases compare allocation volume for 1 KiB and 4 MiB transfers. `B/op` covers the client, relay and test origin combined. It does not measure peak RAM. Use `-count 5` for repeated measurements and compare like-for-like machines and CPU settings.

### Local reference run

Measured on Windows amd64, Go 1.26.6, Intel Core i5-12450HX, with four Go processors and the two-second command above. Each row is a separate benchmark. These numbers describe a local HTTP test without TLS, public DNS or Render networking. The production default rate limit is 100 requests per second.

| Workload | Result | Allocated bytes per request |
| --- | ---: | ---: |
| Sequential latency, 64 B | 0.1904 ms | 14,485 |
| Throughput, 1 MiB, 4 workers | 1,496.17 MB/s | 14,933 |
| Concurrency, 1 KiB, 4 workers | 17,001 requests/s | 14,337 |
| Concurrency, 1 KiB, 16 workers | 16,457 requests/s | 14,478 |
| Sequential allocation test, 1 KiB | 4,624 requests/s | 14,478 |
| Sequential allocation test, 4 MiB | 175.4 requests/s | 15,769 |

Increasing the sequential response size from 1 KiB to 4 MiB added about 1.3 KiB of allocation per request in this run. The relay copies responses through pooled 32 KiB buffers. More workers did not improve throughput in the 1 KiB test, so measure before raising concurrency.

## Project layout

- [cmd/relay](cmd/relay) handles startup, network timeouts and graceful shutdown.
- [internal/config](internal/config) validates environment variables and hashes the token.
- [internal/egress](internal/egress) validates origins and pins connections to checked addresses.
- [internal/relay](internal/relay) handles admission, streaming, pooling, metrics, availability and integration benchmarks.
- [internal/relay/web](internal/relay/web) contains the embedded HTML, CSS and vanilla JavaScript. Rebuild after editing assets.
