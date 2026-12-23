'use strict';
$('toast').onclick = () => { $('toast').hidden = true; };
async function start() {
  $('main').replaceChildren(brand(), note('Loading…'));
  try { server = await call('/api/v1/server', {}, null); } catch (err) {
    return show('error', brand(), h1('Couldn’t load'), note(err.message), button('Try again', start, 'main'));
  }
  if (token) {
    page = fromAddress();
    renewLater();
    await render();
  } else askEmail();
}
start();
