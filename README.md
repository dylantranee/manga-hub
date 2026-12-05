# MangaHub

IT096IU Net-Centric Programming project, Group 04. A Go/Gin backend, a separate gRPC Manga Catalog Service, and a tview terminal client, connected over HTTP, TCP, UDP, WebSocket and gRPC.

Team: Van Tran (@dylantranee), Khoi Nguyen (@enemkayy).

> Work in progress. Sections marked TBD are filled in as features land. See [docs/PLAN.md](docs/PLAN.md) and [docs/CONTRACTS.md](docs/CONTRACTS.md).

## Prerequisites

- Go 1.26 or later (grpc-go requires it)
- A C toolchain for CGO (required by `mattn/go-sqlite3`)
  - macOS: Xcode Command Line Tools (`xcode-select --install`)
  - Windows: MSYS2 with the MinGW-w64 GCC toolchain, `gcc` on `PATH`, and `CGO_ENABLED=1`
- `protoc` with `protoc-gen-go` and `protoc-gen-go-grpc`, only to regenerate the committed stubs (`go generate ./proto/...`)
- Redis 7+ (optional, for the F07 cache)

## Configuration

Copy `.env.example` to `.env` and set `JWT_SECRET` and `ADMIN_PASSWORD`.

All three programs read `.env` from the working directory at startup, so run them from the repository root. Variables already set in the shell take precedence over `.env`; a missing `.env` is ignored.

## Run

Start each program in its own terminal, in this order:

```sh
go run ./cmd/catalog   # gRPC Manga Catalog Service
go run ./cmd/backend   # Gin HTTP + WebSocket, TCP sync, UDP notifications
go run ./cmd/tui       # terminal client (open a second one for multi-client demos)
```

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

TBD

## Tests

```sh
go test ./...
go test -race ./...
```

## Known limitations

TBD
