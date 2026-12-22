#!/usr/bin/env python3
"""Signs real accounts up with the local sign-in service and drives the server with their tokens.
Run after scripts/local-supabase.sh up, with the server listening on :8440."""
import base64, hashlib, hmac, json, secrets, struct, subprocess, sys, time, urllib.request, urllib.error

AUTH, API = "http://localhost:9999", "http://localhost:8440/api/v1"
env = dict(l.strip().split("=", 1) for l in open(".env") if "=" in l and not l.startswith("#"))
dbpass = env["DATABASE_URL"].split(":")[2].split("@")[0]

def call(method, url, token=None, body=None, headers=None):
    data = body if isinstance(body, bytes) else json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method, headers=headers or {})
    if token:
        req.add_header("Authorization", "Bearer " + token)
    if data is not None and not isinstance(body, bytes):
        req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req) as res:
            return res.status, res.read(), res.headers
    except urllib.error.HTTPError as e:
        return e.code, e.read(), e.headers

def sql(query):
    return subprocess.run(["podman", "exec", "-e", "PGPASSWORD=" + dbpass, "percolate-localdb", "psql", "-h", "127.0.0.1",
        "-U", "supabase_admin", "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-tAq", "-c", query],
        check=True, capture_output=True, text=True).stdout.strip()

def check(ok, what):
    print(("ok: " if ok else "FAILED: ") + what)
    if not ok:
        sys.exit(1)

def sign_up(label):
    status, raw, _ = call("POST", AUTH + "/signup", body={"email": f"{label}-{secrets.token_hex(4)}@example.test",
                                                          "password": secrets.token_urlsafe(24)})
    check(status == 200, f"{label} signs up with the real service")
    out = json.loads(raw)
    return out["access_token"], out["user"]["id"]

