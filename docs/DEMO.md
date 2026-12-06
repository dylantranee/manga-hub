# MangaHub live demo script

The run order for the live demo (Wed 23 Dec). It covers every row marked **Demo** in [TEST-MATRIX.md](TEST-MATRIX.md), which are the spec's "Show:" items. Each owner presents and explains their own parts. The Row column keeps the matrix and report traceable. Each act ends with **Concepts**: the spec's "key concept being assessed" for that protocol, as talking points for the presenter.

Steps marked **Khoi** depend on the Discussion, Notifications and Connection Status screens; Khoi fills in their exact keys in his PR. Everything else runs on `main` today.

Total time is about 18 minutes. If the slot is shorter, cut the parts marked *optional* first (Redis is an optional extension in the spec).

## Before the demo

1. Pull `main` and check that `.env` sets `JWT_SECRET` and `ADMIN_PASSWORD`.
2. Start from an empty backend database so that registration is live: delete `var/backend.db*`. Keep `var/catalog.db`, or delete it too and let the catalog re-import the seed.
3. Open seven terminals in the repository root and start them in this order:

| Terminal | Command | Wait for |
|---|---|---|
| T0 Redis | `redis-server` | `Ready to accept connections` |
| T1 Catalog | `go run ./cmd/catalog` | `catalog listening` |
| T2 Backend | `go run ./cmd/backend` | `http listening`, `tcp sync listening` |
| T3 TUI A | `go run ./cmd/tui` | Login screen |
| T4 TUI B | `go run ./cmd/tui` | Login screen |
| T5 TUI C | `go run ./cmd/tui` | Login screen |
| T6 Commands | (spare, for `cmd/release`) | |

Arrange A and B side by side, with C, T1 and T2 visible. Stop `brew services` Redis first if it is running, so T0 owns port 6379.

## Act 1: accounts, HTTP and gRPC (Van, about 4 min)

| Row | Do | Point out |
|---|---|---|
| F06-2 | Show T1 | The catalog is a separate process with its own SQLite (`db=./var/catalog.db`); the backend has no catalog database |
| F01-1 | In A, type `alice` / `alicepass1`, press Register, then Login | "Account alice created", then the Manga Browser opens: 201, then 200 with a JWT |
| F01-2 | In B, log in as `alice` with a wrong password | A red error, and B stays on Login (401). Then log in correctly |
| F01-1 | In C, register and log in as `bob` / `bobpass12` | Second account for the privacy checks |
| F01-6 | In T6: `curl -i localhost:8080/api/library` | `401` with `{"error":{"code":"unauthorized","message":"missing bearer token"}}`: protected routes need the JWT. The TUI sends it as `Authorization: Bearer ...` on every call |
| F02-1, F06-3 | In A, search `one`, press Down, move with the arrow keys | Matching list. T1 logs an `rpc` line for `SearchManga`: the TUI → Gin → gRPC path |
| F06-1 | Open `proto/catalog/v1/catalog.proto` in an editor | The contract: `SearchManga`, `GetManga`, `UpdateChapters`. `catalog.pb.go` and `catalog_grpc.pb.go` are generated from it (`go generate ./proto/...`), and both processes use those typed stubs |
| F02-2, F07-1 | Press Enter on One Piece, Esc, Enter again | Title, author, genres, status, 1200 chapters, description. `X-Cache: MISS`, then `HIT`, and only the first visit logs `GetManga` in T1 (*optional*: Redis) |
| F02-3 | Esc, search `zzzz` | "No results", 200 with an empty list |

**Concepts.** HTTP: request/response with methods by intent (`POST` register/login, `GET` search/details, `PUT` progress), status codes for each outcome (201, 200, 400, 401, 404, 409, 503), a JWT (HS256, user ID and `is_admin` in its claims) checked on every protected route, and passwords stored as bcrypt hashes. gRPC: Gin is a gRPC client of a separate process, the `.proto` is the contract, and calls are typed, not JSON.

## Act 2: library and progress sync over TCP (Van, about 3 min)

| Row | Do | Point out |
|---|---|---|
| F03-1 | In A, open One Piece, press `a`, then F3 | One Piece in My Library, `plan-to-read`, chapter 0 (201) |
| F03-7 | In B, press F3 | B lists the same entry: same account |
| F03-7 | In A, Enter on One Piece, set Chapter `25` and Status `reading`, Save | B updates on its own and shows "Synced from another session": a TCP push after the database write, no polling |
| F03-8 | Show C (bob), F3 | Nothing arrived: the push goes only to alice's other sessions |
| F03-6 | In A, set Chapter `-1`, Save; then `1201`, Save | Both rejected (400 `invalid_chapter`); B does not change |

