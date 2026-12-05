# MangaHub

IT096IU Net-Centric Programming project, Group 04. A Go/Gin backend, a separate gRPC Manga Catalog Service, and a tview terminal client, connected over HTTP, TCP, UDP, WebSocket and gRPC.

Team: Van Tran (@dylantranee), Khoi Nguyen (@enemkayy).

> Work in progress. Sections marked TBD are filled in as features land. See [docs/PLAN.md](docs/PLAN.md) and [docs/CONTRACTS.md](docs/CONTRACTS.md).

## Prerequisites

- Go 1.26 or later (required by grpc-go v1.85; with the default `GOTOOLCHAIN=auto`, an older Go downloads 1.26 automatically)
- A C toolchain for CGO (required by `mattn/go-sqlite3`)
  - macOS: Xcode Command Line Tools (`xcode-select --install`)
  - Windows: MSYS2 with the MinGW-w64 GCC toolchain, `gcc` on `PATH`, and `CGO_ENABLED=1`
- `protoc` with `protoc-gen-go` and `protoc-gen-go-grpc` (only to regenerate stubs: `go generate ./proto`)
- Redis 7+ (optional, for the F07 cache)

## Configuration

Copy `.env.example` to `.env` and set `JWT_SECRET` and `ADMIN_PASSWORD`.

## Run

Start each program in its own terminal, in this order:

```sh
go run ./cmd/catalog   # gRPC Manga Catalog Service
go run ./cmd/backend   # Gin HTTP + WebSocket, TCP sync, UDP notifications
go run ./cmd/tui       # terminal client (open a second one for multi-client demos)
```

## Ports

| Service | Default |
|---|---|
| HTTP + WebSocket (`/ws`) | 8080 |
| TCP progress sync | 9090 |
| UDP notifications | 9091 |
| gRPC catalog | 9092 |
| Redis | 6379 |

## Demo accounts

TBD. Until login exists, `go run ./tools/devtoken -user alice` prints a test token (see [docs/CONTRACTS.md](docs/CONTRACTS.md)).

## Tests

```sh
go test ./...
go test -race ./...
```

## Known limitations

TBD
