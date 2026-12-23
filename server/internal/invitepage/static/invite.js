'use strict';

// The code is read here, in the browser. It is never sent, checked or used up by this page.
function show() {
  const code = location.hash.slice(1);
  // the address as members type it, also behind a proxy that serves under a path
  const server = location.origin + location.pathname.replace(/\/invite\/?$/, '');
  const open = document.getElementById('open');

  document.getElementById('server').textContent = server;
  document.getElementById('code').textContent = code;
  open.href = 'steeped://app/percolate?server=' + encodeURIComponent(server) +
    '&invite=' + encodeURIComponent(code);
  open.hidden = !code;
  document.getElementById('intro').hidden = !code;
  document.getElementById('manual').hidden = !code;
  document.getElementById('missing').hidden = !!code;
}

addEventListener('hashchange', show);
show();
