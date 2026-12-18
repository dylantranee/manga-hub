# MangaHub live demo script

The run order for the live demo (Wed 23 Dec). It covers every row marked **Demo** in [TEST-MATRIX.md](TEST-MATRIX.md), which are the spec's "Show:" items. Each owner presents and explains their own parts. The Row column keeps the matrix and report traceable. The Concept column names the spec's "key concept being assessed" that each step shows; say it out loud as you point it out.

Steps marked **Khoi** depend on the Discussion, Notifications and Connection Status screens; Khoi fills in their exact keys in his PR. Everything else runs on `main` today.

The full script below takes about 18 minutes. The presentation slot on 23 Dec is 10 minutes (about 1 minute of slides, 6 of demo, 3 of questions), so run the 6-minute version first. The rows it leaves out are answers for the questions.

## 6-minute version (23 Dec slot)

### Before your turn

Do all of this before the slot starts; nothing here counts against the 10 minutes.

1. Check that `.env` sets `JWT_SECRET` and `ADMIN_PASSWORD`. Stop `brew services` Redis if it is running, so T0 owns port 6379.
2. Delete `var/backend.db*` and `var/catalog.db`, so the catalog re-imports the seed (One Piece at 1200 chapters) and no library entry is left over.
3. Start T0 `redis-server`, T1 `go run ./cmd/catalog`, and T2 with a longer cache lifetime: `CACHE_TTL=10m go run ./cmd/backend`. With the default 30s, the cached copy expires before the release and the MISS after it would prove nothing.
4. In T6, run `go run ./cmd/release` once with no arguments. It prints its usage and changes nothing, but it builds the command so the real release starts at once.
5. Start three TUIs. Register `alice` / `alicepass1` and `bob` / `bobpass12`, then:
   - **A:** log out with F10 and leave it on Login, so the login is live.
   - **B:** logged in as `alice`, on F3 (empty Library).
   - **C:** logged in as `bob`, on F3 (empty Library).
6. Put every terminal in one window as tabs, in start order, so Cmd+1 to Cmd+7 jump to them: T0 Redis, T1 Catalog, T2 Backend, T6 Commands, A, B, C.

Browser note: F2 and Esc from Details put the cursor in the search box. Enter there runs the search and moves to the results; a second Enter opens Details.

### Run order (about 6 minutes)

Three blocks: Van 0:00 to 2:20, Khoi 2:20 to 4:30, Van 4:30 to the end.

| Time | Who | Protocol | Do | Point out |
|---|---|---|---|---|
| 0:00 | Van | HTTP, gRPC, Redis | In A, log in as `alice`. F2, type `one piece`, Enter, Enter. Esc, Enter, Enter | T2 logs one `request` line per call (`POST` login 200, `GET` search). T1 logs `SearchManga` and `GetManga`: the backend is a gRPC client of the catalog. Details show `X-Cache: MISS`, then `HIT`, and only the first visit logged `GetManga`: a HIT is served from Redis (cache-aside). Say this before the next step, because adding to the library also calls `GetManga` |
| 0:50 | Van | HTTP, TCP | In A, press `a`, then F3. In B, press F3 | `POST` library 201. B lists One Piece at chapter 0: same account. Each TUI holds one TCP connection to the backend, authenticated with its JWT |
| 1:15 | Van | TCP | In A, Enter on One Piece, set Chapter `25` and Status `reading`, Save. Press Cmd+6 for B without pressing a key there, then Cmd+7 for C | B shows "Synced from another session" without a refresh, which proves it updated by itself: the `PUT` commits to SQLite, then the server pushes one JSON line ending in `\n`. C (bob) gets nothing, and T2 logs the push to alice's session only |
| 1:55 | Van | Wrong input | In A, Enter on One Piece, set Chapter `1201`, Save | Red "Chapter must be between 0 and 1200." (400 `invalid_chapter`); nothing saved, B unchanged |
| 2:20 | Khoi | UDP | In A, F5, press `S`, wait for "Subscription acknowledged". In T6: `go run ./cmd/release one-piece 1201` | A's Notifications table gets a One Piece, chapter 1201 row. The release goes admin `POST` → gRPC `UpdateChapters` → one UDP datagram to each subscribed address, best-effort |
| 3:10 | Khoi | WebSocket | B: F4, Tab to Search, type `one piece`, Enter (the bar moves to One Piece), Enter to join. Then A and C: F4, Enter on General, send a message each | A and C see each other's messages at once (`GET /ws` upgraded with the JWT). B, in the One Piece room, sees none of General's messages |
| 4:30 | Van | Redis | In A, F2, Enter, Enter | `X-Cache: MISS` and 1201 chapters: the release deleted the cached copy, and the catalog SQLite stays the source of truth |
| 4:50 | Van | gRPC failure | Ctrl+C in T1. In A, Esc, Enter. Restart T1 (`go run ./cmd/catalog`), Enter again | Within about 2 s: "The catalog is unavailable. Try again." (503 from the `GRPC_TIMEOUT` deadline). After the restart, results return with no backend restart |
| 5:30 | Van | Restart | Ctrl+C in T2, start it again with the same command. In A, F3 | One Piece is still at chapter 25, `reading`: accounts and libraries live in the backend SQLite. No new login is needed: the JWT is still valid and TCP reconnects by itself |

