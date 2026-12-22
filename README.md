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

## Run it on your own server, without Supabase

`scripts/deploy-remote.sh up <ssh host> <server url> <api url>` copies the whole stack to a Docker host.
Point the first address at its port 8440 and the second at 8441 with a tunnel or reverse proxy on that host.
No email is sent: read sign-in codes on the host's port 8442, for example through `ssh -L 8442:localhost:8442`.
Backups are encrypted with the `BACKUP_KEY` in the host's `.env`; keep a copy of it elsewhere.

## License

[AGPL-3.0](LICENSE)
