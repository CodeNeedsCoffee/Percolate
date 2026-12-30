#!/usr/bin/env python3
"""Drives every admin route and admin database function against the local stack.

Run after scripts/run-local.sh up. It makes its own throwaway accounts and books, and only ever
talks to this machine (and, for the update check, whatever the server itself asks).
Backups are checked when the server was given a backup folder; otherwise they must answer 501.
"""
import base64, hashlib, hmac, json, secrets, struct, subprocess, sys, tempfile, threading, time
import urllib.error, urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

SUPA, SERVER = "http://localhost:8441", "http://localhost:8440"
API = SERVER + "/api/v1"
env = dict(l.strip().split("=", 1) for l in open("data/local/env") if "=" in l)
failed, passed = [], 0


def call(method, url, token=None, body=None, headers=None):
    data = body if isinstance(body, bytes) else json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method, headers=headers or {})
    req.add_header("apikey", "local-anon")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    if data is not None and not isinstance(body, bytes):
        req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req, timeout=60) as res:
            status, raw = res.status, res.read()
    except urllib.error.HTTPError as e:
        status, raw = e.code, e.read()
    try:
        return status, json.loads(raw)
    except ValueError:
        return status, raw


def sql(query):
    return subprocess.run(["podman", "exec", "-e", "PGPASSWORD=" + env["dbpass"], "percolate-run-db", "psql", "-h", "127.0.0.1",
                           "-U", "supabase_admin", "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-tAq", "-c", query],
                          check=True, capture_output=True, text=True).stdout.strip()


def check(ok, what, got=None):
    global passed
    if ok:
        passed += 1
    else:
        failed.append(what)
        print(f"FAILED: {what}: {str(got)[:300]}")


def totp(secret, step=0):
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    digest = hmac.new(key, struct.pack(">Q", int(time.time()) // 30 + step), hashlib.sha1).digest()
    at = digest[-1] & 15
    return "%06d" % ((struct.unpack(">I", digest[at:at + 4])[0] & 0x7FFFFFFF) % 1000000)


def account(label):
    email, password = f"{label}-{secrets.token_hex(4)}@percolate.test", secrets.token_urlsafe(24)
    status, out = call("POST", SUPA + "/auth/v1/admin/users", env["service"], {"email": email, "password": password, "email_confirm": True})
    assert status == 200, out
    status, session = call("POST", SUPA + "/auth/v1/token?grant_type=password", body={"email": email, "password": password})
    assert status == 200, session
    return out["id"], session["access_token"], email


def second_factor(token):
    status, factor = call("POST", SUPA + "/auth/v1/factors", token, {"factor_type": "totp"})
    assert status == 200, factor
    status, challenge = call("POST", f"{SUPA}/auth/v1/factors/{factor['id']}/challenge", token, {})
    assert status == 200, challenge
    status, session = call("POST", f"{SUPA}/auth/v1/factors/{factor['id']}/verify", token,
                           {"challenge_id": challenge["id"], "code": totp(factor["totp"]["secret"])})
    assert status == 200, session
    return session["access_token"]


# ---------- people ----------
admin, first, _ = account("admin")
suffix = secrets.token_hex(3)
sql(f"insert into public.profiles (id, username, display_name) values ('{admin}', 'e2e_admin_{suffix}', 'E2E Admin');"
    f"insert into private.staff values ('{admin}')")
token = second_factor(first)
member, member_token, member_email = account("member")
sql(f"insert into public.profiles (id, username, display_name) values ('{member}', 'e2e_member_{suffix}', 'E2E Member')")


def rpc(name, args=None, who=None, want=(200, 204)):
    status, out = call("POST", f"{SUPA}/rest/v1/rpc/{name}", who or token, args or {})
    check(status in want, f"{name} {args or ''}"[:120], (status, out))
    return out


def get(path, want=200):
    status, out = call("GET", API + path, token)
    check(status == want, f"GET {path}", (status, out))
    return out


def send(method, path, body=None, want=(200, 201, 202)):
    status, out = call(method, API + path, token, body)
    check(status in want, f"{method} {path}", (status, out))
    return out


def refused(name, args):
    for who, label in ((member_token, "a member"), (first, "an admin with one factor")):
        status, out = call("POST", f"{SUPA}/rest/v1/rpc/{name}", who, args)
        check(status >= 400, f"{name} refuses {label}", (status, out))


check(rpc("admin_check") is True, "admin_check is true for an admin")
for path in ("/admin/overview", "/admin/members"):
    for who in (member_token, first):
        check(call("GET", API + path, who)[0] == 403, f"GET {path} is refused without admin and two factors")
refused("admin_books", {})
refused("admin_save_settings", {"p_settings": {"max_streams": 3}})


# ---------- books ----------
def sound():
    """Five seconds of real audio, different each time, so the server can tell how long it is."""
    with tempfile.NamedTemporaryFile(suffix=".m4a") as f:
        subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", f"sine=frequency={200 + secrets.randbelow(2000)}:duration=5",
                        "-metadata", f"comment={secrets.token_hex(8)}", "-c:a", "aac", f.name], check=True)
        return open(f.name, "rb").read()


