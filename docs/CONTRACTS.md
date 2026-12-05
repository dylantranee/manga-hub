# MangaHub contracts

The shared reference for everything that crosses a process or ownership boundary. If you need to change something here, change this file in the same PR and say so in the PR description.

Status: **stable**. Wire formats and Go integration points below are what the code implements.

## Configuration

All addresses come from environment variables (see `.env.example`). Never hardcode them outside `internal/platform/config`.

| Variable | Default | Used by |
|---|---|---|
| `HTTP_ADDR` | `:8080` | backend (HTTP + `/ws`) |
| `TCP_ADDR` | `:9090` | backend (progress sync) |
| `UDP_ADDR` | `:9091` | backend (notifications) |
| `GRPC_ADDR` | `:9092` | catalog |
| `CATALOG_GRPC_TARGET` | `localhost:9092` | backend |
| `GRPC_TIMEOUT` | `2s` | backend, deadline on every catalog call |
| `REDIS_ADDR` | `localhost:6379` | backend |
| `CACHE_TTL` | `30s` | backend |
| `JWT_SECRET`, `JWT_TTL` | none (required), `24h` | backend |
| `BACKEND_HOST` | `localhost` | TUI |

The TUI reads `BACKEND_HOST` plus the ports from the same `*_ADDR` variables (`config.Client`: `HTTPBaseURL()`, `WebSocketURL()`, `TCPAddress()`, `UDPAddress()`).

## Identity

- Login returns a JWT (HS256). Claims: `sub` (user ID), `username`, `is_admin`, `exp`.
- HTTP and the WebSocket handshake send it as `Authorization: Bearer <token>`.
- TCP and UDP send it inside the first / subscribe message (below).
- Servers always take the user from the verified token, never from a client-supplied user ID.

## HTTP (Gin, JSON)

| Method | Path | Auth | Purpose |
|---|---|---|---|
| POST | `/api/auth/register` | none | Create account |
| POST | `/api/auth/login` | none | Return JWT |
| GET | `/api/manga?q=` | user | Search catalog via gRPC |
| GET | `/api/manga/:id` | user | Details via gRPC (Redis cache-aside, `X-Cache: HIT\|MISS`) |
| GET | `/api/library` | user | List own library |
| POST | `/api/library` | user | Add manga to own library |
| PUT | `/api/library/:mangaId/progress` | user | Save progress, then TCP push |
| POST | `/api/admin/manga/:id/release` | admin | gRPC `UpdateChapters`, then UDP `new_chapter` |
| GET | `/api/health` | none | Health check |
| GET | `/ws` | user | WebSocket upgrade for discussion |

Errors use one envelope and these statuses:

```json
{"error": {"code": "invalid_chapter", "message": "chapter must be between 0 and 1100"}}
```

| Status | When |
|---|---|
| 400 | invalid input |
| 401 | missing or invalid token |
| 403 | authenticated but not allowed (for example non-admin release) |
| 404 | unknown manga or library entry |
| 409 | username taken, manga already in library |
| 503 | catalog unavailable or deadline exceeded |

Write errors with `httpx.Abort(c, status, code, message)` from `internal/platform/httpx` so every endpoint uses this envelope.

Release endpoint: body empty (release the next chapter) or `{"total_chapters": N}`. Response `200 {"manga": {...}}`. Errors: `invalid_input` 400, `invalid_release` 400 (N not greater than the current count), `manga_not_found` 404, `catalog_unavailable` 503.

Library status values: `plan-to-read`, `reading`, `completed`.

## TCP progress sync (`TCP_ADDR`)

- Framing: one JSON object per line, terminated by `\n`. TCP is a byte stream, so readers must split on newlines (for example `bufio.Scanner`), not on `Read` boundaries.
- The first client message must authenticate within 5 seconds, otherwise the server closes the connection.

```json
{"type":"auth","token":"<jwt>"}
{"type":"auth_ok","user_id":"u_123","session_id":"s_abc"}
{"type":"auth_error","message":"invalid token"}
```

- After a successful `PUT /api/library/:mangaId/progress` is committed to SQLite, the server pushes to every other connected session of the **same user** (never to other users):

```json
{"type":"progress_updated","manga_id":"one-piece","chapter":25,"status":"reading","version":2}
```

- `version` increases monotonically per library entry; clients ignore an event whose `version` is not newer than what they show.
- The TUI sends its `session_id` in the `X-Session-ID` header on the progress PUT so the originating session is skipped.

## UDP notifications (`UDP_ADDR`), owner Khoi Nguyen

- One JSON object per datagram. Best-effort: no delivery guarantee, and nothing in the system may depend on a notification arriving.
- Client to server:

```json
{"type":"subscribe","token":"<jwt>"}
{"type":"unsubscribe","token":"<jwt>"}
```

- Server to client:

```json
{"type":"subscribed"}
{"type":"unsubscribed"}
{"type":"error","message":"invalid token"}
{"type":"new_chapter","manga_id":"one-piece","title":"One Piece","chapter":1101}
```

