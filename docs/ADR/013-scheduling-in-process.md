# ADR-013 — Scheduling: in-process

**Status:** Accepted · implemented at M6 ([#324](https://github.com/kerti/uruni/issues/324): `backup.RunScheduler`, a pass at a set minute of every hour in `serve` that writes the day's dump when one is due) — change only by adding a superseding ADR · [ADR index](./README.md)

**Decision.** An **in-process scheduler** in the Go app: a stdlib timer in a goroutine inside `serve`, firing at a set minute of every hour. No Redis, no separate worker, and no **robfig/cron** - the only scheduled job is ADR-012's daily dump, and one fixed cadence needs neither cron syntax nor a dependency. *(Narrowed by grill A, 2026-09-28.)*

**Consequences.** Fewer moving parts; scheduled work pauses if the app is down (acceptable — restart resumes).

## Amendments

An amendment corrects a statement of fact about the code that has since become false. It never changes a decision, a trade-off or an accepted cost; that is still a superseding ADR. See the [ADR index](./README.md) for the rule.

**2026-12-24 ([#1007](https://github.com/kerti/uruni/issues/1007))** - the status line said the scheduler was "an hourly `time.Ticker`" and the Decision "a stdlib `time.Ticker` inside `serve`". The scheduler is still in-process, stdlib, one goroutine, no cron library, and still an hour apart; what changed is that a `time.Ticker` started at boot is a pass aligned to the process start, so several instances rebooted together all ran at once. It is now a fresh `time.Timer` aimed at `URUNI_SCHEDULE_MINUTE` of the next hour ([ADR-057](./057-one-backup-design-across-sibling-projects.md) section 3), nothing runs at boot but the off-site listing, and a pass not taken within a minute of its time is dropped. The in-process decision itself is unchanged.
