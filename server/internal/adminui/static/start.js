'use strict';
(async () => {
  server = await call('/api/v1/server', {}, null);
  if (token) await render();
  else askEmail();
})();