If time runs short, drop the restart last; the lecturer asks about missing points in the questions.

### Ready for questions

Rows the short version skips, with where to show them: F01-2 wrong password and F01-6 `curl` without a token (Act 1), F06-1 the `.proto` file (Act 1), F07-4 Redis stopped (Act 5), F06-4 `cmd/release nope 5` (Act 3), F04-4 a dead UDP subscriber (Act 3), F05-6 typing while messages arrive (Act 4), X-4 the F6 Connection Status screen (Act 4).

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

| Row | Do | Point out | Concept |
|---|---|---|---|
| F06-2 | Show T1 | The catalog is a separate process with its own SQLite (`db=./var/catalog.db`); the backend has no catalog database | gRPC service boundary |
| F01-1 | In A, type `alice` / `alicepass1`, press Register, then Login | "Account alice created" (`POST`, 201), then the Manga Browser opens (`POST` login, 200 with a JWT). T2 logs one `request` line per call with its method, path and status, so every status code in this act shows there. The password is stored as a bcrypt hash | HTTP methods, status codes, JWT |
| F01-2 | In B, log in as `alice` with a wrong password | A red error (401), and B stays on Login. Then log in correctly | Status codes |
| F01-1 | In C, register and log in as `bob` / `bobpass12` | Second account for the privacy checks | |
| F01-6 | In T6: `curl -i localhost:8080/api/library` | `401` with `{"error":{"code":"unauthorized","message":"missing bearer token"}}`. The TUI sends `Authorization: Bearer <JWT>` on every call; the server takes the user from the token (HS256, user ID and `is_admin` in its claims) | JWT |
| F02-1, F06-3 | In A, search `one`, press Down, move with the arrow keys | Matching list (`GET`). T1 logs an `rpc` line for `SearchManga`: Gin is a gRPC client of the catalog | Request/response, typed RPC |
| F06-1 | Open `proto/catalog/v1/catalog.proto` in an editor | `SearchManga`, `GetManga`, `UpdateChapters`. `catalog.pb.go` and `catalog_grpc.pb.go` are generated from it (`go generate ./proto/...`); both processes use those typed stubs, not JSON | `.proto` contract, generated stubs |
| F02-2, F07-1 | Press Enter on One Piece, Esc, Enter again | Title, author, genres, status, 1200 chapters, description. `X-Cache: MISS`, then `HIT`: a MISS reads through gRPC and stores a copy, a HIT never reaches the catalog (only the first visit logs `GetManga` in T1). *Optional* (Redis) | Cache-aside |
| F02-3 | Esc, search `zzzz` | "No results": 200 with an empty list, not an error | Status codes |