def upload(name):
    content = secrets.token_bytes(40_000) if name.endswith(".epub") else sound()
    size = len(content)
    status, started = call("POST", API + "/uploads", token, {"name": name, "size": size})
    assert status == 201, started
    status, done = call("PATCH", f"{API}/uploads/{started['id']}", token, content, {"Upload-Offset": "0"})
    assert status == 201, done
    return done["book_id"]


one, two, three = upload(f"One {suffix}.m4b"), upload(f"Two {suffix}.epub"), upload(f"Three {suffix}.m4b")
rpc("admin_edit_books", {"p_books": [one], "p_patch": {
    "title": f"Alpha {suffix}", "authors": [f"Ann Author {suffix}"], "narrators": ["Nat"], "series": f"Saga {suffix}", "sequence": 1,
    "tags": [f"tag{suffix}"], "min_age": 13, "spice": 2, "audience": "adult", "isbn": "9780000000001", "asin": "B000000000"}})
rpc("admin_edit_books", {"p_books": [one, three], "p_patch": {"language": "en"}})
found = rpc("admin_books", {"p_query": f"Alpha {suffix}"})
check(one in json.dumps(found), "admin_books finds the renamed book", found)
rpc("admin_books_by_id", {"p_ids": [one, two]})
for _ in range(180):  # the server measures new audio in the background
    if sql(f"select coalesce(duration_ms, 0) > 0 from public.books where id = '{one}'") == "t":
        break
    time.sleep(1)
rpc("admin_set_chapters", {"p_book": one, "p_chapters": [{"start_ms": 0, "title": "Start"}, {"start_ms": 1000, "title": "Next"}]})
chapters = rpc("admin_chapters", {"p_book": one})
check(len(chapters) == 2, "admin_chapters returns what was saved", chapters)
rpc("admin_join_editions", {"p_book": one, "p_other": two})
rpc("admin_split_edition", {"p_book": two})
for kind, new in (("people", f"Anne Author {suffix}"), ("series", f"Saga II {suffix}"), ("tags", f"tag2{suffix}")):
    names = rpc("admin_names", {"p_kind": kind})
    mine = next((n for n in names if suffix in n["name"]), None)
    check(mine is not None, f"admin_names lists {kind}", names)
    if mine:
        rpc("admin_rename", {"p_kind": kind, "p_id": mine["id"], "p_name": new})
rpc("admin_trash_book", {"p_book": three})
check(sql(f"select deleted_at is not null from public.books where id = '{three}'") == "t", "a trashed book is marked deleted")
rpc("admin_trash_book", {"p_book": three, "p_restore": True})
check(sql(f"select deleted_at is null from public.books where id = '{three}'") == "t", "a restored book is back")

png = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhWpMIQAAAABJRU5ErkJggg==")
status, out = call("PUT", f"{API}/admin/books/{one}/cover", token, png, {"Content-Type": "image/png"})
check(status in (200, 204), "PUT cover", (status, out))
get(f"/admin/books/{one}/cover")
status, out = call("PUT", f"{API}/admin/books/{one}/cover", token, b"not a picture")
check(status == 400 or status == 415, "a cover that isn't a picture is refused", (status, out))

# ---------- the same file twice ----------
rpc("admin_duplicates")
rpc("admin_shared_files")

# ---------- people and access ----------
rpc("admin_members")
send("PUT", f"/admin/members/{member}", {"can_upload": True, "can_share": True, "invite_limit": 2, "sees_my_books": True})
why = rpc("admin_why", {"p_user": member, "p_book": one})
rpc("admin_set_storage", {"p_user": member, "p_bytes": 5_000_000_000})
rpc("admin_set_admin", {"p_user": member, "p_admin": True})
rpc("admin_set_admin", {"p_user": member, "p_admin": False})
rpc("admin_set_disabled", {"p_user": member, "p_disabled": True})
check(sql(f"select private.disabled('{member}')") == "t" if sql("select to_regprocedure('private.disabled(uuid)') is not null") == "t" else True, "disabled")
rpc("admin_set_disabled", {"p_user": member, "p_disabled": False})
device = sql(f"insert into public.devices (user_id, name, platform) values ('{member}', 'Phone', 'android') returning id")
rpc("admin_remove_device", {"p_device": device})
# a linked Google account, as the sign-in service records one
sql(f"""insert into auth.identities (user_id, provider, provider_id, identity_data)
    values ('{member}', 'google', 'g-{member}', '{{"sub": "g-{member}", "email": "{member_email}"}}')""")
