# MangaHub contracts

The shared reference for everything that crosses a process or ownership boundary. If you need to change something here, change this file in the same PR and say so in the PR description.

Status: **stable**. Wire formats and the Go integration points below are fixed; placeholders ship in the code so everything builds and runs before partner code lands.

## Configuration

All addresses come from environment variables (see `.env.example`). Never hardcode them outside `internal/platform/config`. Each program first calls `config.LoadDotEnv(".env")`, which loads `KEY=VALUE` lines from `.env` in the working directory without overriding variables already set; a missing file is ignored and a malformed line stops startup.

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
| `JWT_SECRET`, `JWT_TTL` | none, `24h` | backend |
| `BACKEND_DB_PATH` | `./var/backend.db` | backend (`users`, `user_library`, `discussion_messages`) |
| `CATALOG_DB_PATH` | `./var/catalog.db` | catalog (`manga`) |
| `SEED_PATH` | `./data/seed.json` | catalog, imported only when `manga` is empty |
| `ADMIN_USERNAME`, `ADMIN_PASSWORD` | `admin`, none | backend; seeds the admin account at startup if no account has that username (case-insensitive) and never changes an existing one. Skipped with a warning when the password is empty or the username belongs to a non-admin account. A username or password that breaks the register rules stops the backend at startup |
| `BACKEND_HOST` | `localhost` | tui; HTTP base URL is `http://BACKEND_HOST:<HTTP_ADDR port>`, TCP sync dials `BACKEND_HOST:<TCP_ADDR port>`, UDP `BACKEND_HOST:<UDP_ADDR port>`, WebSocket `ws://BACKEND_HOST:<HTTP_ADDR port>/ws` |

The TUI reads `BACKEND_HOST` and the same port variables.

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

Errors use one envelope. Clients branch on `code`; `message` is English text and may change.

```json
{"error": {"code": "invalid_chapter", "message": "chapter must be between 0 and 1100"}}
```

| Status | When |
|---|---|
| 400 | invalid input |
| 401 | missing or invalid token |
| 403 | authenticated but not allowed (for example non-admin release) |
| 404 | unknown manga, library entry or route |
| 409 | username taken, manga already in library |
| 500 | unexpected server error (code `internal`) |
| 501 | feature placeholder not yet implemented |
| 503 | catalog unavailable or deadline exceeded |

Each code belongs to one status. Both are defined together in `internal/platform/httpx`, and handlers pass only the code: `httpx.Error(c, httpx.CodeMangaNotFound, "manga not found")`. Add a code only when a client would act differently on it:

| Status | Codes |
|---|---|
| 400 | `invalid_body`, `invalid_input`, `invalid_argument`, `invalid_status`, `invalid_chapter` |
| 401 | `unauthorized`, `invalid_credentials` |
| 403 | `forbidden` |
| 404 | `not_found` (unknown route), `manga_not_found`, `entry_not_found` |
| 409 | `username_taken`, `already_in_library` |
| 500 | `internal` |
| 503 | `catalog_unavailable`, `discussion_unavailable` |

The exception is `websocket_upgrade_failed` on `/ws`: the WebSocket library chooses its status, so it is sent with `httpx.ErrorWithStatus`.

Library status values: `plan-to-read`, `reading`, `completed`.

### Request and response bodies

A user object is `{"id":"u_...","username":"alice","is_admin":false}`. A manga object has the gRPC fields: `{"id","title","author","genres":[...],"status","total_chapters","description"}`. A library entry is:

```json
{"manga_id":"one-piece","title":"One Piece","status":"reading","current_chapter":25,"total_chapters":1100,"version":2,"updated_at":"2026-12-07T10:00:00Z"}
```

