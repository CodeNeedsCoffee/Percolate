// Stands in for the parts of a Supabase project that a local setup lacks:
//   :8441  one address for sign-in (/auth/v1) and data (/rest/v1)
//   :2525  takes the sign-in emails; nothing is ever sent on
//   :8442  a page showing those emails, so you can read the code
import http from 'node:http';
import net from 'node:net';

const routes = { '/auth/v1': ['auth', 9999], '/rest/v1': ['rest', 3000] };
const template = '<p>Your Percolate code is <b>{{ .Token }}</b></p>';
const mail = [];

http.createServer((req, res) => {
  if (req.url === '/templates/code.html') return res.end(template);
  const prefix = Object.keys(routes).find(p => req.url.startsWith(p + '/') || req.url.startsWith(p + '?'));
  if (!prefix) return res.writeHead(404).end();
  const [host, port] = routes[prefix];
  // as a real project does: a browser on another port may call these, with its own token
  if (req.method === 'OPTIONS') {
    return res.writeHead(204, {
      'Access-Control-Allow-Origin': '*',
      'Access-Control-Allow-Methods': 'GET, POST, PUT, PATCH, DELETE',
      'Access-Control-Allow-Headers': req.headers['access-control-request-headers'] || 'authorization, apikey, content-type',
    }).end();
  }
  const up = http.request({ host, port, method: req.method, path: req.url.slice(prefix.length), headers: req.headers }, r => {
    res.writeHead(r.statusCode, { ...r.headers, 'access-control-allow-origin': '*' });
    r.pipe(res);
  });
  up.on('error', () => res.writeHead(502).end());
  req.pipe(up);
}).listen(8441);

// just enough SMTP to accept a message
net.createServer(socket => {
  let buffer = '', data = null, to = '';
  socket.write('220 local\r\n');
  socket.on('error', () => {});
  socket.on('data', chunk => {
    buffer += chunk;
    for (let end; (end = buffer.indexOf('\r\n')) >= 0;) {
      const line = buffer.slice(0, end);
      buffer = buffer.slice(end + 2);
      if (data !== null) {
        if (line !== '.') { data.push(line); continue; }
        // undo quoted-printable well enough to find the code
        const body = data.join('\n').replace(/=\n/g, '').replace(/=3D/g, '=');
        const code = body.match(/code is <b>(\d+)<\/b>/);
        mail.unshift({ to, code: code ? code[1] : '?', at: new Date() });
        mail.length = Math.min(mail.length, 20);
        data = null;
        socket.write('250 ok\r\n');
      } else if (/^DATA/i.test(line)) { data = []; socket.write('354 go on\r\n'); }
      else if (/^QUIT/i.test(line)) socket.end('221 bye\r\n');
      else {
        if (/^RCPT TO:/i.test(line)) to = line.slice(8).replace(/[<>\s]/g, '');
        socket.write('250 ok\r\n');
      }
    }
  });
}).listen(2525);

const escape = s => s.replace(/[&<>"]/g, c => '&#' + c.charCodeAt(0) + ';');
http.createServer((req, res) => {
  res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store' });
  res.end('<meta http-equiv="refresh" content="3"><title>Percolate codes</title>'
    + '<body style="font:16px sans-serif;max-width:32em;margin:2em auto"><h1>Sign-in codes</h1>'
    + (mail.map(m => `<p><b style="font-size:2em">${escape(m.code)}</b><br>${escape(m.to)} at ${m.at.toISOString().slice(11, 19)} UTC</p>`).join('')
      || '<p>None yet. Ask for a code in the app or the admin page.</p>'));
}).listen(8442);
