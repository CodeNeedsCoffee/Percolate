'use strict';
// the code is after the #, so it is never sent to the server or written to a log
document.getElementById('address').textContent = location.origin;
document.getElementById('code').textContent = location.hash.slice(1) || 'missing: ask for a new link';
