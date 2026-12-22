# Percolate

> **Use of AI:** I'm a person building Percolate with help from AI, mainly Claude Code, for planning, writing,
> tidying, documenting and reviewing code. It isn't generated on autopilot or "vibe coded": I make the
> decisions, and nothing is released until I've read it, tested it and chosen to include it. AI is what lets
> one person take on a project this size, and I think you should know that.

A self-hosted server for audiobooks, ebooks and comics, with reading together built in: circles, listening
together, shared highlights and wish lists. It's made to work with the Steeped app.

**Status: early, not ready for real use.** The server runs: invite-only sign-in, uploads, streaming, an
Audiobookshelf import, backups and a small admin screen. The apps can't use it yet.

## Run it

You need a Supabase project (the free plan works), Docker, and a folder for your books.

1. Create a file called `.env` next to `compose.yaml`:

   ```
   SUPABASE_URL=https://your-project.supabase.co
   SUPABASE_ANON_KEY=your publishable key
   DATABASE_URL=the "session pooler" connection string, with your database password
   PERCOLATE_LIBRARY_PATH=/path/to/an/empty/folder/for/books
   ```

2. The folder must be writable by user id 10001: `sudo chown 10001 /path/to/books`.
3. `docker compose up -d`. The server creates its tables on first start.
4. Sign up once in your Supabase project, then make yourself admin:
   `docker compose exec percolate percolate create-admin <your user id> <username> "<your name>"`.
5. Open `http://your-server:8440/admin/`.

Put it behind HTTPS before anyone uses it from outside your network.

**Optional settings:** `SUPABASE_SERVICE_KEY` (child accounts and two-factor recovery), and
`PERCOLATE_BACKUP_DIR=/backups` with a `PERCOLATE_BACKUP_KEY` of 20 characters or more (encrypted nightly
backups; keep the key somewhere safe, since backups can't be read without it).

**Moving from Audiobookshelf:** `percolate import <folder> <your user id>` copies a library without changing
it, and `percolate import-progress <your user id> --dry-run` shows what listening progress would come across.

## Try it on one machine

No Supabase account needed. With podman installed:

```
scripts/run-local.sh up
scripts/run-local.sh admin you@example.test
scripts/run-local.sh add /path/to/Author/Book/folders you@example.test
```

The admin page is at `http://localhost:8440/admin/`. Sign-in emails are not sent; their codes appear at
`http://localhost:8442`. `down` stops it and keeps your data, `reset` deletes it. This is for trying things
out: it has no HTTPS and doesn't start at boot.

## Run it on your own server, with a Supabase project

`scripts/deploy-remote.sh hosted <ssh host> [settings file]` puts only the Percolate server on a Docker host,
with your Supabase project doing sign-in and data. The settings file needs `SUPABASE_URL`, `SUPABASE_ANON_KEY`
and `DATABASE_URL` (the session pooler string), plus `SUPABASE_SERVICE_KEY` and `SUPABASE_JWT_SECRET` if you
use them. Only those lines are copied to the host's `.env`; without a file, they must already be there.
Point your server address at the host's port 8440. Running it on a host that had the self-contained stack
removes that stack's containers and keeps its volumes. It does not move any data.

Email is set in the Supabase dashboard, not on the host: turn on custom SMTP, and change the email templates
to show `{{ .Token }}` instead of a link.

## Run it on your own server, without Supabase

`scripts/deploy-remote.sh up <ssh host> <server url> <api url>` copies the whole stack to a Docker host.
Point the first address at its port 8440 and the second at 8441 with a tunnel or reverse proxy on that host.
Until you set up email, none is sent: read sign-in codes on the host's port 8442, for example through
`ssh -L 8442:localhost:8442`.
Backups are encrypted with the `BACKUP_KEY` in the host's `.env`; keep a copy of it elsewhere.

### Sending email

For the self-contained stack. Run one of these yourself, in a terminal. It asks for the account on the host, keeps it only in the host's
`.env`, and restarts sign-in. After updating an older install, run `up` first.

```
scripts/deploy-remote.sh mail <ssh host> proton   # a Proton address on your own domain
scripts/deploy-remote.sh mail <ssh host> other    # any SMTP server: port 587 (STARTTLS) or 465 (TLS)
scripts/deploy-remote.sh mail <ssh host> off      # back to the codes page
```

For Proton you need a paid Proton Mail plan and an address on your own domain that is set up in Proton.
[Make an SMTP token](https://proton.me/support/smtp-submission): in Proton Mail on the web, **Settings → All
settings → IMAP/SMTP → SMTP tokens → Generate token**, name it, pick the address, and enter your Proton
password there. The token is shown once; paste it when `mail` asks for it. Deleting it in Proton stops the
server sending.

With email on, the codes page shows nothing. Anyone who can reach your sign-in address can ask it to email
a code to any address (at most 30 emails an hour), so keep an eye on the account. Proton is
[not meant for bulk mail](https://proton.me/support/email-sending-limits).

## License

[AGPL-3.0](LICENSE)
