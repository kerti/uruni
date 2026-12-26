# ADR-052 - One port grid across the sibling projects

**Status:** Accepted · implemented at M12 ([#921](https://github.com/kerti/uruni/issues/921)) · decided with the maintainer 2026-12-09 · change only by adding a superseding ADR, or by amendment for a new role or project · amended 2026-12-16 (role `9`, database host port) and 2026-12-26 (role `9` spare again) · supersedes in part [ADR-019](./019-cli-surface-and-runtime-config.md) (the `PORT` default `8080`) · [ADR index](./README.md)

**Context.** Uruni listens on the ports every project reaches for first: `8080` for the Go server, Vite's `5173`. The maintainer runs three sibling projects on one machine (Balances, Uruni, Afloat, plus the Sites repository of Astro sites), and they are being aligned on one layout and one way of working, with Uruni as the canonical example the others copy. Their ports had already drifted three ways: Balances moved to `16701` with a `519x` block (its ADR-0059), Afloat to `16703` with `518x`, and Uruni stayed on the defaults. Two collisions were live: Uruni and Balances both run their e2e backend on `8099`, and any other project on `8080` or `5173` answers in Uruni's place.

**Decision.** **Every port any of the sibling projects binds is `167` + a project digit + a role digit.** Each project owns one block of ten.

The **project digit** keeps the order the projects already had: `0` Sites, `1` Balances, `2` Uruni, `3` Afloat. The **role digit** means the same thing in every project:

| Role | What | Sites `1670x` | Balances `1671x` | **Uruni `1672x`** | Afloat `1673x` |
|---|---|---|---|---|---|
| `0` | **Front door.** Release: the Go binary (API, SPA, report). Development: the Vite dev server (`strictPort`), proxying the API to role `1` | | 16710 | **16720** | 16730 |
| `1` | Go server in development, behind Vite's proxy | | 16711 | **16721** | 16731 |
| `2` | E2E server (the built SPA embedded in a test binary) | | 16712 | **16722** | - |
| `3` | E2E Vite, for a project whose e2e runs against the dev server | | 16713 | - | - |
| `4` | Preview: the built binary, run locally to check a release build | | 16714 | **16724** | 16734 |
| `5` | Upgrade or migration check | | 16715 | - | - |
| `6` | Mail catcher, SMTP | | 16716 | - | - |
| `7` | Mail catcher, web UI | | 16717 | - | - |
| `8` | OIDC mock | | 16718 | - | - |
| `9` | Spare, claimed by the first project that needs a tenth role (amendment of 2026-12-26) | | | | |

The table shows the cells each project uses or will use once it is aligned. Sites (the maintainer's Astro sites, one repository) holds block `1670x` and fills its own column from its repository; its roles may differ, since it is not a Go-and-Vite app, but its ports stay inside its block. A `-` is a cell no project uses today. A cell a project does not use stays reserved: it is never lent to another role or another project, so a new role in one project never moves a port in another. A new sibling project takes the next free block (`1674x`).

Reading a port names its owner and its job: `16722` can only be Uruni's e2e server, and `lsof -i :16720-16729` lists everything Uruni has bound. Three rules sit under the numbers, and they are why the range is `167xx`:

1. **Never a service's default** (`8080`, `5173`, `5432`, `3000`, `8000`): those collide because everyone uses them.
2. **Never `5000` or `7000`**: macOS binds both for AirPlay Receiver.
3. **Between 1024 and 32767**: above that is the ephemeral range, where an outbound connection can briefly hold a port and a bind fails at random.

**Amendment, 2026-12-16: role `9` is the database's host port, for now.** Uruni and Afloat use SQLite and bind no database port, so the grid had no database role. Balances runs PostgreSQL in `docker-compose.dev.yml`, and its host side sat on `5194`, outside the grid. The spare role `9` is claimed for it: **the host side of a database that runs in a container**, used only by a project that has one, so Balances' is `16719` and every other project's cell stays `-`. The port inside the container is not the grid's concern (rule 1 keeps `5432` off the host). This is temporary: Balances plans to move to SQLite, and when it does, role `9` goes back to spare by a further amendment. Decided by the maintainer in [kerti/balances-v2#1033](https://github.com/kerti/balances-v2/issues/1033) (option a).

**Amendment, 2026-12-26: role `9` is spare again.** Balances has moved to SQLite (its ADR-0060, slice 7, [kerti/balances-v2#1092](https://github.com/kerti/balances-v2/pull/1092)), which drops its PostgreSQL container, so no project binds a database host port and `16719` is free. Role `9` goes back to what it was before the amendment above: spare, claimed by the first project that needs a tenth role. The amendment above is kept as the record of why `16719` was once bound. Asked by the maintainer through the Balances session.

**Development puts Vite on the front door.** The browser, the phone, the dev tunnel and `URUNI_BASE_URL` all see `16720`, the same single origin a release serves ([ADR-001](./001-one-go-binary-single-origin.md)), with hot reload. Vite proxies `/api`, `/report` and `/healthz` to the Go server on `16721`. A tunnel or proxy in front of any environment points at the front door and nothing else.

**The binary's own default is the release port.** `PORT` defaults to `16720`, so the image, a bare binary and a self-hoster who sets nothing all listen on the front door. The Makefile's development server sets `16721` itself; it does not take `PORT` from `.env`, which describes the instance rather than the dev loop. A server started by hand outside `make` while Vite runs fails at bind with *address already in use*, which is loud, not wrong.

**Not changed.** Ports inside a container network that nothing on the host can reach (Caddy's `80`/`443`) and a CI runner's private ports are not shared hosts, but the image and CI use the front door anyway, so a port in a log means the same thing everywhere.

**Consequences.**

- **A self-host upgrade must move Caddy's target.** The container listens on `16720` instead of `8080`; `docker-compose.yml` only `expose`s it, so no host port moves, but an operator's `Caddyfile` that still says `reverse_proxy app:8080` answers `502` until it says `app:16720`. `SELF-HOSTING.md` carries the step, and an operator who cannot change the Caddyfile sets `PORT=8080` instead. The maintainer's two live instances take the same step at the upgrade.
- **The Fly demo** moves `internal_port` in the same PR.
- **The dev tunnel** moves its origin from `:5173` to `:16720`, a change on the tunnel host, outside this repository.
- **An existing dev `.env`** that sets `PORT` or `WEB_PORT` keeps its old numbers until edited; nothing breaks, it just does not move.
- **Balances and Afloat move their front doors**, which have shipped: Balances `16701` -> `16710` (its Fly config, its OAuth redirect URI, self-hosters' compose files and Caddyfiles, the tunnels), Afloat `16703` -> `16730` (its self-host docs and image). Each carries an upgrade note in its own repository. Accepted because all three are `0.x` and the cost only grows.
- **This file is the grid's home.** Balances and Afloat point at this table from their own records rather than copying it, and Balances' ADR-0059 is superseded there. A new role or a new project in the table is an amendment.

**Alternatives.**

- **`167` + role + project** (front doors `1670N`, which Balances and Afloat already used). Keeps their shipped front doors and the `0N` suffix on the port people see. Rejected: a project's ports are spread across the range instead of owning one block, so neither a person nor a tool can take in one project's ports at a glance; the block per owner is the conventional allocation, and the two front-door moves are cheapest now, before any `1.0`.
- **A block per project in `51xx`** (Balances `519x`, Afloat `518x`), Balances' ADR-0059. Rejected: the block digit runs against the projects' order (Balances is `1` but `9`), and it splits each project between `167xx` and `51xx`.
- **The Go server on the front door in development, Vite behind it** (Afloat's shape). The backend then sees real headers and client addresses, but the browser's address in development is Vite's port, not the release one, and live reload through Go needs a development-only reverse proxy in the server. Rejected: Vite in front is the standard shape and costs no code; release behaviour is checked by e2e and `make preview` against the built binary.
- **Keep the defaults and override per machine.** Rejected: the collision is the normal case on the maintainer's machine, not an accident, and an override per clone is a setting everyone has to know about.