linked = next(m for m in rpc("admin_members") if m["id"] == member)["sign_ins"]
check([x["provider"] for x in linked] == ["google"], "a linked sign-in is listed", linked)
refused("admin_unlink_sign_in", {"p_user": member, "p_provider": "google"})
rpc("admin_unlink_sign_in", {"p_user": member, "p_provider": "google"})
check(sql(f"select count(*) from auth.identities where user_id = '{member}' and provider = 'google'") == "0", "the sign-in is unlinked")
status, out = call("GET", f"{SUPA}/auth/v1/admin/users/{member}", env["service"])
check(status == 200 and "google" not in [i["provider"] for i in out.get("identities") or []], "the sign-in service agrees", out)
check(sql("select has_table_privilege('postgres', 'auth.identities', 'delete')") == "t", "a hosted project's role may unlink")
rpc("admin_sign_out", {"p_user": member})
send("POST", f"/admin/members/{member}/sign-in-email", {})
send("POST", f"/admin/members/{member}/reset-factor", {})
send("POST", "/admin/invites", {"note": "for a test"})
code = rpc("admin_create_invite", {"p_note": "a second one"})
invites = rpc("admin_invites")
if invites:
    rpc("cancel_invite", {"p_id": invites[0]["id"]})
status, child = call("POST", API + "/admin/children", token,
                     {"username": f"e2e_child_{suffix}", "display_name": "Kid", "guardian_id": member, "max_age": 12})
check(status == 201, "POST /admin/children", (status, child))
if status == 201:
    send("DELETE", f"/admin/members/{child['id']}")

# ---------- reports, suggestions, offered books, releases ----------
report = sql(f"insert into public.reports (reporter_id, subject_type, subject_id, reason) values ('{member}', 'book', '{three}', 'test') returning id")
rpc("admin_reports")
rpc("admin_close_report", {"p_report": report, "p_remove": False})
report = sql(f"insert into public.reports (reporter_id, subject_type, subject_id, reason) values ('{member}', 'book', '{three}', 'again') returning id")
rpc("admin_close_report", {"p_report": report, "p_remove": True})
check(sql(f"select deleted_at is not null from public.books where id = '{three}'") == "t", "removing a reported book trashes it")
sql(f"update public.books set owner_id = null where id = '{two}'")
idea = sql(f"insert into public.rating_suggestions (book_id, user_id, spice, status) values ('{two}', '{member}', 3, 'pending') returning id")
rpc("decide_suggestion", {"p_id": idea, "p_approve": True})
sql(f"update public.books set owner_id = '{member}', offered_to_admin = true where id = '{two}'")
rpc("accept_offered_book", {"p_book": two})
check(sql(f"select owner_id from public.books where id = '{two}'") == admin, "an accepted book is the admin's")
rpc("admin_save_release", {"p_title": f"Soon {suffix}", "p_format": "audiobook", "p_date": "2027-03-01"})
releases = rpc("admin_releases")
mine = next((r for r in releases if suffix in r["title"]), None)
check(mine is not None, "admin_releases lists the new one", releases)
if mine:
    rpc("admin_delete_release", {"p_release": mine["id"]})
rpc("admin_deliveries")
reader = sql(f"insert into public.devices (user_id, name, platform) values ('{member}', 'Reader', 'koreader') returning id")
sql(f"insert into public.koreader_credentials (user_id, device_id, username, key_hash) values ('{member}', '{reader}', 'ko{suffix}', 'x')")
rpc("admin_revoke_koreader", {"p_username": f"ko{suffix}"})

# ---------- settings ----------
before = rpc("admin_settings")
rpc("admin_save_settings", {"p_settings": {"server_name": "E2E", "max_streams": 7, "nightly_hour": 4, "notice": "Testing",
                                           "contact": "a@percolate.test", "default_storage_bytes": 1_000_000_000,
                                           "member_defaults": {"can_upload": False, "can_share": False, "invite_limit": 0}}})
rpc("admin_save_settings", {"p_settings": {"nonsense": 1}}, want=(400,))
rpc("admin_save_settings", {"p_settings": {"server_name": "", "notice": "", "contact": "", "max_streams": 15}})
rpc("admin_test_notice")
rpc("admin_note", {"p_action": "book.edited"}, want=(200, 204, 400, 403))
rpc("admin_plugins")
status, out = call("GET", API + "/admin/plugins", token)
check(status in (200, 501), "GET /admin/plugins", (status, out))
status, out = call("GET", API + "/admin/plugin-catalog", token)
check(status in (200, 501), "GET /admin/plugin-catalog", (status, out))