## Act 2: library and progress sync over TCP (Van, about 3 min)

| Row | Do | Point out | Concept |
|---|---|---|---|
| F03-1 | In A, open One Piece, press `a`, then F3 | One Piece in My Library, `plan-to-read`, chapter 0 (`POST`, 201) | HTTP methods |
| F03-7 | In B, press F3 | B lists the same entry: same account. Each TUI keeps one long-lived TCP connection to the backend, authenticated with its JWT in the first message | Connection-oriented sockets |
| F03-7 | In A, Enter on One Piece, set Chapter `25` and Status `reading`, Save | B updates on its own and shows "Synced from another session". The `PUT` writes SQLite first, then the server pushes the event. TCP is a byte stream, so each event is one JSON line ending in `\n` and the reader splits on newlines. The `version` field increases with each change, so stale events are ignored | Message framing, concurrent clients |
| F03-8 | Show C (bob), F3 | Nothing arrived: the server routes the event only to alice's other sessions | Concurrent clients |
| F03-6 | In A, set Chapter `-1`, Save; then `1201`, Save | Both rejected (400 `invalid_chapter`); nothing is saved and B does not change | Status codes |

## Act 3: chapter release, notifications and cache (Khoi and Van, about 3 min)

| Row | Do | Point out | Concept |
|---|---|---|---|
| F04-1, F04-2 | **Khoi:** open Notifications with F5. Press `S` in A and B, wait for “Subscription acknowledged”, and leave C unsubscribed | Each subscribed TUI sends a UDP datagram with its JWT. The server records its source address, and the acknowledgement confirms the subscription request was processed | Datagrams, subscription addresses |
| F04-8 | In T6: `go run ./cmd/release one-piece 1201` | "Released One Piece (one-piece): 1201 chapters". T1 logs `UpdateChapters`: admin endpoint → gRPC, then the UDP broadcast | Typed RPC |
| F04-1, F04-2 | **Khoi:** show A, B and C | A and B show the `new_chapter` notification. C is still unsubscribed and shows no notification. The TUI reports a timeout if an acknowledgement is lost, and notification delivery is best-effort | Datagrams, timeout/loss |
| F07-2 | In A, open One Piece again | `X-Cache: MISS` and 1201 chapters: the release deleted the cached copy. Otherwise entries expire after the TTL (`CACHE_TTL`, 30s). The catalog SQLite stays the source of truth. *Optional* (Redis) | Invalidation, TTL, source of truth |
| F04-2 | **Khoi:** return to F5 in A, press `U` and wait for “✓ Unsubscribed.”, then run `go run ./cmd/release one-piece 1202` | B alone shows the next notification. A retains its earlier notification history | Unsubscribe and delivery isolation |
| F06-4 | In T6: `go run ./cmd/release nope 5` | "manga not found": gRPC `NotFound` in T1, mapped to 404 by Gin | gRPC errors |
| F04-4 | **Khoi:** subscribe A again, then terminate A abruptly in the demo environment. Run `go run ./cmd/release one-piece 1203` | B still receives the notification and the backend continues serving. UDP may report a successful write to A's former address. The backend logs actual write errors when the OS reports them | Timeout/loss |

The UDP demo was exercised on the built TUI with automated keystrokes over Windows ConPTY, using an isolated catalog seeded at 1100 and releases 1101–1103. This terminal run also checked F10, re-login, and Ctrl+C cleanup. The test matrix records it separately from the simulated TUI tests.

## Act 4: live discussion over WebSocket (Khoi, about 3 min)

Restart TUI A, which was terminated in Act 3, and log in again as alice before opening F4.

