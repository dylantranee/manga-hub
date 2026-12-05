# MangaHub implementation plan

Binding requirement: the v3.0 student specification. The older spec, use-case and CLI manual documents are reference only; v3.0 wins every conflict.

## Key dates

| Date (2026) | Milestone |
|---|---|
| Sat 05 Dec | Repository foundation on `main` |
| Sun 06 Dec | Contracts PR: `.proto`, integration interfaces, stubs, `/ws` auth route, release endpoint |
| 07 to 11 Dec | Identity, catalog + gRPC + AniList seed, library, TCP sync, TUI shell and screens |
| **Sat 12 Dec, 20:00** | **Partner deadline: UDP, WebSocket and partner TUI screens merged to `main`** |
| 13 to 15 Dec | Redis cache, end-to-end integration, multi-client and fault tests, `go test -race` |
| 16 to 18 Dec | Technical report (LaTeX); partner sections written after their code is merged |
| **Sat 19 Dec, 23:59** | **Submission: `Group04_MangaHub.zip` on Blackboard** |
| Wed 23 Dec | Live demo (both members attend) |

## Ownership

Each owner must be able to explain their features end to end during the demo Q&A.

| Area | Owner |
|---|---|
| F01 Accounts and login (HTTP, JWT, `is_admin`) | Van Tran |
| F02 / F06 Manga discovery, separate gRPC Catalog Service | Van Tran |
| F03 Library and progress (HTTP + TCP sync) | Van Tran |
| F07 Redis cache-aside | Van Tran |
| AniList seed import | Van Tran |
| TUI shell, safe event dispatch, Login, Browser, Details, Library screens | Van Tran |
| Admin release endpoint, `/ws` auth route, integration interfaces and stubs | Van Tran |
| F04 New-chapter notifications (UDP) | Khoi Nguyen |
| F05 Live discussion (WebSocket rooms) | Khoi Nguyen |
| TUI Discussion, Notifications, Connection Status screens | Khoi Nguyen |

## Architecture (Domain-Driven Design)

Bounded contexts under `internal/`: `identity`, `library`, `catalog`, `sync`, `notification`, `discussion`. Each has four layers:

| Layer | Contains | May import |
|---|---|---|
| `domain` | entities, value objects, domain events, repository interfaces | standard library only |
| `app` | use cases | `domain` |
| `infra` | SQLite, Redis, gRPC client implementations | `app`, `domain` |
| `transport` | Gin handlers, TCP/UDP/WebSocket servers, gRPC server | `app`, `domain` |

Contexts talk through domain events and interfaces, never through each other's `infra`. Examples: `library` emits `ProgressUpdated` and `sync` pushes it over TCP; a successful catalog `UpdateChapters` calls the `ChapterNotifier` that `notification` implements. Shared plumbing (config, logging) lives in `internal/platform`. The TUI lives in `internal/tui`.

Processes and data ownership:

| Process | Owns |
|---|---|
| `cmd/catalog` | catalog SQLite (`manga`) |
| `cmd/backend` | backend SQLite (`users`, `user_library`), TCP/UDP/WS listeners, Redis client |
| `cmd/tui` | nothing persistent; talks only to the backend |

## Branches and pull requests

- Branch from `main` as `feat/<context>-<topic>` (for example `feat/catalog-grpc`, `feat/notification-udp`), or `fix/...`, `test/...`, `docs/...`.
- Commit messages: conventional commit subject line only.
- Open a PR into `main`. `go build ./...`, `go vet ./...` and `go test ./...` must pass. Van Tran reviews and merges.
- Do not change another owner's context without agreeing first; propose contract changes by editing `docs/CONTRACTS.md` in the PR.

## Test matrix (spec section 8)

Filled with real observed results during 13 to 15 Dec; these rows feed report section 3.

| Area | Normal case | Negative / edge case |
|---|---|---|
| HTTP / auth | Register, login, protected call succeeds | Wrong password 401; duplicate username 409; user A reads user B's library 403/404 |
| HTTP / persistence | Restart backend, library still present | |
| gRPC | TUI search and details served via catalog | Unknown ID 404; catalog stopped gives bounded 503 within the deadline |
| TCP | Same user, two TUIs: A updates chapter, B shows it without refresh | User C receives nothing; chapter above `total_chapters` rejected 400; client disconnect cleaned up |
| UDP | Two subscribed TUIs receive `new_chapter` | Unsubscribed TUI receives nothing; dead receiver does not crash server |
| WebSocket | Alice and Bob chat in `general` | Charlie in another room sees nothing; Bob disconnects, hub continues |
| Redis | MISS then HIT | Release invalidates key, next read MISS with new count; Redis down falls back to gRPC |
| Concurrency | `go test -race ./...` clean | |
