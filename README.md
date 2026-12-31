# Percolate

> **Use of AI:** I'm a person building Percolate with help from AI, mainly Claude Code, for planning, writing,
> tidying, documenting and reviewing code. It isn't generated on autopilot or "vibe coded": I make the
> decisions, and nothing is released until I've read it, tested it and chosen to include it. AI is what lets
> one person take on a project this size, and I think you should know that.

A self-hosted server for audiobooks, ebooks and comics, with reading together built in: circles, listening
together, shared highlights and wish lists. It's made to work with the Steeped app.

**Status: early, not ready for real use.** The server runs: invite-only sign-in, uploads, streaming, an
Audiobookshelf import, backups and a small admin screen. Steeped support is in progress and not yet released.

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
`PERCOLATE_BACKUP_DIR=/backups` with a `PERCOLATE_BACKUP_KEY` of 20 characters or more (encrypted backups,
off until turned on under Backups on the admin page; keep the key somewhere safe, since backups can't be read without it).

**Moving from Audiobookshelf:** `percolate import <folder> <your user id>` copies a library without changing
it, and `percolate import-progress <your user id> --dry-run` shows what listening progress would come across.
The same progress import is on the admin page under Import: give the Audiobookshelf address, an admin's
API key (used for that run only) and your username there, check first, then import. It can be run again to
catch up on anything listened to since.
The progress import also fetches the covers Audiobookshelf keeps apart from the book folders. Add
`--create-accounts` to give everyone with an email address an account, matched by that address. No
email is sent; they sign in with an emailed code, Google or Apple. It needs `SUPABASE_SERVICE_KEY`,
and a mail sender set up in Supabase before codes reach people outside the project's team. New
accounts see no books until you share yours with them on the admin page.

## Try it on one machine

No Supabase account needed. With podman installed:

```
scripts/run-local.sh up
scripts/run-local.sh admin you@example.test
scripts/run-local.sh add /path/to/Author/Book/folders you@example.test
```

`python3 scripts/admin-e2e.py` then tries every admin tool against it.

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
Backups are off until you turn them on in the admin page. They are encrypted with the `BACKUP_KEY` in the host's `.env`; keep a copy of it elsewhere.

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

## Sign in with Apple and Google

Off until you set them up; the app shows the buttons only on a server that has them. Members still need an
invite: an Apple or Google account that was never invited gets nothing. An existing member is matched by email
address, so someone who hides their email from Apple has to use the emailed code.

The admin page shows which of these each member has linked, and can unlink one, which also signs the member
out. An account with the member's sign-in email links again the next time it is used, so to keep someone out,
disable them instead.

The callback address both providers ask for is `<your sign-in address>/auth/v1/callback`, where the sign-in
address is `API_URL` (or your Supabase project's URL).

**Google** (console.cloud.google.com): create a project, set up the OAuth consent screen, then create an OAuth
client of type "Web application" with the callback address as an authorised redirect URI. Keep the client ID
and secret.

Setting `GOOGLE_CLIENT_ID` to that web client ID lets the Android app sign in with the phone's own account
sheet. That only works if the same Google project also has an "Android" client for the app's package name and
signing certificate, which Google allows in one project only, so leave it unset unless you build the app
yourself. Without it the app signs in through a browser tab.

**Apple** (developer.apple.com, needs a paid developer account): create an App ID with "Sign in with Apple",
then a Services ID whose return URL is the callback address, then a key for Sign in with Apple. Apple's
"secret" is a token you generate from that key, and it expires after at most 6 months, so note when to renew it.
Apple requires Sign in with Apple in an iPhone app that offers Google, so the app hides Google on iPhone until
Apple is set up too.

**Your own server** (`compose.yaml`): put these in the settings file, then recreate the `auth` container.

    GOOGLE_SIGN_IN=true
    GOOGLE_CLIENT_ID=...
    GOOGLE_SECRET=...
    APPLE_SIGN_IN=true
    APPLE_CLIENT_ID=<the Services ID>
    APPLE_SECRET=<the generated token>

**A Supabase project**: under Authentication, turn on the Google and Apple providers with the same values, and
add `steeped://app/percolate` to the allowed redirect URLs.

## Backups

**Backups are off until you turn them on.** Set `PERCOLATE_BACKUP_DIR` and `PERCOLATE_BACKUP_KEY` to give them a
place, then switch on "Back up every night" on the admin page. Nothing else turns it on, and a server updated from
before the switch starts with it off. "Back up now" makes one backup on this machine whenever you press it; the
hook and backup plugins run only while the switch is on. A backup stops copying, and freezes its plugins, while anybody
is streaming, and carries on 5 minutes after the last of it. A backup is an encrypted dump of
the database (the last 30 are kept) and an encrypted copy of every library file that has none yet. A copy is
removed 30 days after its file is permanently deleted. A failed backup is tried again an hour later, three times
in all, and admins are told.

**Copy the backup folder and the key somewhere else.** On the same machine they are lost with it, and without the
key they can't be read. `PERCOLATE_BACKUP_HOOK` names a program in the container that is run after each backup
with the backup folder as its argument, for example to copy it to another disk or an online store. Where plugins
can't be fenced in (see below), prefer this to a backup plugin.

### Restore a backup

`scripts/rehearse-restore.sh` runs these steps between two throwaway databases; run it after changing anything
about backups. In the commands, `percolate` stands for running the server's image with the backup folder mounted
and `PERCOLATE_BACKUP_KEY` set, for example
`docker run --rm -v <backup folder>:/backups -v <library>:/library -e PERCOLATE_BACKUP_KEY percolate:local`.

1. Make a new Supabase project (or a new self-contained stack) and start the server against it once, so that the
   tables exist. Then stop the server.
2. Books: `percolate restore-books /backups /library`. Files already there are left alone.
3. Database: `percolate restore-database /backups/database-<date>.sql.enc > restore.sql`, then
   `psql "<the project's database address>" -v ON_ERROR_STOP=1 -f restore.sql`. It replaces Percolate's rows with
   the backup's and adds the accounts, identities and second factors. It is one transaction: if it fails, nothing
   changes. **`restore.sql` holds sign-in secrets; delete it afterwards.**
4. Start the server. Set the Supabase sign-in settings again (email, providers, hooks): they are not in a backup.
   People sign in again.

## Updating

`scripts/deploy-remote.sh` backs up the database before the new server changes it if backups are turned on (or
if you run it with `BACKUP_NOW=1`). It keeps the running server's
image as `percolate:previous`, waits until the new one can reach the database, and prints how to go back.

## Stop strangers using up sign-in emails

With open sign-up, anyone who reaches your sign-in service can make it email any address until your hourly limit
is gone. In Supabase, under **Authentication → Hooks**, set **Before user created** to the Postgres function
`public.hook_before_user_created`. New email accounts then need an invite code, sent as `data: {"invite": code}`
with the request for a sign-in code. **Turn it on only once the app you use sends it**, or nobody can join.
Accounts made by an admin, and Apple and Google sign-ins, are not affected. A captcha on the same settings page
is the other defence.

## Lent books

The apps only stream a lent book. The server can't enforce that: whoever may play a file can also save the bytes
they are sent.

## Optional services

Each of these is off until you set it up, except book lookup and the update check, which only run when
someone asks. Put the settings in `.env`.

**Send to Kindle by email.** Set `SMTP_HOST`, `SMTP_USER`, `SMTP_PASSWORD`, and `SMTP_FROM` if the sending
address differs from the user name (`SMTP_PORT` is 587 unless you set it; 465 also works). For Proton, the
host is `smtp.protonmail.ch` and the password is an SMTP token (see "Sending email"). The server needs these
even when your Supabase project already sends sign-in email. Each person saves their Kindle's address in the
app and adds your sending address to Amazon's approved senders. EPUB and PDF only, up to 25 MB
(`PERCOLATE_KINDLE_MAX_MB`), 20 books a day each.

**KOReader.** Make a login for each e-reader in the app. In KOReader, open a book, then **Progress sync →
Custom sync server**, enter your server's address followed by `/koreader`, and choose **Login** (not
Register). Leave document matching on "Binary", so the server can tell which book it is. Places sync both
ways: from the app, KOReader jumps to the right EPUB chapter or comic page, not the exact line. For PDFs it
syncs between e-readers and into the app, but not from the app to an e-reader. KOReader's sync protocol has
no two-factor step, so each login is separate and can be removed.

**Comics in CBR.** These are converted to CBZ at night, or when asked. The uploaded file is kept until its
book is deleted, so it takes about twice the space on disk.

**Book details** come from [Open Library](https://openlibrary.org/developers/api), only when an uploader or
admin looks a book up. Set `PERCOLATE_CONTACT` to an email or web address if you want them to be able to reach
you (they then allow faster requests). `PERCOLATE_LOOKUP=off` turns it off.

**The root account.** An admin can make one account root, on that account's page under Members. It then works only on
the admin page: in the apps and on e-readers it can't read or do anything, until this is undone. Only root sees
everyone's open wishes (under Wishes), and only root can let a `service` plugin see them or add books. Its books stay shared as they
were. Notices to admins show in the app, so keep an ordinary admin as well if you want those.

**Updates.** When an admin asks, the server asks GitHub for the latest release. Nothing about your server is
sent. `PERCOLATE_UPDATE_CHECK=off` turns it off.

**Push notifications** go through Firebase, to apps built with that same Firebase project. In the Firebase
console, make a project, then **Project settings → Service accounts → Generate new private key**. With
`compose.yaml`, set `FIREBASE_SERVICE_ACCOUNT_PATH` to the downloaded file; it must be readable by user id
10001. With `deploy-remote.sh hosted`, set `FIREBASE_SERVICE_ACCOUNT_FILE` in the settings file. Keep the file
secret. People are sent only the kinds they choose, and nothing until they do. With hosted Supabase, a
"server is down" push comes from Supabase instead: run `npx supabase login` once, then
`scripts/setup-server-down.sh`.

**Plugins** are small programs you add yourself: one folder each in the plugin folder (`PERCOLATE_PLUGIN_PATH`
with `compose.yaml`; `plugins/` beside `.env` with `deploy-remote.sh`), holding `plugin.json` and the program:

```json
{ "name": "Copy backups to my NAS", "kind": "backup", "exec": "run.sh" }
```

The program gets one JSON object on standard input and may print one. The image has `sh` and the usual small
tools, so anything more has to be in the folder, for example a single static binary such as `rclone`.

| Kind | Given | Prints |
|---|---|---|
| `backup` | `{"event":"backup","dir"}`, after each backup while backups are on | nothing |
| `notify` | `{"event":"notify","notice":{"event","text","data","created_at"}}`, for what admins are told | nothing |
| `metadata` | `{"event":"lookup","title","author","isbn"}` | `{"books":[{"title","authors","isbn","year","description"}]}` |
| `import` | `{"event":"import","dir"}`: fill `dir` with `Author/Book/` folders | nothing |

**What a backup plugin gets.** `dir` is the whole backup, already encrypted: `database-*.sql.enc`,
`books-index.enc` and `books/`. Copy all of it; a downloaded copy restores with the steps under "Restore a backup",
given the key, which is not in the folder. A run may take 12 hours, and other jobs wait for it. Its working folder
is emptied afterwards and an interrupted run starts again, so ask the destination what it already has. Exit with
an error and a message on standard error if anything wasn't copied: admins are shown it.

**Browsing books to wish for** (`browse`) is not a program. It joins a Refill server, a separate
program that finds books in shops and libraries, which people then look through from the app's wish list.
`plugin.json` holds its address, as this server reaches it, and the secret set on both sides, at least 32
characters:

```json
{ "name": "Refill", "kind": "browse", "url": "http://refill:8096", "secret": "..." }
```

Refill isn't told who is looking. Members with limits can't browse, as nothing there is rated.

**Programs of your own that ask this server for things, or bring it books** (`service`) are not run by it either. `plugin.json` holds a
secret of at least 32 characters and the scopes the program wants:

```json
{ "name": "My shelf helper", "kind": "service", "secret": "...", "scopes": ["wishes"] }
```

| Scope | Lets it ask for |
|---|---|
| `wishes` | `GET /api/v1/service/wishes`: every wish not yet got, private ones too. Title, author, forms, year and ISBN; never who made it, or their note |
| `books` | Adding books to one account's, and filling wishes with them. `plugin.json` must then also name that account, by id or username: `"books_to": "ann"`. It has to be allowed to upload, and its storage limit applies |

A book is brought in two steps, under a key the program chooses (`a-z`, `0-9` and `-`). Both can be repeated: the same
files never make a second book, and a wish is filled once.

1. `PUT /api/v1/service/books/<key>/<file name>` for each file, with its length: the audio, EPUB, PDF or comic files of
   **one** book, in folders if it has them, and a cover picture if there is one.
2. `POST /api/v1/service/books/<key>` with `{"title", "authors": [], "series": ["Name #1"], "isbn", "year", "wishes": []}`.
   `wishes` holds the ids of the wishes it is for. The answer is `{"books": [ids], "added", "filled"}`.

A filled wish leaves its owner's wish list, the book goes on their to-be-read list, and they get a notice (on their phone
too, if they turned on that kind). They can open the book even if its owner's books aren't shared with them. A child's
limits still apply: a book those hide appears on the child's list once a guardian allows it, and no notice is sent.

It sends `Authorization: Bearer <pass>`, a JWT signed with the secret (HS256): `iss` the plugin's folder name, `aud`
`percolate`, with `iat` and `exp` at most five minutes apart. Only the root account can approve one.

Set `PERCOLATE_PLUGIN_CATALOG` to the https address of a list of plugins to install them from the admin page. The
list is JSON: `[{"slug", "name", "kind", "description", "version", "url", "sha256"}]`, where `url` is a zip of the
plugin folder's files and `sha256` is the zip's. Only point it at a list you trust.

An admin approves a plugin before it runs or is used, and changing any of its files withdraws the approval. A plugin
isn't handed the server's settings or keys, **can** use the network, and runs as the same user as the server.

Where the kernel has Linux's Landlock, a plugin also can't read the library or the server's key files, and can
write only to its own temporary folder (an importer: the folder it fills). **Some systems, ZimaOS among them,
don't have it. There, approved plugins still run, with the server's own access to files: they can read and
change the library and read the Firebase key file.** The admin page says when this is so. Add only plugins you
trust, and keep a plugin's own passwords in its folder.

## For apps: database calls

Accounts and social data go straight to Supabase (`/rest/v1`), as the signed-in person. [`api/openapi.yaml`](api/openapi.yaml)
covers the server's own routes. This lists the calls added for lists, finishing and privacy.

### To be read and shelves

Both are rows in `playlists`, with their books in `playlist_items (playlist_id, book_id, ordinal, added_at)`.
`playlists.kind` is `shelf` or `tbr`. Each person has at most one `tbr` list: find it by `kind`, never by name.

- **Read in order:** `playlists?select=id,name,scope,kind,playlist_items(book_id,ordinal,added_at)`
  `&playlist_items.order=ordinal`. Places are unique and increase, but need not start at 0 or be consecutive.
- **`rpc/to_be_read`** `{p_book, p_on = true, p_top = false}` returns the list's id. It makes the list on first
  use (private), adds at the end or the top, or removes. Adding twice changes nothing.
- **`rpc/reorder_playlist`** `{p_playlist, p_books: [ids in order]}`, for any list of yours. Books left out
  keep their order, after the listed ones.
- **Adding to a shelf** is still an insert into `playlist_items`. The server chooses `ordinal` (the end), so
  whatever is sent is ignored.
- **Removing** is still a delete. Renaming and sharing are `PATCH playlists` of `name` or `scope`; no other
  column can be changed.
- A book **leaves the to-be-read list when finished** (any edition of the same work). Starting it keeps it.
- On someone else's list you see only the books you may read yourself.

### Finished and start over

- **`rpc/set_finished`** `{p_book, p_finished = true}`. Finished sets `progress.finished_at`. Not finished clears
  it, and moves a place at 99% or more back to the start.
- **`rpc/start_over`** `{p_book}`: back to the start and not finished.

### Circles

The owner may now `PATCH group_books` `starts_on` and `ends_on`.

### Titles, authors and series

`works`, `people`, `series` and `work_external_ids` return a row only if you may read a book that has it, or
meet it in something shared with you (review, wish list, circle, progress, tandem). A child never gets the
title of a book over their limit. So an embedded `works(title)` or `people(name)` can be `null`: show the row
without it. Writing a review, wish, post or circle book for a work you can't see is refused.

### Signing up

When the sign-up check is on (see "Stop strangers using up sign-in emails"), send the invite with the request for
a code: `POST /auth/v1/otp {"email", "create_user": true, "data": {"invite": "<code>"}}`. The invite is still
redeemed afterwards with `POST /api/v1/invites/redeem`.

### Streaming addresses

`POST /api/v1/files/{id}/link` gives an address good for 12 hours that now **survives a server restart**. When it
answers 404 ("this link has expired"), ask for a new one and carry on.

## License

[AGPL-3.0](LICENSE)
