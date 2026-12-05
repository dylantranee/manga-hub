# Working in this repository

Instructions for anyone changing this code, human or coding agent. Read [docs/PLAN.md](docs/PLAN.md) (scope, owners, dates) and [docs/CONTRACTS.md](docs/CONTRACTS.md) (wire formats and Go integration points) before starting.

## Ownership

Each bounded context has one owner; the package doc comment names them.

- Van Tran: `identity`, `catalog`, `library`, `sync`, `platform`, `cmd/*`, the TUI shell and the Login, Browser, Details and Library screens.
- Khoi Nguyen: `notification` (UDP), `discussion` (WebSocket), and the Discussion, Notifications and Connection Status screens.

Change only code you own. To change a shared signature, wire format or another owner's package, edit `docs/CONTRACTS.md` in your PR and say so in the description. Placeholder files (marked `PLACEHOLDER`) are replaced by their owner; keep their signatures.

## Architecture

`internal/<context>/{domain,app,infra,transport}`:

- `domain` imports only the standard library.
- `app` imports `domain`; `infra` and `transport` import `app` and `domain`.
- Contexts talk through domain interfaces and events, never through another context's `infra`.
- Configuration comes only from `internal/platform/config`; never hardcode addresses.

## Commands

```sh
go build ./...
go vet ./...
go test -race ./...
go generate ./proto/...   # only after editing catalog.proto; never hand-edit *.pb.go
```

Requires Go 1.26+ and CGO with a C compiler (see README; on Windows, MSYS2 MinGW-w64 `gcc` on `PATH` and `CGO_ENABLED=1`).

## Tests

- Test behavior through public interfaces: the Gin router via `httptest`, gRPC over `bufconn`, real sockets on `127.0.0.1:0`. Do not test private functions or mock internal collaborators.
- Expected values come from the spec or literals, never recomputed the way the code does.
- Before login exists, mint tokens in tests with `identityinfra.NewTokenService(secret, ttl).Issue(...)`.
- `go test -race ./...` must pass before a PR.
- [docs/TEST-MATRIX.md](docs/TEST-MATRIX.md) lists the acceptance checks per feature. When a test covers a row, put its name in the Evidence column in the same PR and cite the row IDs (for example `F04-2`) in the PR description.

## Pitfalls already hit

- **tview:** network goroutines must not touch widgets. Use `tui.Dispatcher.Dispatch(f)`. Never call `app.QueueUpdateDraw` directly: it blocks until the UI loop runs `f`, so it deadlocks on the UI goroutine.
- **TUI logging:** log to a file under `var/`, never stdout or stderr; terminal output corrupts the screen.
- **JSON bodies:** decode with `httpx.DecodeJSON`, which rejects trailing data.
- **TCP framing:** split messages with `bufio.Scanner` on `\n`, not on `Read` boundaries.
- **Identity:** take the user from the verified token (`ClaimsFrom`), never from a client-supplied ID.
- **gRPC:** every catalog call carries the `GRPC_TIMEOUT` deadline; map statuses to HTTP as in CONTRACTS.md.

## Git

- Branch from `main`: `feat/<context>-<topic>`, `fix/...`, `test/...`, `docs/...`.
- Commit messages: one conventional-commit subject line (`feat(notification): add udp subscribe`), no body, no trailers.
- PR into `main`; descriptions without tool or AI attribution lines. Van Tran reviews and merges.
- Never commit `.env`, databases, `var/`, or the course PDFs.