**Concepts.** TCP: each TUI keeps one long-lived, connection-oriented socket to the backend and authenticates with its JWT in the first message. TCP is a byte stream, so events are framed as one JSON object per line ending in `\n`, and the reader splits on newlines, not on `Read` boundaries. The server serves many clients concurrently, routes an event only to the same user's other sessions, and pushes it only after the database write commits. The `version` field increases with each change, so stale events are ignored.

## Act 3: chapter release, notifications and cache (Khoi and Van, about 3 min)

| Row | Do | Point out |
|---|---|---|
| F04-1, F04-2 | **Khoi:** subscribe A and B to notifications; leave C unsubscribed | Each TUI sends a UDP subscription datagram |
| F04-8 | In T6: `go run ./cmd/release one-piece 1201` | "Released One Piece (one-piece): 1201 chapters". T1 logs `UpdateChapters` (Van: admin endpoint → gRPC) |
| F04-1, F04-2 | **Khoi:** show A, B and C | A and B show an in-app `new_chapter` notification; C shows nothing |
| F07-2 | In A, open One Piece again | `X-Cache: MISS` and 1201 chapters: the release cleared the cache (*optional*: Redis) |
| F06-4 | In T6: `go run ./cmd/release nope 5` | "manga not found": gRPC `NotFound` in T1, 404 from Gin |
| F04-4 | **Khoi:** close a subscribed TUI without unsubscribing, then `go run ./cmd/release one-piece 1202` | The backend logs the dead address and skips it; the other subscriber still gets the notification; the backend keeps running |

**Concepts.** UDP (**Khoi**): datagrams with no connection; the server records each subscriber's return address from its subscription datagram; delivery is best-effort, so a datagram can be lost and nothing retries it, and the demo must not claim guaranteed delivery; a dead receiver is skipped. Redis (Van): cache-aside, where a MISS reads through gRPC and stores the copy, entries expire after the TTL (`CACHE_TTL`, 30s), and a release deletes the cached copy. The catalog SQLite stays the source of truth.

## Act 4: live discussion (Khoi, about 3 min)

| Row | Do | Point out |
|---|---|---|
| F05-1 | **Khoi:** A (alice) and C (bob) join `general` and exchange messages | Each message appears immediately on the other side |
| F05-6 | **Khoi:** type in A while C sends | A stays responsive |
| F05-2 | **Khoi:** B joins another room | B sees nothing from `general` |
| F05-4 | **Khoi:** quit C | The room shows bob left; A keeps chatting |
| X-4 | **Khoi:** open Connection Status (F6) in A | TCP, UDP and WebSocket state |

**Concepts.** WebSocket (**Khoi**): the client opens `GET /ws` with its JWT and the HTTP connection is upgraded; afterwards both sides send at any time (full-duplex). The hub registers, broadcasts per room and unregisters clients, so rooms are isolated and a disconnect is cleaned up (connection lifecycle). Compare with TCP in Act 2: both are long-lived, but TCP carries private progress sync and WebSocket carries shared chat.

## Act 5: faults and persistence (Van, about 4 min)

| Row | Do | Point out |
|---|---|---|
| F07-4 | Ctrl+C in T0. In A, open One Piece | Still loads, `X-Cache: MISS`; T2 logs cache warnings. Restart `redis-server` (*optional*: Redis) |
| F02-6, F06-6 | Ctrl+C in T1. In A, F2, search `one` | Within about 2s (`GRPC_TIMEOUT`): "catalog service unavailable, try again" (503). The TUI stays usable |
| F06-8 | Restart T1 (`go run ./cmd/catalog`), search again | Results within about a second, with no backend restart |
| F01-8 | Ctrl+C in T2, restart it. In A, F10, log in as `alice`, F3 | Login works and One Piece is still at chapter 25: data is in SQLite |
| X-1 | (shown throughout) | Every screen is reachable by keyboard, and the help line at the bottom of each screen names its keys |

**Concepts.** gRPC deadlines: every catalog call carries `GRPC_TIMEOUT` (2s), so a stopped catalog becomes a controlled 503 instead of a hang, and the client reconnects on its own. HTTP persistence: accounts and libraries live in the backend SQLite, so a restart loses nothing.

## If something goes wrong

- **A TUI freezes or draws garbage:** quit it with Ctrl+C, start it again in the same terminal and log in. The account and library are kept.
- **`cmd/release` says the count must be greater:** an earlier release already raised it, so use a higher number.
- **"username taken" on register:** the backend database was not deleted before the demo. Log in instead.
- **Ports in use:** a previous run is still going. Stop it, or check with `lsof -iTCP -sTCP:LISTEN -n -P | grep -E ':(8080|909[0-2]|6379)'`.

Not part of the live demo: X-8 (fresh clone, follow the README), checked on 18 Dec.
