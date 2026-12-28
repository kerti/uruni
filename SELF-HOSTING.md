# Self-hosting Uruni

Uruni is one small Go binary (API + public report + the embedded web app) behind Caddy for HTTPS, with SQLite as its only store. One community = one instance, and the Uruni project holds none of your data.

> Status: `0.x` pre-release. Alphas are published to `ghcr.io/kerti/uruni`; the recommended tag is the one pinned in `.env.example` (`URUNI_TAG`). Read [Upgrading](#upgrading) before you put real data in.

## Before you start

**The host.** Any Linux machine with Docker Engine and Compose v2 (`docker compose`, not `docker-compose`), amd64 or arm64. A domain name whose DNS `A` (and `AAAA`, if the host has IPv6) record points at it, and ports 80, 443/tcp and 443/udp reachable from the internet: Caddy needs 80 and 443 to fetch the TLS certificate. The smallest VPS most providers sell (1 vCPU, 1 GB RAM) is plenty: the app idles at about 20 MB, and its worst moment is four password hashes at once, about 80 MB more. With off-site backups set up, add one passphrase derivation, about 128 MB for well under a second (uploads, restores and the connection test take turns, and each frees its memory before the next starts, so never two at once): about 230 MB at the worst moment, well inside 1 GB.

**Disk.** Budget the database plus about **12 times the receipt photos**, and 256 MB on top:

- the live photos, and a copy of every one inside each of the 7 scheduled, 3 manual and 3 pre-restore backups the app keeps (see [Data & backups](#data--backups));
- one more backup's worth while a backup is being written or downloaded: each zip is built in a temporary file in `uruni-backups` and removed once it is renamed or sent;
- up to 256 MB while a restore upload waits for its confirmation (it is removed after 10 minutes if nobody confirms);
- one more backup's worth while an off-site upload runs: the encrypted copy is written to a temporary file in `uruni-backups` and removed once it is sent.

The database itself is small; three pre-upgrade copies of it are kept as well. Memory does not grow with the photos: a backup copies each photo from disk into the zip, holding only the data file in memory.

**Host checklist.** None of this is Uruni's, all of it matters:

- a firewall that lets in SSH, 80/tcp, 443/tcp and 443/udp, and nothing else
- unattended security upgrades
- Docker log rotation for every container (the compose file rotates its own two)
- a little swap, so a memory spike slows the host instead of killing the app

[`deploy/cloud-init.example.yaml`](./deploy/cloud-init.example.yaml) does all four on a fresh Ubuntu 24.04 VPS and fetches the release's files into `/opt/uruni`: paste it as the provider's "user data" when you create the machine.

## First run

```sh
# 1. Get docker-compose.yml, Caddyfile and env.example from the release you will run
#    (github.com/kerti/uruni/releases, the assets of your tag) - not from the main branch,
#    which may be ahead of the image you pin. (In a repo checkout the file is .env.example.)
cp env.example .env

# 2. Edit .env - set URUNI_BASE_URL to your public https origin. URUNI_TAG is already
#    pinned to the release the file came from; the compose file runs
#    ghcr.io/kerti/uruni:$URUNI_TAG and refuses to start if it is unset.

# 3. Start only the app. Caddy is not up yet, so nobody can reach the instance.
docker compose up -d app

# 4. Create the treasurer's login. It asks for the password twice.
docker compose exec app /uruni create-user treasurer@example.org

# 5. Now open it to the world (Caddy fetches a TLS cert for your domain).
docker compose up -d
```

Then open your domain, sign in, and the app walks you through setting up the fund.

**Why the login comes first.** A fresh instance with no account lets the first visitor register as its treasurer, and registration closes once one account exists ([ADR-030](./docs/ADR/030-multi-fund-scoping.md)). Bringing Caddy up before step 4 leaves that door open to anyone who finds the address first; creating the login while only the app runs closes it before it opens.

**If someone else got there first** (you started the whole stack and `create-user` answers `holds one login and it is not ...`): the instance belongs to a stranger and holds nothing of yours. Close it and start over:

```sh
docker compose down
docker volume rm uruni_uruni-data uruni_uruni-uploads uruni_uruni-backups
docker compose up -d app
docker compose exec app /uruni create-user treasurer@example.org
docker compose up -d
```

Volume names are prefixed with the compose project, which is the directory's name: `docker volume ls | grep uruni` shows yours. Leave `caddy-data` alone; it holds the certificate.

## Getting back in

A forgotten password, or a login you need to hand to a new treasurer, is reset on the host:

```sh
docker compose exec app /uruni create-user treasurer@example.org
```

With the email of the existing login it sets the new password and signs out every session; with a different email it refuses, because there is only ever one login. The new treasurer can then change the email and password in Pengaturan. A password must be at least 8 characters and not one of the common passwords on a built-in list (the 10,000 most common, of which about two thousand are long enough to matter); `create-user` says so and writes nothing when it refuses one.

`create-user` asks for the password when you run it in a terminal, and reads the first line of standard input otherwise (`docker compose exec -T app /uruni create-user treasurer@example.org < password.txt`). It still accepts the password as a second argument, but warns: an argument is kept in your shell history and is visible to every user on the host in `ps`.

## Configuration

| Variable | Purpose |
|---|---|
| `URUNI_TAG` | Pinned image version to run. **Required: compose refuses to start unset.** |
| `URUNI_BASE_URL` | Public base URL — Caddy serves this host and fetches TLS for it — the shareable report link is built from it, and its scheme decides whether the session cookie is `Secure`. **Required: the app refuses to start unset or on the `https://uruni.example.com` placeholder.** |
| `URUNI_LOG_LEVEL` | Optional — `debug`, `info` (default), `warn`, `error`. |
| `URUNI_LOG_FORMAT` | Optional — `text` (default) or `json`. |
| `URUNI_SCHEDULE_MINUTE` | Optional — the minute of every hour, 0 to 59 (default `0`), at which the app does its scheduled work: the backup check, the off-site upload. See [Several instances on one box](#several-instances-on-one-box). The app refuses to start on any other value. |
| `URUNI_SMTP_HOST` | Optional - the mail relay's host. **Mail is off while this is unset.** See [Mail](#mail). |
| `URUNI_SMTP_PORT` | Required once the host is set - 1 to 65535 (587 is the usual one). |
| `URUNI_SMTP_USERNAME`, `URUNI_SMTP_PASSWORD` | Optional - the relay's login. With no username, no login is attempted. |
| `URUNI_EMAIL_FROM_ADDRESS` | Required once the host is set - the sender, one address on one line (`uruni@example.org` or `Uruni <uruni@example.org>`). |
| `URUNI_MAIL_SEND_NOW_GAP_MINUTES` | Optional - whole minutes after a backup was last mailed, a daily or weekly one included, before "send a backup now" sends again (default `10`). **`0` means no limit:** anyone with the treasurer's password can send as often as they ask. A negative or non-numeric value refuses to start. |
| `URUNI_MAIL_MAX_ATTACHMENT_MB` | Optional - the largest attachment, in megabytes of 1,048,576 bytes (default `20`, at least `1`). A negative or non-numeric value refuses to start. |

The compose file also sets `URUNI_DB`, `URUNI_UPLOADS_DIR` and `URUNI_BACKUP_DIR` to paths on its three volumes, and the app listens on `PORT` (16720); leave those alone unless you run the binary without compose.

It also sets `URUNI_TRUSTED_PROXIES` to the private ranges, so the app believes Caddy's `X-Forwarded-For` when it keys its per-address limits (login, registration and restore confirmation) on the real client. Set it to the address of the proxy in front of the app and nothing wider: with a proxy in front and the variable unset, every visitor looks like the proxy and they all share one limit, and if it trusts addresses a caller can reach directly, that caller can name a fresh address per request and is never counted. The compose default is right while port 16720 stays unpublished, as the compose file ships it. If you run the binary behind a different proxy, set it to that proxy's address. With no proxy, leave it unset.

The app expects the proxy to pass the browser's `Host` header through unchanged, as the bundled `Caddyfile` does; a proxy that rewrites it breaks saving from older browsers.

If a variable is wrong the app exits on boot with one line naming it; `docker compose logs app` shows it.

### Several instances on one box

Scheduled work runs once an hour, at the minute `URUNI_SCHEDULE_MINUTE` names, and not when the app starts: a start waits for the next such minute, up to an hour (the exception is the off-site status line, which lists the bucket right away and uploads nothing; and the raw database copy before an upgrade, which is still taken at boot). One pass can spend up to about 160 MiB of memory on the encryption of an upload, so instances that were all restarted together, say after a reboot of the host, must not all run it at once. If you run more than one Uruni on one machine, give each its own minute, **at least 5 minutes apart** (a pass that is still running when the next instance's minute comes is the case to avoid). For example, with one `.env` per instance:

```sh
# the treasurer's fund
URUNI_SCHEDULE_MINUTE=0
# the household's, in its own compose project
URUNI_SCHEDULE_MINUTE=10
```

Set it in the `.env` next to the compose file (`docker-compose.yml` passes it on). The default is `0`; sibling apps from the same family default to other minutes (Afloat 20, Balances 40) so one of each on one box is safe without setting anything.

## Mail

Uruni can send mail through a relay you already have (your provider's SMTP, or any relay): it is optional, and **mail is off while `URUNI_SMTP_HOST` is unset**. The app then sends nothing and shows no mail option. Set the host and the app also needs `URUNI_SMTP_PORT` and `URUNI_EMAIL_FROM_ADDRESS`, or it refuses to start; `URUNI_SMTP_USERNAME` and `URUNI_SMTP_PASSWORD` are for a relay that wants a login. Put them in the `.env` next to the compose file, which passes them on.

```sh
URUNI_SMTP_HOST=smtp.example.org
URUNI_SMTP_PORT=587
URUNI_SMTP_USERNAME=uruni@example.org
URUNI_SMTP_PASSWORD=...
URUNI_EMAIL_FROM_ADDRESS=uruni@example.org
```

The connection upgrades to TLS (STARTTLS) when the relay offers it, and the password is never sent in the clear to a relay that does not. The password is never written to the log; the log says only whether mail is on. The public demo never sends mail.

**What it sends.** Two things: alerts about the backups, and, if the treasurer asks for them, the backups themselves. The alerts are four short mails, each to the address the treasurer signs in with, in Indonesian, with no attachment and nothing of the fund's data in them (no amounts, no names, no entries): only a time, a backup's date and kind, or a failure's category. A link in a mail is a plain page of the app, built from `URUNI_BASE_URL`, and signs no one in.

- **The data was restored** and **the data was put back as it was before a restore**: sent after every restore or undo made in the app, whenever mail is set up, whatever the treasurer's alerts switch. A restore replaces everything, so this is a tripwire, not a preference; it also goes to the logins as they were just before the restore.
- **Off-site backups have been failing for about 24 hours** (one mail per run of failures, naming the cause), and **they are being sent again**. These two follow the alerts switch on the Cadangan card. The failure's start is kept in `streak.json` in the `offsite/` folder beside the database, so a restart neither hides a run of failures nor sends its alert twice; changing the bucket or the passphrase does not reset it, and removing the off-site settings ends it without a mail.

A mail that cannot be sent is logged by its failure code (never the address or the relay's reply) and never stops what caused it: a restore still goes through. With mail off nothing is sent; if off-site backups failed for more than a day while it was off, the alert goes out at the first failing run after you turn mail on.

**Backups by mail.** On the Cadangan card the treasurer can have the newest backup mailed to her own address every day or every week (at most one in any 23 hours 55 minutes, or 7 days less 5 minutes, and only when it differs from the last one mailed), and *Kirim cadangan sekarang* sends it at once. Both send a backup that already exists, a `scheduled` or `manual` dump; neither writes one. A daily or weekly send that fails is tried again at the next hourly pass; *Kirim cadangan sekarang* says at once why it failed. The card shows why the last send failed.

- **The file is always encrypted.** It is the same [age](https://age-encryption.org) file an off-site copy is, under the backup passphrase set on the Cadangan card, and is named the same way (`...k<N>.zip.age`). A plain backup is never mailed, so backups by mail need a passphrase. Whoever loses it cannot open what was mailed.
- **To open it**, either restore it in the app (*Pulihkan dari file* on the Cadangan page, which asks for the passphrase), or run `age -d -o backup.zip <the attached file>` and enter the passphrase.
- **Too big to attach.** An encrypted backup over `URUNI_MAIL_MAX_ATTACHMENT_MB` (default 20) is not attached: the mail says so and points to the download on the Cadangan page. Receipt photos are what make a backup large.
- **Check your relay's own message limit.** An attachment grows by about a third on the wire (base64), so the relay, and the mailbox that receives it, must allow messages of about **1.4 times** `URUNI_MAIL_MAX_ATTACHMENT_MB`: about 28 MB at the default. If the relay allows less, lower the variable below its limit divided by 1.4, so an oversized backup arrives as the notice instead of failing at every hourly pass.

## Data & backups

Your data lives on three Docker volumes: `uruni-data` (the database), `uruni-uploads` (receipt photos) and `uruni-backups`. Everything below concerns the last one, which the app writes to on its own.

**What the app writes.** All of these go to `uruni-backups`. Each zip holds the data as JSON plus every receipt photo, the same file as a download from Pengaturan.

| File | When | Kept |
|---|---|---|
| `uruni-<date>-<time>-utc-scheduled-...zip` | At most once in any 23 hours 55 minutes, only if something changed since the last one, checked at the scheduled minute of each hour; and at the first such minute after a start when no dump in the current format exists | the newest 7 |
| `uruni-<date>-<time>-manual-...zip` | When the treasurer presses *Cadangkan sekarang* on the Cadangan card, and only if something changed since the newest scheduled or manual dump | the newest 3 |
| `uruni-<date>-<time>-pre-restore-...zip` | Just before a restore (or `migrate down`) changes anything | the newest 3 |
| `uruni-pre-upgrade-<date>-<time>_from-<v>_to-<v>.sqlite` | The first time a new version starts, before it migrates: a raw copy of the database the previous version can open (stamped in WIB, whatever the fund's zone: no fund can be read that early) | the newest 3 |

A dump's name is stamped in UTC, after the date and time: `uruni-20261224-012345-utc-scheduled-...zip`. Older names stay readable and keep the meaning they had: `daily` is the old word for `scheduled`, a name with no token is Asia/Jakarta, and `utc8` or `utc9` is WITA or WIT. They count in the same slots, and an off-site object uploaded under an old name is still recognised, so nothing is uploaded again for the rename.

*Cadangkan sekarang* is on the Cadangan card and works with or without off-site storage: it writes a `manual` dump when the fund has changed and says plainly when it has not. A manual dump has its own three slots, so pressing it often never pushes out the week of scheduled dumps.

**A damaged dump is moved aside, never used.** Before the app relies on a dump (to decide nothing changed, to reuse a safety net, to upload, refresh or mail it), it reads the whole zip and checks it against the hash in its name ([ADR-065](./docs/ADR/065-a-backup-is-proven-before-it-is-relied-on.md)). One that fails is renamed `<name>.zip.damaged`, mode 0600, in the same folder, with a warning in the log (`a backup is damaged`), and a fresh dump of the same data is written: at once by the pass, press or restore that found it, or by the next scheduled pass when an upload or mail found it. A `.damaged` file is out of the list, out of the slots and never sent; the app never deletes it. Look at it if you want to know what happened, then delete it.

The dump list in Pengaturan > Cadangan shows the zips; download one there, and **restore happens in the app** from the same screen. The pre-upgrade copies are for rolling an upgrade back (see [Upgrading](#upgrading)) and do not appear in the app.

**Copy them off the machine.** The backups volume sits on the same disk as the database, so a dead disk or a deleted server takes both. Uruni can send its daily and manual dumps to your own S3-compatible bucket (AWS S3, Cloudflare R2, Backblaze B2, Tigris, Wasabi, MinIO and the like) by itself, with no tool installed on the host, no cron job and no shell work ([ADR-053](./docs/ADR/053-off-site-backups-to-s3.md)). It is off until you set it up, and it is the only way on a host with no root crontab. Downloading a backup from Pengaturan and keeping it somewhere safe also counts as an off-site copy, just a manual one.

1. Create a bucket for this instance alone, and an access key limited to it that can put, get and list objects (`s3:PutObject`, `s3:GetObject`, `s3:ListBucket`). Share it with nothing else. Another Uruni instance's backups would show up in this one's restore list, and both instances could take each other's uploads for their own and skip backups that were never sent. Another app's files Uruni simply ignores, but the key would then reach that app's backups too, so a stolen server could read or overwrite them, and one lifecycle rule would set how long both apps' backups are kept. Where your provider can make the key **unable to delete**, make it so: Uruni never deletes remote backups, and a key that cannot delete means a stolen server cannot wipe them. Not every provider can: see *Choosing a provider* below.
2. In Pengaturan > Cadangan, set the backup passphrase (*Frasa sandi*, at least 12 characters, typed twice); the off-site section (*Cadangan di luar server*) offers the same button while none is set. Then, in that section, enter the endpoint, bucket, region, and the access key and secret key. Every change to these settings or the passphrase asks for your password, and so does removing the settings. Removing them keeps the passphrase; clearing the passphrase is refused while the off-site settings stand. Press *Tes koneksi*: it writes a small test file, lists the bucket and reads the file back. `https://` is required; plain `http://` works only for an address on your own network (a MinIO next to the app), and nothing that resolves to a link-local or metadata address is ever contacted.
3. Saving starts the first upload at once. After that, every scheduled pass (the minute `URUNI_SCHEDULE_MINUTE` names, every hour) and every *Cadangkan sekarang* uploads every daily and manual dump the bucket lacks, newest first, so a day the bucket was unreachable heals itself. *Cadangkan sekarang* (on the Cadangan card) first writes a fresh manual dump if anything changed since the newest one (a second dump on the same day is normal then), and says plainly when there is nothing new. The local folder keeps only the newest seven daily and three manual dumps, so an outage longer than that loses the oldest ones for good. The Cadangan card shows the last off-site backup that landed, or why one failed. Each run also keeps the newest copy fresh: if the newest dump's object in the bucket was last written more than 7 days ago, the run uploads it again under the same name (the same content, freshly encrypted), so a fund that never changes does not let its only off-site copy age out under your lifecycle rule.
4. To watch it from outside, read `/healthz`: it carries `last_offsite_at` (the newest daily or manual dump the bucket holds, read from the dump's name) and `last_daily_dump_at` (the newest daily or manual dump on the server), and **when they are equal the newest dump is off-site**. That is all it proves: uploads go newest first, so older dumps may still be missing until the run finishes, and a run that keeps failing part-way leaves exactly that. Do not compare against `last_dump_at`: that counts every kind of dump, including the safety net a restore writes, which is never uploaded. If the settings file is there but cannot be read or used, both fields are absent and `/healthz` carries `"offsite": "needs_attention"` instead (and the log says why every hour), so alert on that field as well as on a stale `last_offsite_at`: otherwise a broken file looks exactly like off-site never set up. To get out of it, save the settings again in the app. If the file opens but cannot be used (edited by hand, damaged), that save first moves it to `offsite/settings.json.invalid` (mode 0600, one copy, logged as `moved the invalid off-site settings file aside`) and then writes a new one ([ADR-065](./docs/ADR/065-a-backup-is-proven-before-it-is-relied-on.md)). Keep that copy until you know the passphrase you used before: the backups already in the bucket open only with it. A file that cannot be read at all (permissions, a disk error) is never replaced; every save is refused until you repair it.

What leaves the host: each daily and manual dump, including the one the first pass after an upgrade writes in the new format, **encrypted on the server with your passphrase** in the standard [age](https://age-encryption.org) format and named like the dump, with `.k<N>.zip.age` in place of `.zip`. `N` counts passphrases: change the passphrase and the next run uploads every dump still on the server again under the new one, and the older ones stay in the bucket until your expiry rule removes them. On a new server with no settings file, saving the bucket looks at it and goes above the highest `N` it finds, so the dumps on the new server are uploaded once more even if you set the same passphrase. The pre-restore safety nets and the pre-upgrade `.sqlite` copies stay local. The settings sit in one file, `offsite/settings.json` on the `uruni-data` volume (mode 0600), never in the database or in a backup, so a restore never changes where backups go. The app now makes outbound HTTPS requests to the endpoint; allow them if you restrict the container's egress.

- **Keep the passphrase somewhere other than this server.** There is no way to recover it: without it the backups cannot be read, and a backup whose only key died with the server is no backup. Backups written under an older passphrase still need that one.
- **Set a lifecycle rule on the bucket, or it grows forever.** Uruni never deletes, so expiry is the bucket's job. In the provider's console this is usually "expire objects after N days"; the S3 API form (`PutBucketLifecycleConfiguration`, or `aws s3api put-bucket-lifecycle-configuration --lifecycle-configuration file://rule.json` against your provider's endpoint) is:

  ```json
  {
    "Rules": [
      {
        "ID": "uruni-expire-old-dumps",
        "Status": "Enabled",
        "Filter": { "Prefix": "uruni-" },
        "Expiration": { "Days": 90 },
        "NoncurrentVersionExpiration": { "NoncurrentDays": 30 }
      }
    ]
  }
  ```

  **Use at least 30 days for `Expiration` (90 is a good default).** Uruni uploads the newest dump again once its copy is 7 days old, so the newest copy in the bucket is never much older than a week; a rule shorter than 30 days leaves too little margin for that, and for you to notice a stopped server. Beyond that, choose the days by how far back you would want to go: a mistake found a month later needs more than a month of backups. **With versioning on, `Expiration` alone does not free anything**: it only hides the current version behind a delete marker, and the bucket still grows until `NoncurrentVersionExpiration` removes the old versions. Keep that second number at least as long as you would need to notice a stolen key, since it is also how long an overwritten backup can be recovered. Providers differ in what they accept here; the table below links each one's own page.
- **Restore from the bucket** in Pengaturan > Cadangan: the bucket's backups are listed beside the local dumps, and choosing one goes through the same preview, password and safety-net dump as any restore. A file you downloaded from the provider by hand shows a passphrase field when you pick it in *Pulihkan dari file*. A file you encrypted yourself with `age -p` is refused there (its work factor is higher than Uruni's own files use); open it with `age -d` and upload the zip.
- **If the app will not start**, the backups do not need Uruni to be opened: download the object from your provider, run `age -d -o backup.zip <object>` (the [age](https://age-encryption.org) tool is packaged by most Linux distributions and Homebrew) and enter the passphrase, then `rebuild --from backup.zip` as in [Upgrading](#upgrading) or [Disaster recovery](#disaster-recovery). That is the way back when the database fails its boot check and the backups folder is gone too.

**Choosing a provider.** Encryption means a thief who takes the server, and with it the bucket keys, cannot read your backups. Whether they can **destroy** them depends on the provider. A key that can upload can also overwrite an object with junk, so surviving a stolen key needs both:

- a key that can put, get and list **but not delete**, and
- **versioning or Object Lock** on the bucket, so an overwritten backup keeps its earlier version.

Without both, the backups are still private and still there after an ordinary disaster (a dead disk, a deleted server), which is what this feature is for; they are just not safe from someone holding the keys. What each provider documents, checked against its own pages on 2026-12-16 (providers change; check again before you rely on it):

| Provider | Key without delete | Versioning or Object Lock | Lifecycle expiry | Survives a stolen key |
|---|---|---|---|---|
| AWS S3 | Yes: an IAM policy granting only `s3:PutObject`, `s3:GetObject`, `s3:ListBucket` ([actions](https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazons3.html)) | Both ([versioning](https://docs.aws.amazon.com/AmazonS3/latest/userguide/versioning-workflows.html), [Object Lock](https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-lock.html)) | Yes; add noncurrent expiry on a versioned bucket ([lifecycle](https://docs.aws.amazon.com/AmazonS3/latest/userguide/lifecycle-expire-general-considerations.html)) | Yes |
| Backblaze B2 | Yes: an application key for one bucket with `listFiles`, `readFiles`, `writeFiles` and not `deleteFiles` ([keys](https://www.backblaze.com/docs/cloud-storage-application-keys)) | Versions kept by default; Object Lock over the S3 API ([Object Lock](https://www.backblaze.com/docs/cloud-storage-object-lock)) | Yes, as B2's own rules ([lifecycle](https://www.backblaze.com/docs/cloud-storage-lifecycle-rules)) | Yes |
| MinIO (self-hosted) | Yes: a policy without `s3:DeleteObject` ([access](https://docs.min.io/enterprise/aistor-object-store/administration/iam/access/)) | Both ([versioning](https://docs.min.io/enterprise/aistor-object-store/administration/objects-and-versioning/versioning/)) | Yes, `mc ilm rule add` with `--noncurrent-expire-days` too ([lifecycle](https://min.io/docs/minio/linux/administration/object-management/create-lifecycle-management-expiration-rule.html)) | Yes |
| Tigris | Yes: an IAM policy without `s3:DeleteObject` ([IAM](https://www.tigrisdata.com/docs/iam/)) | Only on snapshot-enabled buckets ([S3 API](https://www.tigrisdata.com/docs/api/s3/), [snapshots](https://www.tigrisdata.com/docs/snapshots/)) | Yes, but not on snapshot buckets ([expiration](https://www.tigrisdata.com/docs/buckets/objects-expiration/)) | Not with a lifecycle rule: one bucket cannot have both |
| Cloudflare R2 | Not documented: tokens are "Object Read & Write" or "Object Read only" ([tokens](https://developers.cloudflare.com/r2/api/tokens/)) | No: both are unimplemented ([S3 API](https://developers.cloudflare.com/r2/api/s3/api/)) | Yes ([lifecycle](https://developers.cloudflare.com/r2/buckets/object-lifecycles/)) | No |
| Wasabi | Not confirmed in its docs ([bucket policy](https://docs.wasabi.com/docs/bucket-policy)) | Both; Object Lock only when the bucket is created ([Object Lock](https://docs.wasabi.com/docs/object-locking)) | Yes ([lifecycle](https://docs.wasabi.com/docs/lifecycle-1)) | Not confirmed |
| Scaleway | Not confirmed in its docs ([permissions](https://www.scaleway.com/en/docs/object-storage/reference-content/s3-iam-permissions-equivalence/)) | Both ([versioning](https://www.scaleway.com/en/docs/object-storage/how-to/use-bucket-versioning/), [Object Lock](https://www.scaleway.com/en/docs/object-storage/how-to/use-object-lock/)) | Yes ([lifecycle](https://www.scaleway.com/en/docs/storage/object/api-cli/lifecycle-rules-api/)) | Not confirmed |

"Not confirmed" means the provider's pages did not settle it either way, not that it is missing: try it before you count on it, by pressing *Tes koneksi* (which needs put, get and list) and then attempting a delete with the same key from your provider's own tool, which should be refused.

**From the host instead.** For a destination that is not S3 (SFTP, WebDAV, another machine), or if you already run restic or rclone, syncing `uruni-backups` off the host still works, alongside the setting above or instead of it. A worked example with [restic](https://restic.net) to any S3-compatible bucket, run from the host's root crontab:

```sh
#!/bin/sh
# /usr/local/bin/uruni-offsite.sh (chmod 700)
# /etc/uruni-backup.env (chmod 600): RESTIC_REPOSITORY=s3:https://<endpoint>/<bucket>/uruni,
# RESTIC_PASSWORD=..., AWS_ACCESS_KEY_ID=..., AWS_SECRET_ACCESS_KEY=...
# Find the volume's real name with: docker volume ls | grep uruni-backups
set -a; . /etc/uruni-backup.env; set +a
DIR=$(docker volume inspect -f '{{ .Mountpoint }}' uruni_uruni-backups)
restic backup "$DIR" \
  && restic forget --keep-daily 14 --keep-weekly 8 --keep-monthly 12 --prune \
  && curl -fsS -m 10 --retry 3 https://hc-ping.com/<your-check-uuid>
```

```cron
30 3 * * * /usr/local/bin/uruni-offsite.sh
```

- **restic encrypts the copy**, and that matters (see below). Keep `RESTIC_PASSWORD` somewhere other than this server too. With rclone instead, use a `crypt` remote.
- **The last line pings a dead-man's switch** (for example healthchecks.io) only when the backup and prune succeed, so a backup that silently stops landing raises an alert.

Either way, **aim for** losing at most a day of entries (RPO 24 h) and being back within four hours (RTO 4 h). Once a quarter, restore the newest off-site dump into a throwaway instance and check its balances match the live one; a backup you have never restored is a hope.

**Treat every backup as sensitive.** A zip holds every member's name and amount, the treasurer's password hash, and the public report's link (`report_slug`). The link is the only thing guarding the report, so anyone holding a backup can read the live report. The backups Uruni sends off-site are encrypted; the zips in the backups volume, a download from Pengaturan and any file you copy off by hand are not, so keep those encrypted and off any public location. The off-site settings file holds the bucket keys and the passphrase in plain text (mode 0600, on the `uruni-data` volume): treat it, and any snapshot of that volume, the same way. If a backup leaks, renew the link in Pengaturan (Buat tautan baru) and set a new treasurer password (see [Getting back in](#getting-back-in)).

**Replacing the database file by hand.** Stop the app first (`docker compose stop app`). A file swapped under a running server is detected and the app reports itself unhealthy ([#278](https://github.com/kerti/uruni/issues/278)), but anything written in between is lost. When you put a file in place, delete `uruni.db-wal` and `uruni.db-shm` beside it if they exist, or SQLite may replay the old file's pending writes onto it.

## Upgrading

The version is your **upgrade contract**: patch = drop-in; minor = additive migration, applied on boot, drop-in; major = breaking but data survives, **read the release notes** for manual steps. Bump `URUNI_TAG`, then `docker compose pull && docker compose up -d`.

> **The contract starts at `v1.0.0`.** Every `0.x` build is a preview: the schema is a single migration file that is still being edited in place, so an upgrade can require starting your data over ([ADR-025](./docs/ADR/025-one-migration-file-until-1.0.md)). Run `0.x` only on data you are willing to re-enter, and read the release notes before bumping `URUNI_TAG`.

**Upgrading across a schema change.** A build whose schema changed refuses to start on a database made by an older one, and under compose's `restart: unless-stopped` that is a restart loop: `docker compose ps` shows the app restarting and the site is down. `docker compose logs app` ends with `uruni: database schema does not match this version`, naming what differs. Nothing in your data has been touched, so putting the previous `URUNI_TAG` back and running `docker compose up -d` returns you to where you were. The release notes say when a release changes the schema, so you can do it in this order rather than find out:

1. On the old version, download a backup from Pengaturan > Cadangan, as the last thing anyone does there. Copy it to the host, readable by the container (`chmod 644 backup.zip`).
2. `docker compose down`, then set the new `URUNI_TAG` in `.env`.
3. `docker compose run --rm -v "$PWD:/in:ro" app rebuild --from /in/backup.zip`. It refuses a backup that is older than the database (or another instance's), builds a new database of the new schema with your login carried over, checks that every fund's balance came out the same, and keeps the old file next to it as `uruni.db.pre-<version>-<date>-<time>`.
4. `docker compose up -d`, and sign in again.

`make upgrade-rehearsal BACKUP=<backup.zip>` in a source checkout rehearses it on a copy first.

**Upgrading to `v0.12.0` or later from an older release: the app's port moved.** The app listens on `16720`, not `8080` ([ADR-052](./docs/ADR/052-one-port-grid-across-sibling-projects.md)). Nothing on the host changes, because the compose file never publishes the port, but Caddy has to know: take `Caddyfile` and `docker-compose.yml` from the new release along with the new `URUNI_TAG`, or change `reverse_proxy app:8080` to `app:16720` in your own `Caddyfile`. Until then the site answers `502` while the app itself is healthy. If you cannot change Caddy's target, set `PORT=8080` in `.env` instead and the app stays where it was.

**Backups across a format change.** A backup file carries a `format_version`. A build reads its own and every older one it has an upgrade step for, converting it as it reads (the in-app restore, the stored-dump list and `rebuild` all do), and refuses a newer one; the release notes say which formats a build reads. The release that moved the backup to format 2 (member tiers by month, the fund's time zone) reads the previous release's format-1 backups, so step 1 above works unchanged. It writes only format 2, which the previous release cannot restore: keep the backup from step 1 until you are sure of the upgrade.

**Never run `uruni migrate down` on `0.x`.** There is one migration, so one step down is the whole schema: it empties the database. It takes a backup zip first and refuses while the app runs, but it is not a way back from an upgrade; the two below are.

### Rolling back

- **An upgrade without a schema change** left your data in a shape the previous version reads: put the previous `URUNI_TAG` back in `.env` and `docker compose up -d`.
- **After a rebuild**, the old database is still beside the new one. The image has no shell, so move files with a throwaway container (`65532` is the app's user, which must own the database):

  ```sh
  docker compose down
  docker run --rm -v uruni_uruni-data:/data -v uruni_uruni-backups:/backups alpine:3 sh -c '
    cd /data && rm -f uruni.db-wal uruni.db-shm &&
    mv uruni.db uruni.db.rolled-back && mv uruni.db.pre-<version>-<date>-<time> uruni.db &&
    chown 65532:65532 uruni.db && rm -f /backups/uruni-boot-version'
  # set the previous URUNI_TAG in .env, then
  docker compose up -d
  ```

- **If that file is gone**, the newest `uruni-pre-upgrade-...sqlite` in the backups volume is the same thing: the database as it was the moment before the new version first touched it. Copy it to `/data/uruni.db` the same way, with the same `rm` of `-wal`, `-shm` and `uruni-boot-version`.

Either way, anything entered on the new version is lost and must be entered again.

## Disaster recovery

**If the server is lost and your backups are in a bucket, do this first, before anything else: suspend the bucket's lifecycle rule, or copy the newest `.zip.age` object out of the bucket to somewhere safe.** Uruni refreshes the newest copy weekly only while it runs; with the server gone nothing refreshes it, and the lifecycle rule keeps counting down to the day it expires. With the rule at 30 days or more you have at least three weeks, but the first ten minutes cost nothing. Then restore on a fresh host as below, and turn the rule back on once the new server is uploading.

The host is gone, and you have an off-site backup zip:

1. Prepare a new host as in [Before you start](#before-you-start), with the same domain pointed at it and the same `URUNI_TAG` as the backup came from, or a later one whose release notes say it reads that backup.
2. `cp env.example .env`, set `URUNI_BASE_URL`, and copy the backup next to it (`chmod 644`).
3. Rebuild the database from it before anything starts: `docker compose run --rm -v "$PWD:/in:ro" app rebuild --from /in/backup.zip`. On an empty volume there is nothing to compare against, so it simply builds the database, the treasurer's login included, and the instance is never open to a first registration.
4. `docker compose up -d`, sign in with the password the treasurer had when the backup was taken, and check the balances against the bank.

If you would rather not use `rebuild`: start only the app, run `create-user` as in [First run](#first-run), then `docker compose up -d`, sign in, and restore the zip from Pengaturan > Cadangan. That keeps the new login instead of the backup's.

**If your copy is an encrypted `.zip.age`** (what the in-app off-site setting writes), there are two ways in, and either keeps the new login.

- **Through the app**, which needs no extra tool: do steps 1 and 2 above (no backup file needed), start only the app, run `create-user` as in [First run](#first-run), then `docker compose up -d` and sign in. A fund-less instance shows the setup screen first, so create a placeholder fund (any name; the restore replaces it). Then in Pengaturan set the same passphrase (you kept it somewhere else, as above) and enter the same bucket and keys and restore from the bucket's list in Pengaturan > Cadangan. Or download the file from your provider and restore it with *Pulihkan dari file*, which shows a passphrase field.
- **By hand**, with `rebuild`: `age -d -o backup.zip <the .zip.age file>`, enter the passphrase, then steps 2 and 3 above with that `backup.zip`. This is the way when the app itself will not start.

## Checking what runs

To see what you are actually running:

```bash
docker compose exec app /uruni version   # uruni v0.1.0-alpha.1 (commit 1a2b3c4)
curl https://your-domain/healthz         # {"status":"ok","version":"v0.1.0-alpha.1","commit":"1a2b3c4"}
```

`/healthz` is unauthenticated, so the second one works from anywhere and needs no shell on the host — handy for confirming an upgrade actually took.

### Verifying an image

Every release image is built by this repository's release workflow from the tagged commit, and carries a signed attestation saying so. Before you pull a new `URUNI_TAG`, check it with the [GitHub CLI](https://cli.github.com) (signed in, `gh auth login`):

```sh
gh attestation verify oci://ghcr.io/kerti/uruni:<tag> \
  --repo kerti/uruni \
  --signer-workflow kerti/uruni/.github/workflows/release.yml
```

It succeeds only if the image's digest was attested by that workflow; it names the commit and the run. Anything else means the image did not come from this repository: do not run it. The image also carries its software bill of materials (the Go modules compiled into the binary and the base image's packages, as SPDX) and its full build provenance: `docker buildx imagetools inspect ghcr.io/kerti/uruni:<tag> --format '{{ json .SBOM }}'` prints the first, `'{{ json .Provenance }}'` the second.