- The server records the datagram's source address for that user's session and sends `new_chapter` only to subscribed addresses. A send failure to one address is logged and skipped; it must not stop the others or crash the server.

## WebSocket discussion (`GET /ws` on `HTTP_ADDR`), owner Khoi Nguyen

- Gorilla WebSocket. The handshake carries `Authorization: Bearer <token>`; the shared JWT middleware rejects it with 401 before upgrading.
- Client to server:

```json
{"type":"join","room":"general"}
{"type":"leave","room":"general"}
{"type":"chat","room":"general","text":"Chapter 26 is out!"}
```

- Server to client:

```json
{"type":"joined","room":"general","user":"alice"}
{"type":"left","room":"general","user":"bob"}
{"type":"chat","room":"general","user":"alice","text":"Chapter 26 is out!","ts":1765000000}
{"type":"error","message":"not a member of room general"}
```

- Membership is enforced server-side: a `chat` for a room the connection has not joined is rejected, and messages in room X never reach room Y.
- Disconnected clients are unregistered and their rooms notified with `left`.

## gRPC catalog (`GRPC_ADDR`)

File: `proto/catalog/v1/catalog.proto` (lands in the contracts PR). Unary RPCs:

| RPC | Purpose |
|---|---|
| `SearchManga(query, limit)` | Title/author search |
| `GetManga(id)` | One record |
| `UpdateChapters(id, total_chapters)` | Chapter release; must be greater than the current count |

Manga fields: `id`, `title`, `author`, `genres`, `status`, `total_chapters`, `description`.

The backend sets a `GRPC_TIMEOUT` deadline on every call and maps statuses:

| gRPC status | HTTP |
|---|---|
| `NotFound` | 404 |
| `InvalidArgument` | 400 |
| `Unavailable`, `DeadlineExceeded` | 503 |

## Integration points for partner code

Every placeholder file starts with a `// PLACEHOLDER:` comment. Replace the placeholder, keep the exported names below, and delete the comment.

### Notification (UDP)

The port, in `internal/catalog/domain/manga.go`:

```go
type ChapterReleased struct {
    MangaID       string
    Title         string
    TotalChapters int
}

type ChapterNotifier interface {
    NotifyChapterReleased(ctx context.Context, ev ChapterReleased) error
}
```

- `catalog/app.Releaser` calls it once, only after `UpdateChapters` succeeded. A returned error is logged and does not fail the release (best-effort). Do not block for long inside it: it runs on the HTTP request.
- Placeholder to replace: `internal/notification/infra/placeholder.go` (`LogNotifier`).
- Wiring to edit: `cmd/backend/main.go`, the block marked "Notification context". Build your notifier there, start your UDP server with the `ctx` that is cancelled on shutdown, and pass the notifier to `NewReleaser`. Verify subscribe tokens with the `tokens` value (`identity/domain.TokenVerifier`).

### Discussion (WebSocket)

- Keep the signature in `internal/discussion/transport/routes.go`:

```go
func RegisterRoutes(r gin.IRoutes, requireUser gin.HandlerFunc)
```

- `requireUser` already returns 401 for a missing or invalid token before your handler runs. Get the user with `identitytransport.PrincipalFrom(c)` (`internal/identity/transport`).
- Wiring: `cmd/backend/main.go`, the line marked "Discussion context".

### TUI screens

From `internal/tui/screen.go`:

```go
type Screen interface {
    Name() string            // page name and menu label
    Root() tview.Primitive
    OnShow()                 // UI goroutine, each time the screen is shown
}

type SessionAware interface { // optional
    OnLogin(s Session)       // UI goroutine; start WS/UDP goroutines here, do not block
    OnLogout()               // UI goroutine; close connections
}
```

- Placeholders to replace: `internal/tui/screens/{discussion,notifications,status}/placeholder.go`. Keep `New(env *tui.Env) tui.Screen` and the `Name` constant.
- `Env` gives you `Config` (server addresses), `Log` (writes to `var/tui-<pid>.log`; never print to the terminal), `Session()`, `Navigate(name)`, `Notify(format, args...)` and `Post(func())`.
- Threading rule: network goroutines must change widgets only through `env.Post(func() { ... })` (it wraps `app.QueueUpdateDraw`). Never call `Post` from the UI goroutine (input handlers, `OnShow`, `OnLogin`): it waits for the UI loop and deadlocks. `Notify` is safe from anywhere.

### Testing before login exists

`tools/devtoken` prints a token signed with your `JWT_SECRET`:

```sh
go run ./tools/devtoken -user alice            # normal user
go run ./tools/devtoken -user admin -admin     # admin, for the release endpoint
MANGAHUB_DEV_TOKEN=$(go run ./tools/devtoken -user bob) go run ./cmd/tui   # TUI starts logged in
```

Trigger a release (catalog must be running once step 3 lands; until then it returns 503):

```sh
curl -X POST -H "Authorization: Bearer $(go run ./tools/devtoken -user admin -admin)" \
  http://localhost:8080/api/admin/manga/one-piece/release
```