| Request | Success | Errors |
|---|---|---|
| `POST /api/auth/register` `{"username":"alice","password":"secret123"}` | 201 `{"user":{...}}`; the username is stored as typed but compared case-insensitively, so `Alice` and `alice` are the same account for register and login | 400 `invalid_input` (username empty after trimming or longer than 32 characters, password shorter than 8 characters or longer than 72 bytes, the bcrypt limit), 409 `username_taken` |
| `POST /api/auth/login` `{"username","password"}` | 200 `{"token":"<jwt>","user":{...}}` | 400 `invalid_input`, 401 `invalid_credentials` (same response for an unknown user and a wrong password) |
| `GET /api/manga?q=one&limit=20` | 200 `{"manga":[...]}`, `[]` when nothing matches | 400 `invalid_input` (`limit` not an integer in 1..50; default 20), 503 `catalog_unavailable` |
| `GET /api/manga/:id` | 200 `{"manga":{...}}`, header `X-Cache: HIT` or `MISS` | 404 `manga_not_found`, 503 `catalog_unavailable` |
| `GET /api/library` | 200 `{"entries":[...]}`, `[]` when empty, in the order added; `title` and `total_chapters` come from the catalog. An entry whose manga the catalog no longer has is still listed, with `title` `""` and `total_chapters` 0 (logged as a warning) | 503 `catalog_unavailable` (entries are not returned without their catalog fields) |
| `POST /api/library` `{"manga_id":"one-piece","status":"reading"}` (`status` optional, default `plan-to-read`) | 201 `{"entry":{...}}` with `current_chapter` 0 and `version` 1 | 400 `invalid_body` (`manga_id` missing or empty) or `invalid_status`, 404 `manga_not_found`, 409 `already_in_library`, 503 `catalog_unavailable` |
| `PUT /api/library/:mangaId/progress` `{"current_chapter":25,"status":"reading"}` (`current_chapter` required; `status` optional, keeps the current one), optional header `X-Session-ID` | 200 `{"entry":{...}}`, `version` increased by 1 | 400 `invalid_body` (`current_chapter` missing or not an integer), `invalid_chapter` (outside 0..`total_chapters`) or `invalid_status`, 404 `entry_not_found` (not in the caller's library, checked before the catalog, so also for an unknown manga), 503 `catalog_unavailable` |

A body that is not exactly one JSON object, or is larger than 1 MiB, is 400 `invalid_body`. The user is always the token's subject; a `user_id` in a body is ignored.

Request bodies must be exactly one JSON object; trailing data is a 400.

Admin release:

```
POST /api/admin/manga/one-piece/release
Authorization: Bearer <admin jwt>
{"total_chapters": 1201}

200 {"manga": {"id":"one-piece","title":"One Piece","author":"...","genres":["..."],"status":"...","total_chapters":1201,"description":"..."}}
```

`total_chapters` must be a positive integer no larger than 2147483647, the proto `int32` range (400 `invalid_chapter`); the catalog rejects a count not greater than the current one (400 `invalid_argument`). Order: verify token, check admin (403), validate body, gRPC `UpdateChapters`, then `ChapterNotifier`. A notifier failure is logged and does not fail the release.

## TCP progress sync (`TCP_ADDR`)

- Framing: one JSON object per line, terminated by `\n`. TCP is a byte stream, so readers must split on newlines (for example `bufio.Scanner`), not on `Read` boundaries.
- The first client message must authenticate within 5 seconds, otherwise the server closes the connection.
- A first message that is not a valid `auth` object closes the connection without a reply.
- Token expiry is checked only at auth: an open session keeps receiving events until it disconnects.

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

- Gorilla WebSocket. The handshake carries `Authorization: Bearer <token>`; the shared JWT middleware rejects a missing, invalid or expired token with 401 before upgrading. JWT expiry is checked at the handshake. An open connection keeps the identity verified at upgrade until it disconnects.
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
{"type":"history","room":"general","user":"bob","text":"Who is reading?","ts":1764990000}
{"type":"members","room":"general","users":["alice","bob","charlie"]}
```

- Membership is enforced server-side: a `chat` for a room the connection has not joined is rejected, and messages in room X never reach room Y.
- Membership belongs to a connection. One connection may be in up to 16 rooms at once; a `join` of a new room beyond that receives `{"type":"error","message":"room limit of 16 reached"}`. A repeat join of a held room is still confirmed. Connections using the same JWT join and leave independently. The server uses the verified username for `user` and sets `ts` on chat events in Unix seconds. The server ignores client-supplied identity and timestamps.
- A first `join` sends `joined` to the room, including the sender. A duplicate `join` confirms membership to the sender only. A successful `leave` sends `left` to the remaining members and to the sender as an acknowledgement. Chat is echoed to the sender. A connection outside the room receives an `error` for a rejected `chat` or `leave`.
- After the `joined` of a first `join`, the joining connection alone receives the room's last 50 chat messages as `history` events, oldest first, with their original `ts`. A duplicate `join` gets no replay.
- Every membership change sends `members` to everyone then in the room: after a first `join` (to all members, including the joiner after its replay), and after a `leave` or disconnect (to the remaining members, following the `left`). `users` lists the room's distinct usernames, sorted; several connections of one account appear once. A connection that leaves gets no `members` for that room.
- The server removes a disconnected client from every room and sends one `left` to the remaining members of each room. Membership changes and event enqueue are ordered together. An event queued before a client leaves may still arrive. Delivery can end early if a connection fails, its queue fills, or the backend shuts down.
- Chat messages are stored in the backend database (`discussion_messages`) and survive a restart. Only chat is stored, not joins or leaves. The hub caches the last 50 messages of up to 1024 rooms in memory and reads the database when a room is joined that is not cached. A message is written after it is delivered; a failed write is logged and the message stays in the cache.
- Send one JSON object per UTF-8 WebSocket text message. Room names are trimmed, case-sensitive, capped at 64 bytes and must contain no control characters. Chat text must contain a non-whitespace character and fit within 4 KiB after JSON decoding. Malformed JSON or invalid commands receive `error`. Invalid UTF-8 text closes the connection with code 1007. A message larger than 32 KiB closes it with code 1009.
- The server sends Ping every 20 seconds and closes an unresponsive connection after the 60-second read deadline. Clients must keep reading so their WebSocket library can answer Ping with Pong. Handshake and write deadlines are 5 seconds. Each connection can queue 128 outgoing events, enough for a join's replay. If its queue fills, the server closes that connection so it cannot hold up the room.

The F4 TUI joins one room at a time. General uses `general`; manga rooms use the catalog's manga IDs. Selecting a room does not join it until Enter. The TUI connects after login and keeps reading when F4 is hidden. After loss of the socket it clears the room and chat buffer, reconnects with bounded backoff for transient failures, and waits for an explicit join. A 401 at the WebSocket handshake stops reconnecting and ends the login through `deps.Expired`, like any other authenticated call. The room list shows the first page of `GET /api/manga` (20 rooms by default). The screen displays the last 100 events of the current membership and displays outgoing chat only when the server echoes it. `history` lines look like chat, with the date for messages older than today. The room header `# <room title>` confirms the client's own join, which is not listed in the chat. On joining, the chat says who else is there ("bob and charlie are here", or "No one else is here"); this line follows the replayed history and is written only once per join; later joins and leaves of others show as their own lines. The room list shows the joined room in green, and draws its selection bar only while the list has the cursor. Focus follows the task: search results move focus to the room list with the first match selected, a confirmed join moves it to the message box, and leaving moves it back to the list. Tab cycles search, room list, chat, message; arrow keys move only within a box, and in the room list they wrap from the first room to the last and back. All problems share one red line directly above the message box. While the socket is down it shows the connection state: "Connecting…", "Can't reach the server. Retrying." or "Lost connection to the server. Retrying."; protocol failures keep their reason. While connected it shows problems with the user's own actions. Nothing is shown while everything is fine.

The TUI sends two ordered `leave` commands when it leaves a confirmed room. K03 processes commands from each connection in order, orders membership changes and event enqueue under the hub lock, and writes application events in FIFO order. The second command returns a private `not a member of room <id>` error after the earlier events from that membership. The client consumes that reply as confirmation, then may join the destination. A `left` broadcast alone cannot confirm departure because several connections may share the same username. A timeout or unexpected response invalidates the transition and the client does not automatically join the destination. This uses the existing messages and does not change the wire format.

If a socket fails, chat sent just before may be lost. The TUI does not warn about it: rejoining replays the room's last 50 messages, which shows whether a send arrived. Chat is never resent automatically.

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

Placeholder implementations ship in the code so the app runs before the partner's code lands. Partner PRs replace the placeholder bodies and keep the signatures; a signature change goes through this file.

Release event and port (`internal/catalog/domain`):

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

Token verification (`internal/identity/domain`), shared by HTTP, TCP and UDP:

```go
type Claims struct {
    UserID   string
    Username string
    IsAdmin  bool
}

type TokenVerifier interface {
    Verify(token string) (Claims, error) // any failure: ErrInvalidToken
}
```

UDP notifications (`internal/notification/transport`, placeholder `udp_server.go`). `cmd/backend` constructs it, runs `Run` in its own goroutine and passes the server as the release use case's `ChapterNotifier`:

```go
func NewUDPServer(addr string, verifier identitydomain.TokenVerifier, log *slog.Logger) *UDPServer
func (s *UDPServer) Run(ctx context.Context) error // blocks until ctx is cancelled; error only if it cannot start
func (s *UDPServer) NotifyChapterReleased(ctx context.Context, ev catalogdomain.ChapterReleased) error
```

WebSocket discussion (`internal/discussion/transport`). `cmd/backend` mounts one discussion server behind the shared JWT middleware. Authentication is checked before upgrade and the handler gets the verified identity with `identitytransport.ClaimsFrom(c)`. The package-level registration function remains available and creates an independent hub for the router:

```go
func RegisterRoutes(r gin.IRoutes, requireUser gin.HandlerFunc)
```

The backend creates and retains a `Server` with `NewServer(log, store)`, where `store` is `discussioninfra.NewMessageStore(db)` after `discussioninfra.Migrate(db)` (nil keeps history in memory only, as `RegisterRoutes` does), and mounts it with `server.RegisterRoutes(r, requireUser)`. On shutdown it calls `server.Shutdown(ctx)` alongside HTTP shutdown, with the same five-second budget. The discussion server rejects new authenticated upgrades with 503 after shutdown starts, closes existing WebSockets, and waits for admitted handlers and their writers. An upgrade already in progress may finish its handshake and then be closed. Repeated shutdown calls wait for the same cleanup.

Progress events (`internal/library/domain`). The library use case calls the publisher only after the change is committed; `sync` implements it over TCP. A publish error is logged and does not fail the request.

```go
type ProgressUpdated struct {
    UserID          string
    MangaID         string
    Chapter         int
    Status          Status // plan-to-read | reading | completed
    Version         int
    OriginSessionID string // X-Session-ID of the updating session; it is skipped
}

type ProgressPublisher interface {
    PublishProgress(ctx context.Context, ev ProgressUpdated) error
}
```

SQLite (`internal/platform/sqlite`): `Open(path)` creates the parent directory and enforces foreign keys. Each context creates its own tables from its `infra` package; `cmd/backend` creates identity's `users` before library's `user_library`, which references it.

HTTP helpers (`internal/platform/httpx`): `Error(c, status, code, message)` writes the error envelope; `DecodeJSON(c, &v)` decodes one JSON object and rejects trailing data and bodies over 1 MiB.

TUI (`internal/tui`): every screen implements `Screen` and is registered with the shell.

```go
type Screen interface {
    Name() string
    Root() tview.Primitive
    OnShow() // runs on the UI goroutine each time the screen is shown
}

type Dispatcher interface {
    Dispatch(f func()) // never blocks; f runs on the UI goroutine, in call order, then redraws
}
```

Network goroutines must never touch tview widgets directly: they call `Dispatch(func() { ... })`. Do not call `app.QueueUpdateDraw` yourself: it blocks until the UI loop runs `f`, so calling it from the UI goroutine (key handlers, `OnShow`) deadlocks.

Shell and shared state (`internal/tui`). `cmd/tui` builds one `Shell`, one `Session`, one `Dispatcher` and one `Guard`, and registers every screen before the UI starts. Partner screens register under these names so the global keys reach them; until a name is registered its key shows "not available yet". Shortcuts work only after login; the footer lists them.

| Key | Screen name constant | Value | Owner |
|---|---|---|---|
| (start, and after logout) | `ScreenLogin` | `login` | Van Tran |
| F2 | `ScreenBrowser` | `browser` | Van Tran |
| (Enter in Browser) | `ScreenDetails` | `details` | Van Tran |
| F3 | `ScreenLibrary` | `library` | Van Tran |
| F4 | `ScreenDiscussion` | `discussion` | Khoi Nguyen |
| F5 | `ScreenNotifications` | `notifications` | Khoi Nguyen |
| F6 | `ScreenStatus` | `status` | Khoi Nguyen |
| F10 | Logout (action) | | Van Tran |

```go
func (s *Shell) Register(sc Screen) error // unique names
func (s *Shell) Show(name string) error   // UI goroutine only; ErrUnknownScreen for an unregistered name
func (s *Shell) SetStatus(msg string)     // UI goroutine only; one-line status under the screens, cleared by the next Show

type LoginEvent struct { Token string; User User; Gen uint64 }

func (s *Session) Token() string                      // JWT for UDP subscribe and the WebSocket handshake; "" when logged out
func (s *Session) User() User                         // ID, Username, IsAdmin
func (s *Session) OnLogin(f func(LoginEvent))         // start UDP / WebSocket clients here
func (s *Session) OnLogout(f func())                  // stop them here
func (s *Session) SyncState() syncclient.State        // TCP: Status (disconnected|connecting|connected|auth failed), SessionID, Err
func (s *Session) WatchSync(f func(syncclient.State)) // f(current state) once now, then every change

func (g *Guard) Go(f func()) // start every goroutine through it: a panic is logged and the app stops cleanly
```

- `OnLogin` and `OnLogout` hooks run in call order on a session goroutine, never on the UI goroutine and never under the session lock, so they may block briefly (dial, close). They must not touch widgets: use `Dispatch`.
- Logout (F10), a TCP `auth_error` (expired token) and a 401 from an authenticated HTTP call end the login through the same path: each fires `OnLogout`, clear the session and show Login; Login then shows "✓ Logged out." in green after F10, or "Session expired. Log in again." in red for the other two, under its box.
- Each login has a generation (`LoginEvent.Gen`). Only the TCP sync client reports `SetSyncState(gen, state)`; reports from a replaced login are ignored.
- Backend addresses for partner clients come from `config.Config`: `BackendUDPAddr()` (`BACKEND_HOST:<UDP_ADDR port>`) and `BackendWSURL()` (`ws://BACKEND_HOST:<HTTP_ADDR port>/ws`).
- Registration: Khoi adds his screens in his own PR inside the block marked `// Partner screens (Khoi Nguyen): ...` in `cmd/tui/main.go`. It includes the shared dispatcher, session, config, logger and guard. Discussion also uses the existing API client, focus callback and authenticated HTTP expiration handler. Van Tran approved the `internal/tui/notificationstui` and `internal/tui/discussionstui` imports for K02 and K04. Van Tran owns the rest of `cmd/tui`.
- K05 can read `discussionstui.Screen.WSState()` for a thread-safe WebSocket status snapshot. A connected socket may be outside a room. The shared TCP state APIs are still dedicated to sync.

### F6 Connection Status

Khoi owns `internal/tui/statusstui`. Van approved its import and registration within the partner block in `cmd/tui/main.go`. Construct it after Notifications and Discussion, append it to `partner`, and defer `Close` so its worker stops before those screens close.

```go
type Deps struct {
    Session  *tui.Session
    Dispatch tui.Dispatcher
    Guard    *tui.Guard
    UDPState func() notificationclient.State
    WSState  func() discussionclient.State
    TCPAddr  string // cfg.BackendTCPAddr()
    UDPAddr  string // cfg.BackendUDPAddr()
    WSURL    string // cfg.BackendWSURL()
}

func New(deps Deps) *Screen
func (s *Screen) Close()
```

Supply the existing `notifications.UDPState` and `discussion.WSState` method values. F6 reads TCP through `Session.SyncState()`. The table has the columns Protocol, Feature, Server and Status, three cells apart, one row each for TCP (Progress sync), UDP (Notifications) and WebSocket (Discussion). Server shows the configured address each client talks to (the WebSocket URL without `ws://`), in a column as wide as the longest address. Only Status is colored. F6 shows no rooms, error text or TCP session ID: rooms and chat problems appear in F4, subscription problems in F5. UDP Subscribed records a subscribe acknowledgement, Unconfirmed preserves subscription uncertainty, and Unavailable reports a local client failure.

`OnShow` reads immediately. One guarded worker samples every 500 ms while the screen's root has focus. The frame retains focus because its table and text have no focus targets. Blur pauses sampling. F6 compares displayed values, coalesces refresh work into one pending callback, and applies widget changes through Dispatcher. Each callback reads fresh state. Generation checks reject samples crossing a login change, while the three protocol snapshots remain independently observed. Short states can complete between samples, and authentication failure can immediately lead to the existing session-expiry path.

`Close` is idempotent, cancels the worker, and waits outside the screen mutex. Worker cleanup is independent of UI callback processing. A callback checks visibility and closure before updating widgets. In a narrow terminal the Table truncates values, retaining complete values for later enlargement.