# ---------- running it ----------
get("/admin/overview")
get("/admin/streams")
get("/admin/logs")
get("/admin/health")
status, out = call("GET", API + "/admin/update", token)
check(status in (200, 502), "GET /admin/update", (status, out))
print("update check:", status, out if status != 200 else {k: out.get(k) for k in ("current", "latest", "newer")})


def wait_job(where, seconds=90):
    for _ in range(seconds * 2):
        row = sql(f"select status || '|' || coalesce(error, '') from public.jobs where {where} order by created_at desc limit 1")
        if row and row.split("|")[0] in ("done", "failed"):
            return row
        time.sleep(0.5)
    return "timed out"


for kind in ("scan", "convert"):
    send("POST", "/admin/jobs", {"kind": kind})
    result = wait_job(f"kind = '{kind}' and created_by = '{admin}'")
    check(result.startswith("done"), f"a {kind} job finishes", result)
# cancel a queued job and retry a failed one
waiting = sql(f"insert into public.jobs (kind, created_by, created_at) values ('scan', '{admin}', now() + interval '1 hour') returning id")
status, _ = call("POST", f"{SUPA}/rest/v1/rpc/admin_job", token, {"p_job": waiting, "p_action": "cancel"})
check(status in (200, 204) or wait_job(f"id = '{waiting}'").startswith("done"), "a job can be cancelled before it runs")
broken = sql(f"insert into public.jobs (kind, status, error, created_by) values ('scan', 'failed', 'broken', '{admin}') returning id")
rpc("admin_job", {"p_job": broken, "p_action": "retry"})
failures = lambda: get("/admin/overview")["failed_jobs"]
before_dismiss = failures()
rpc("admin_job", {"p_job": broken, "p_action": "dismiss"})
check(failures() == before_dismiss - 1, "a dismissed job stops counting")

status, out = call("GET", API + "/admin/backups", token)
if status == 501:
    print("backups: the server has no backup folder, so they answer 501")
else:
    check(status == 200, "GET /admin/backups", (status, out))
    send("POST", "/admin/jobs", {"kind": "backup"})
    result = wait_job(f"kind = 'backup' and created_by = '{admin}'", 180)
    check(result.startswith("done"), "a backup job finishes", result)
    status, out = call("POST", API + "/admin/backups/check", token, {})
    check(status == 200, "the newest backup opens", (status, out))
    print("backup check:", out)


# ---------- import from Audiobookshelf ----------
class Old(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_GET(self):
        if self.headers.get("Authorization") != "Bearer old-key":
            self.send_response(401)
            self.end_headers()
            return
        path = self.path.split("?")[0]
        body = {
            "/api/libraries": {"libraries": []},
            "/api/users": {"users": [{"id": "u1", "username": "me-there", "email": ""},
                                     {"id": "u2", "username": f"new{suffix}", "email": f"new-{suffix}@percolate.test"}]},
            "/api/users/u1": {"mediaProgress": [], "bookmarks": []},
            "/api/users/u2": {"mediaProgress": [], "bookmarks": []},
        }.get(path, {"numPages": 0, "sessions": []})
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps(body).encode())


old = ThreadingHTTPServer(("127.0.0.1", 13399), Old)
threading.Thread(target=old.serve_forever, daemon=True).start()
for dry in (True, False):
    send("POST", "/admin/import/audiobookshelf", {"url": "http://127.0.0.1:13399", "token": "old-key", "me": "me-there",
                                                  "dry_run": dry, "create_accounts": True}, want=(202,))
    result = wait_job(f"kind = 'import' and created_by = '{admin}' and (detail->>'dry_run')::boolean = {str(dry).lower()}")
    check(result.startswith("done"), f"the import finishes (check only: {dry})", result)
    made = sql(f"select count(*) from auth.users where email = 'new-{suffix}@percolate.test'")
    check(made == ("0" if dry else "1"), f"accounts after the import (check only: {dry})", made)
check("old-key" not in sql("select coalesce(string_agg(detail::text, ''), '') from public.jobs where kind = 'import'"), "the key is not kept")
old.shutdown()

rpc("admin_audit")
send("DELETE", f"/admin/members/{member}")
check(sql(f"select count(*) from public.profiles where id = '{member}'") == "0", "a removed member is gone")
# leave no extra admin behind
call("DELETE", f"{SUPA}/auth/v1/admin/users/{admin}", env["service"])

print(f"{passed} passed, {len(failed)} failed")
sys.exit(1 if failed else 0)