def totp(secret):
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    digest = hmac.new(key, struct.pack(">Q", int(time.time()) // 30), hashlib.sha1).digest()
    at = digest[-1] & 15
    return "%06d" % ((struct.unpack(">I", digest[at:at + 4])[0] & 0x7FFFFFFF) % 1000000)

admin_token, admin = sign_up("admin")
sql(f"insert into public.profiles (id, username, display_name) values ('{admin}', 'admin_{secrets.token_hex(3)}', 'Admin'); "
    f"insert into private.staff values ('{admin}')")
member_token, member = sign_up("member")

status, *_ = call("POST", API + "/uploads", member_token, {"name": "a.m4b", "size": 3})
check(status == 403, "a signed-up account without an invite can do nothing")
code = secrets.token_hex(16)
sql(f"insert into public.invites (code_hash, created_by) values (sha256(convert_to('{code}','utf8')), '{admin}')")
status, raw, _ = call("POST", API + "/invites/redeem", member_token, {"code": code, "username": "m_" + secrets.token_hex(3), "display_name": "Member"})
check(status == 200 and json.loads(raw)["invited_by"] == admin, "the invite lets them in")

sql(f"insert into public.member_permissions values ('{member}', true, false, 0)")
content = secrets.token_bytes(100_000)
status, raw, _ = call("POST", API + "/uploads", member_token, {"name": "Real.m4b", "size": len(content)})
check(status == 201, "upload starts")
upload = json.loads(raw)["id"]
status, raw, _ = call("PATCH", f"{API}/uploads/{upload}", member_token, content, {"Upload-Offset": "0"})
check(status == 201, "upload finishes")
book = json.loads(raw)["book_id"]
status, raw, _ = call("GET", f"{API}/books/{book}/files", member_token)
file = json.loads(raw)["files"][0]["id"]
status, raw, _ = call("POST", f"{API}/files/{file}/link", member_token)
status, raw, _ = call("GET", "http://localhost:8440" + json.loads(raw)["url"])
check(status == 200 and raw == content, "the uploaded file streams back unchanged")
status, *_ = call("GET", f"{API}/books/{book}/files", admin_token)
check(status == 404, "the admin cannot read a member's private book")

# the exact data queries the apps make, through the data API
REST = "http://localhost:3000"
sql("notify pgrst, 'reload schema'"); time.sleep(3)
status, raw, _ = call("GET", REST + "/books?select=id,title,duration_ms,book_people(role,people(name))&deleted_at=is.null&order=title", member_token)
check(status == 200 and [b["title"] for b in json.loads(raw)] == ["Real"], "the library query returns the member's book")
status, raw, _ = call("POST", REST + "/rpc/save_progress", member_token, {"p_book": book, "p_medium": "audio", "p_percent": 25,
                      "p_recorded_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "p_position_ms": 5000})
check(status == 200 and json.loads(raw) is True, "progress saves through the data API")
status, raw, _ = call("GET", f"{REST}/progress?select=book_id,position_ms,percent&medium=eq.audio&user_id=eq.{member}", member_token)
check(status == 200 and json.loads(raw)[0]["position_ms"] == 5000, "and reads back")
status, raw, _ = call("GET", REST + "/books?select=id", None)
check(status in (401, 403) or json.loads(raw) == [], "signed-out callers get nothing")

# two-factor, through the real service
status, raw, _ = call("POST", AUTH + "/factors", member_token, {"factor_type": "totp", "friendly_name": "t"})
check(status == 200, "a second factor can be added")
factor = json.loads(raw)
status, raw, _ = call("POST", f"{AUTH}/factors/{factor['id']}/challenge", member_token)
challenge = json.loads(raw)["id"]
status, raw, _ = call("POST", f"{AUTH}/factors/{factor['id']}/verify", member_token,
                      {"challenge_id": challenge, "code": totp(factor["totp"]["secret"])})
check(status == 200, "and verified")
strong = json.loads(raw)["access_token"]
status, *_ = call("GET", f"{API}/books/{book}/files", member_token)
check(status == 404, "the old one-factor session is now locked out")
status, *_ = call("GET", f"{API}/books/{book}/files", strong)
check(status == 200, "the two-factor session works")
# a lost second factor, recovered with a code
status, raw, _ = call("POST", "http://localhost:9999/admin/users", env["SUPABASE_SERVICE_KEY"], {"email": "x-" + secrets.token_hex(4) + "@example.test"})
check(status == 200, "the service key is accepted by the sign-in service")
code = secrets.token_hex(6)
sql(f"insert into private.recovery_codes (user_id, code_hash) values ('{member}', sha256(convert_to('{code}','utf8')))")
status, *_ = call("POST", API + "/recover", member_token, {"code": "wrong"})
check(status == 403, "a wrong recovery code is refused")
status, raw, _ = call("POST", API + "/recover", member_token, {"code": code})
check(status == 200, "a recovery code removes the lost factor")
status, *_ = call("GET", f"{API}/books/{book}/files", member_token)
check(status == 200, "and one-factor sign-in works again")

# a child with no email, paired by the guardian
def two_factor(token):
    f = json.loads(call("POST", AUTH + "/factors", token, {"factor_type": "totp", "friendly_name": secrets.token_hex(3)})[1])
    c = json.loads(call("POST", f"{AUTH}/factors/{f['id']}/challenge", token)[1])["id"]
    return json.loads(call("POST", f"{AUTH}/factors/{f['id']}/verify", token, {"challenge_id": c, "code": totp(f["totp"]["secret"])})[1])["access_token"]
status, *_ = call("GET", API + "/admin/overview", admin_token)
check(status == 403, "admin screens need two-factor")
boss = two_factor(admin_token)
status, raw, _ = call("GET", API + "/admin/overview", boss)
check(status == 200 and "streams" in json.loads(raw) and "disk" in json.loads(raw), "the admin overview loads")
status, raw, _ = call("POST", API + "/admin/children", boss, {"username": "kid_" + secrets.token_hex(3), "display_name": "Kid", "guardian_id": admin, "max_age": 10})
check(status == 201, "an admin adds a child")
child = json.loads(raw)["id"]
pair = sql(f"set request.jwt.claims = '{{\"sub\":\"{admin}\",\"aal\":\"aal2\"}}'; select public.create_pairing('{child}')").split("\n")[-1]
status, raw, _ = call("POST", API + "/pair", None, {"code": pair})
check(status == 200, "the pairing code is accepted once")
status, raw2, _ = call("POST", AUTH + "/verify", body={"type": "magiclink", "token_hash": json.loads(raw)["token_hash"]})
check(status == 200 and json.loads(raw2)["user"]["id"] == child, "and signs the device in as the child")
status, *_ = call("POST", API + "/pair", None, {"code": pair})
check(status == 403, "a used code is refused")
print("PASS")
