// Sends the "your server has stopped answering" notice, the one the home server can't send itself.
// Supabase finds the outage (private.check_heartbeat) and calls this. Calling it at any other time
// does nothing: it only sends notices that are waiting, once each, so it needs no sign-in.
//
// Secret: FIREBASE_SERVICE_ACCOUNT, the service account file in base64.
// scripts/setup-server-down.sh deploys this and sets it.

declare const Deno: {
  env: { get(name: string): string | undefined };
  serve(handler: () => Promise<Response>): void;
};

const scope = "https://www.googleapis.com/auth/firebase.messaging";

const encode = (bytes: Uint8Array) =>
  btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
const encodeJSON = (value: unknown) => encode(new TextEncoder().encode(JSON.stringify(value)));

// Google's OAuth "JWT bearer" exchange, as in server/internal/push.
async function accessToken(account: Record<string, string>): Promise<string> {
  const der = Uint8Array.from(atob(account.private_key.replace(/-----[^-]+-----|\s/g, "")), (c) => c.charCodeAt(0));
  const key = await crypto.subtle.importKey("pkcs8", der, { name: "RSASSA-PKCS1-v1_5", hash: "SHA-256" }, false, ["sign"]);
  const now = Math.floor(Date.now() / 1000);
  const unsigned = encodeJSON({ alg: "RS256", typ: "JWT" }) + "." +
    encodeJSON({ iss: account.client_email, scope, aud: account.token_uri, iat: now, exp: now + 3600 });
  const signature = await crypto.subtle.sign("RSASSA-PKCS1-v1_5", key, new TextEncoder().encode(unsigned));
  const res = await fetch(account.token_uri, {
    method: "POST",
    body: new URLSearchParams({
      grant_type: "urn:ietf:params:oauth:grant-type:jwt-bearer",
      assertion: unsigned + "." + encode(new Uint8Array(signature)),
    }),
  });
  if (!res.ok) throw new Error(`Google refused the Firebase sign-in (${res.status})`);
  return (await res.json()).access_token;
}

async function send(): Promise<number> {
  const secret = Deno.env.get("FIREBASE_SERVICE_ACCOUNT");
  if (!secret) return 0; // leave the notices for when it is set
  const account = JSON.parse(atob(secret));
  const serviceKey = Deno.env.get("SUPABASE_SERVICE_ROLE_KEY")!;
  const rest = async (path: string, init: RequestInit = {}) => {
    const res = await fetch(`${Deno.env.get("SUPABASE_URL")}/rest/v1/${path}`, {
      ...init,
      headers: {
        apikey: serviceKey,
        Authorization: `Bearer ${serviceKey}`,
        "Content-Type": "application/json",
        ...init.headers,
      },
    });
    if (!res.ok) throw new Error(`the database refused ${path.split("?")[0]} (${res.status})`);
    return res.status === 204 ? [] : await res.json();
  };

  // taking and marking in one request, so two calls can't send the same notice
  const since = new Date(Date.now() - 24 * 3600 * 1000).toISOString();
  const waiting: { user_id: string }[] = await rest(
    `notifications?event=eq.server.down&pushed_at=is.null&created_at=gt.${since}&select=user_id`,
    { method: "PATCH", headers: { Prefer: "return=representation" }, body: JSON.stringify({ pushed_at: new Date().toISOString() }) },
  );
  if (waiting.length === 0) return 0;

  const users = `in.(${[...new Set(waiting.map((n) => n.user_id))].join(",")})`;
  const chose: { user_id: string }[] = await rest(`preferences?user_id=${users}&notify=cs.{server}&select=user_id`);
  if (chose.length === 0) return 0;
  const phones: { token: string }[] = await rest(
    `push_tokens?user_id=in.(${chose.map((p) => p.user_id).join(",")})&select=token`,
  );

  const access = await accessToken(account);
  let sent = 0;
  for (const { token } of phones) {
    const res = await fetch(`https://fcm.googleapis.com/v1/projects/${encodeURIComponent(account.project_id)}/messages:send`, {
      method: "POST",
      headers: { Authorization: `Bearer ${access}`, "Content-Type": "application/json" },
      body: JSON.stringify({
        message: {
          token,
          notification: { title: "Percolate", body: "Your server has stopped answering" },
          data: { event: "server.down" },
          apns: { payload: { aps: { sound: "default" } } },
        },
      }),
    });
    if (res.ok) sent++;
    else if (res.status === 404) await rest(`push_tokens?token=eq.${encodeURIComponent(token)}`, { method: "DELETE" });
    else console.warn(`a push was refused (${res.status})`);
  }
  return sent;
}

Deno.serve(async () => {
  try {
    return Response.json({ sent: await send() });
  } catch (error) {
    console.error(String(error));
    return Response.json({ error: "couldn't send" }, { status: 500 });
  }
});