| Row | Do | Point out | Concept |
|---|---|---|---|
| F05-1 | **Khoi:** A (alice) and C (bob) open F4, select General, and press Enter. The cursor moves to Message on its own; type and send with Enter | Each client opened `GET /ws` with its JWT and upgraded. Each message appears immediately on both screens | HTTP upgrade, full-duplex |
| F05-6 | **Khoi:** type a draft in A while C sends, then send A's draft | The incoming message appears and A keeps the draft and focus | Full-duplex |
| F05-2 | **Khoi:** B opens F4 and searches for One Piece; the bar moves to the first match, so Enter joins One Piece. Send in both rooms | B sees only the manga room's messages. Switch B to General (Ctrl+L, Up, Enter): it shows General's earlier chat and "bob is here". B is also alice, and a client never lists its own username | Room isolation |
| F05-4 | **Khoi:** log out C with F10. In A send a message to General and show the echo. Then press Ctrl+L, rejoin General, and send again | The room shows bob left and A can keep chatting in the same membership. Rejoining replays the room's recent chat from the server | Connection lifecycle |
| X-4 | **Khoi:** open F6 after login, use F5 to subscribe, then return to F6. Join General or a manga room through F4 and return to F6 | TCP Connected, UDP Subscribed, and WebSocket Connected. The Server column shows three protocols on three ports (TCP 9090, UDP 9091, WebSocket on the HTTP port 8080 at /ws). F6 checks local state every 500 ms while visible. Point out that UDP has no connection: Subscribed only means the server acknowledged, and it does not guarantee the server is still up | |

For the F6 fault check, join a room in F4 and open F6 before stopping the backend. TCP and WebSocket turn red (Disconnected), and F4 explains why. UDP still shows Subscribed, its last acknowledgement. Restart the backend: TCP and WebSocket return to Connected on their own, outside a room. Rejoin through F4, which replays the room's recent chat. Use F5 to unsubscribe and subscribe again so the restarted server records the current address.

K05 was exercised on the built catalog, backend and TUI through Windows ConPTY on 12 Dec using isolated temporary databases. It covered F6 navigation, subscribe/unsubscribe, General and Berserk membership, backend loss and recovery, delivery uncertainty (a warning removed on 15 Dec), F10, relogin, HTTP-triggered expiry, and Ctrl+C exit 0. ConPTY resizing clipped the Windows console output without reflowing the application in this environment. Automated simulated terminals verified F6 at 120×34, 100×18, 80×24 and 60×18, plus smaller clipping cases.

## Act 5: faults and persistence (Van, about 4 min)

| Row | Do | Point out | Concept |
|---|---|---|---|
| F07-4 | Ctrl+C in T0. In A, open One Piece | Still loads, `X-Cache: MISS`; T2 logs cache warnings. Redis is only a copy. Restart `redis-server`. *Optional* (Redis) | Source of truth |
| F02-6, F06-6 | Ctrl+C in T1. In A, F2, search `one` | Within about 2s: "The catalog is unavailable. Try again." (the backend answers 503 `catalog_unavailable`). Every catalog call carries a `GRPC_TIMEOUT` deadline, so a stopped service is a controlled error, not a hang. The TUI stays usable | Deadlines/errors |
| F06-8 | Restart T1 (`go run ./cmd/catalog`), search again | Results within about a second; the gRPC client reconnects with no backend restart | Deadlines/errors |
| F01-8 | Ctrl+C in T2, restart it. In A, F10, log in as `alice`, F3 | Login works and One Piece is still at chapter 25: accounts and libraries are in the backend SQLite | Persistence |
| X-1 | (shown throughout) | Every screen is reachable by keyboard, and the help line at the bottom of each screen names its keys | |

## If something goes wrong

- **A TUI freezes or draws garbage:** quit it with Ctrl+C, start it again in the same terminal and log in. The account and library are kept.
- **`cmd/release` says the count must be greater:** an earlier release already raised it, so use a higher number.
- **"username taken" on register:** the backend database was not deleted before the demo. Log in instead.
- **Ports in use:** a previous run is still going. Stop it, or check with `lsof -iTCP -sTCP:LISTEN -n -P | grep -E ':(8080|909[0-2]|6379)'`.

Not part of the live demo: X-8 (fresh clone, follow the README), checked on 18 Dec.
