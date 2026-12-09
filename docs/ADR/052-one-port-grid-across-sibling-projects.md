# ADR-052 - One port grid across the sibling projects

**Status:** `draft` · decided with the maintainer 2026-12-09 · supersedes in part [ADR-019](./019-cli-surface-and-runtime-config.md) (the `PORT` default `8080`) · [ADR index](./README.md)

**Context.** Uruni listens on the ports every project reaches for first: `8080` for the Go server, Vite's `5173`. The maintainer runs three sibling projects on one machine (Balances, Uruni, Afloat, plus the Sites repository of Astro sites), and they are being aligned on one layout and one way of working, with Uruni as the canonical example the others copy. Their ports had already drifted three ways: Balances moved to `16701` with a `519x` block (its ADR-0059), Afloat to `16703` with `518x`, and Uruni stayed on the defaults. Two collisions were live: Uruni and Balances both run their e2e backend on `8099`, and any other project on `8080` or `5173` answers in Uruni's place. The `167xx` front doors were already shared: Balances `16701`, Uruni `16702`, Afloat `16703`.

**Decision.** **Every port any of the sibling projects binds is `167` + a role digit + a project digit.**

The **project digit** is the suffix the front doors already use: `0` Sites, `1` Balances, `2` Uruni, `3` Afloat. The **role digit** means the same thing in every project:

| Role | What | Sites | Balances | **Uruni** | Afloat |
|---|---|---|---|---|---|
| `0` | **Front door.** Release: the Go binary (API, SPA, report). Development: the Vite dev server (`strictPort`), proxying the API to role `1` | | 16701 | **16702** | 16703 |
| `1` | Go server in development, behind Vite's proxy | | 16711 | **16712** | 16713 |
| `2` | E2E server (the built SPA embedded in a test binary) | | 16721 | **16722** | - |
| `3` | E2E Vite, for a project whose e2e runs against the dev server | | 16731 | - | - |
| `4` | Preview: the built binary, run locally to check a release build | | 16741 | **16742** | 16743 |
| `5` | Upgrade or migration check | | 16751 | - | - |
| `6` | Mail catcher, SMTP | | 16761 | - | - |
| `7` | Mail catcher, web UI | | 16771 | - | - |
| `8` | OIDC mock | | 16781 | - | - |
| `9` | Spare, claimed by the first project that needs a tenth role | | | | |

The table shows the cells each project uses or will use once it is aligned. Sites (the maintainer's Astro sites, one repository) holds digit `0` and fills its own column from its repository; a `-` is a cell no project uses today, and it still belongs to the formula. A cell a project does not use stays reserved: it is never lent to another role or another project, so a new role in one project never moves a port in another. A new sibling project takes the next free digit.

Reading a port names its owner and its job: `16722` can only be Uruni's e2e server. Three rules sit under the numbers, and they are why the range is `167xx`:

1. **Never a service's default** (`8080`, `5173`, `5432`, `3000`, `8000`): those collide because everyone uses them.
2. **Never `5000` or `7000`**: macOS binds both for AirPlay Receiver.
3. **Between 1024 and 32767**: above that is the ephemeral range, where an outbound connection can briefly hold a port and a bind fails at random.

**Development puts Vite on the front door.** The browser, the phone, the dev tunnel and `URUNI_BASE_URL` all see `16702`, the same single origin a release serves ([ADR-001](./001-one-go-binary-single-origin.md)), with hot reload. Vite proxies `/api`, `/report` and `/healthz` to the Go server on `16712`. A tunnel or proxy in front of any environment points at the front door and nothing else.

**The binary's own default is the release port.** `PORT` defaults to `16702`, so the image, a bare binary and a self-hoster who sets nothing all listen on the front door. The Makefile's development server sets `16712` itself; it does not take `PORT` from `.env`, which describes the instance rather than the dev loop. A server started by hand outside `make` while Vite runs fails at bind with *address already in use*, which is loud, not wrong.

**Not changed.** Ports inside a container network that nothing on the host can reach (Caddy's `80`/`443`) and a CI runner's private ports are not shared hosts, but the image and CI use the front door anyway, so a port in a log means the same thing everywhere.

**Consequences.**

- **A self-host upgrade must move Caddy's target.** The container listens on `16702` instead of `8080`; `docker-compose.yml` only `expose`s it, so no host port moves, but an operator's `Caddyfile` that still says `reverse_proxy app:8080` answers `502` until it says `app:16702`. `SELF-HOSTING.md` carries the step, and an operator who cannot change the Caddyfile sets `PORT=8080` instead. The maintainer's two live instances take the same step at the upgrade.
- **The Fly demo** moves `internal_port` in the same PR.
- **The dev tunnel** moves its origin from `:5173` to `:16702`, a change on the tunnel host, outside this repository.
- **An existing dev `.env`** that sets `PORT` or `WEB_PORT` keeps its old numbers until edited; nothing breaks, it just does not move.
- **This file is the grid's home.** Balances and Afloat point at this table from their own records rather than copying it, and Balances' ADR-0059 is superseded there for its `519x` block. A new role or a new project is an edit to this table while it is `draft`, and an amendment after.

**Alternatives.**

- **A block per project in `51xx`** (Balances `519x`, Afloat `518x`), Balances' ADR-0059 and the first proposal here. Rejected: the block digit runs against the front door's suffix (Balances is `01` but `9`), a project's block size is a guess, and nothing in a port says which role it plays.
- **The Go server on the front door in development, Vite behind it** (Afloat's shape). The backend then sees real headers and client addresses, but the browser's address in development is Vite's port, not the release one, and live reload through Go needs a development-only reverse proxy in the server. Rejected: Vite in front is the standard shape and costs no code; release behaviour is checked by e2e and `make preview` against the built binary.
- **Keep the defaults and override per machine.** Rejected: the collision is the normal case on the maintainer's machine, not an accident, and an override per clone is a setting everyone has to know about.
