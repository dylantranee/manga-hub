# MangaHub

IT096IU Net-Centric Programming project, Group 04. A Go/Gin backend, a separate gRPC Manga Catalog Service, and a tview terminal client, connected over HTTP, TCP, UDP, WebSocket and gRPC.

Team: Tran Anh Van (@dylantranee), Nguyen Minh Khoi (@enemkayy).

Docs: [demo script](docs/DEMO.md), [test matrix](docs/TEST-MATRIX.md), [benchmarks](docs/BENCHMARKS.md), [architecture](docs/architecture/architecture.html), [plan](docs/PLAN.md), [contracts](docs/CONTRACTS.md).

## Prerequisites

- Go 1.26 or later (grpc-go requires it)
- A C toolchain for CGO (required by `mattn/go-sqlite3`)
  - macOS: Xcode Command Line Tools (`xcode-select --install`)
  - Windows: MSYS2 with the MinGW-w64 GCC toolchain, `gcc` on `PATH`, and `CGO_ENABLED=1`
- `protoc` with `protoc-gen-go` and `protoc-gen-go-grpc`, only to regenerate the committed stubs (`go generate ./proto/...`)
- Redis 7+ (optional, for the F07 cache)

## Configuration

Copy `.env.example` to `.env` and replace the `change-me` values of `JWT_SECRET` and `ADMIN_PASSWORD`.

All three programs read `.env` from the working directory at startup, so run them from the repository root. Variables already set in the shell take precedence over `.env`; a missing `.env` is ignored.

## Run

Start each program in its own terminal, in this order:

```sh
go run ./cmd/catalog   # gRPC Manga Catalog Service
go run ./cmd/backend   # Gin HTTP + WebSocket, TCP sync, UDP notifications
go run ./cmd/tui       # terminal client (open a second one for multi-client demos)
```

### TUI keys

After login, the function keys switch screens:

| Key | Screen |
|---|---|
| F2 | Manga Browser (search, then Enter for details) |
| F3 | My Library |
| F4 | Discussion |
| F5 | Notifications |
| F6 | Connection Status |
| F10 | Log out |

### Catalog

`cmd/catalog` opens `CATALOG_DB_PATH` (default `./var/catalog.db`), creates the `manga` table, and imports `SEED_PATH` (default `./data/seed.json`) only when the table is empty. Every RPC is logged with its method, arguments, status and duration. Delete the database file to re-import the seed.

### Release a chapter (admin)

The TUI has no admin screen. To publish a new chapter count, which updates the catalog and notifies subscribers over UDP, run with the backend up:

```sh
go run ./cmd/release berserk 387   # <manga-id> <total-chapters>
```

It logs in as `ADMIN_USERNAME` with `ADMIN_PASSWORD` from `.env` and calls `POST /api/admin/manga/:id/release`. The new count must be greater than the current one.

### Refresh the seed

`data/seed.json` is committed. AniList gives no chapter count for ongoing series, so those (including `one-piece`) live in the hand-maintained `data/seed-overrides.json` with an approximate `total_chapters`; an override replaces a fetched record with the same `id`.

```sh
go run ./cmd/seed -out data/seed.json -count 50   # fetch popular manga from AniList, then merge overrides
go run ./cmd/seed -overrides-only                 # after editing overrides: re-merge into seed.json, no network
```

The output is sorted by `id`. Delete `CATALOG_DB_PATH` afterwards so the catalog re-imports it.

## Ports

| Service | Default |
|---|---|
| HTTP + WebSocket (`/ws`) | 8080 |
| TCP progress sync | 9090 |
| UDP notifications | 9091 |
| gRPC catalog | 9092 |
| Redis | 6379 |

## Demo accounts

No user accounts ship with the repository; the backend database starts empty.

- **Admin:** the backend creates `ADMIN_USERNAME` (default `admin`) with `ADMIN_PASSWORD` from `.env` at startup, if no account has that name yet. It never changes an existing account, so changing `ADMIN_PASSWORD` later has no effect until the backend database is deleted. With `ADMIN_PASSWORD` empty, no admin is created and `cmd/release` cannot log in. The admin can log in to the TUI like any user; admin actions go through `cmd/release`.
- **Users:** register in the TUI Login screen. A username is 1 to 32 characters and case-insensitive (`Alice` and `alice` are the same account). A password is at least 8 characters and at most 72 bytes (the bcrypt limit).

For multi-client demos, register two users (for example `alice` and `bob`) and log in to two TUIs as `alice` to show progress sync, and to a third as `bob` to show it stays private.

## Tests

```sh
go test ./...
go test -race ./...
```

## Benchmarks

```sh
scripts/bench.sh   # throwaway stack on its own ports and databases; needs redis-server
```

Measures the Redis cache hit rate and HIT/MISS latency, and TCP, UDP and WebSocket delivery latency. Method and results: [docs/BENCHMARKS.md](docs/BENCHMARKS.md).

## Live discussion

After login, open **F4**. Pick a room with **↑/↓** and press **Enter** to join it. General works even if the catalog is down. To find a manga room, press **Tab** to reach Search (**Shift+Tab** goes back), type a title or author and press **Enter**; the cursor returns to the results. After joining, the cursor moves to Message: type and press **Enter** to send. **Tab** moves between Search, the room list, the chat and Message; with the chat focused, **↑/↓** scroll it. **Ctrl+L** leaves the room.

On joining, the chat shows the room's last 50 messages, then who else is there ("bob is here" or "No one else is here"). After that, others joining and leaving show as their own lines. The joined room is green in the list. Chat history is stored in the backend database (`BACKEND_DB_PATH`) and survives a restart.

Problems appear in red on the line above Message, for example "Can't reach the server. Retrying." while the backend is down. After a reconnect, join the room again.

Open **F6** after login for Connection Status. One row per protocol (TCP progress sync, UDP notifications, WebSocket discussion) shows the server address it talks to and its status in color. Rooms and problem details stay in F4 and F5. F6 reads immediately on entry and checks local state every 500 ms while visible, redrawing only when something changes.

UDP has no connection: Subscribed means the server acknowledged the subscription, and Unconfirmed means no acknowledgement came, so alerts may still arrive. Use F5 to change the subscription and F4 to join or leave a room.

## Known limitations

- **No admin screen in the TUI.** Chapter releases are made with `go run ./cmd/release` (see above). A release can only raise the chapter count.
- **Chat history cannot be deleted** from the TUI. Delete the backend database to clear it (this also removes accounts and libraries).
- **No logout on the server.** F10 forgets the token in the TUI only; a token stays valid until it expires (`JWT_TTL`, default 24h).
- **No way to remove a manga from a library** or to delete an account.
- **Chapter counts of ongoing series are approximate.** AniList has none, so they come from `data/seed-overrides.json`.
- **Run every program from the repository root.** `.env`, the default database paths and the TUI log (`var/tui.log`) are relative to the working directory.
- **Redis is optional.** If it is down, manga details come straight from the catalog (`X-Cache: MISS`) and the backend logs cache warnings on each request.
- **TUI text fields use terminal editing keys.** Ctrl+U clears a field; Shift+Delete and Cmd+Backspace do nothing in a terminal.
