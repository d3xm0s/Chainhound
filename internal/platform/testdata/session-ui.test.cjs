const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const asset = name => fs.readFileSync(path.join(__dirname, '../hub/assets/', name), 'utf8');

async function afterLogin(next) {
  const location = new URL('https://dashboard.example/login');
  location.searchParams.set('next', next);
  let target;
  location.replace = value => { target = new URL(value, location).href; };
  const element = {classList:{toggle() {}}, setAttribute() {}, addEventListener() {}};
  const document = {documentElement:{}, getElementById:() => element, querySelector:() => element};
  const fetch = async () => ({ok:true, json:async () => ({authenticated:true})});
  vm.runInNewContext(asset('login.js'), {location, document, fetch, URL, URLSearchParams});
  await new Promise(resolve => setImmediate(resolve));
  return target;
}

test('sign-in preserves local routes and validates their parsed destination', async () => {
  assert.equal(await afterLogin('/hub#/cases'), 'https://dashboard.example/hub#/cases');
  for (const next of ['/bad\tpath', '/bad\\path', '//other.example/', 'https://other.example/', '/a/../login']) {
    assert.equal(await afterLogin(next), 'https://dashboard.example/hub');
  }
});

test('other app tabs clear investigation storage on explicit sign-out', () => {
  const storage = values => Object.assign({removeItem(key) { delete this[key]; }}, values);
  const localStorage = storage({chainhound_state_v1:'graph', 'chainhound_history_scope/wallet':'scope', ch_alert_seen:'seen', ch_lang:'ru', other:'keep'});
  const sessionStorage = storage({chainhound_history_running_v1:'active'});
  const window = new EventTarget();
  const document = {documentElement:{},addEventListener() {}};
  const pending = {};
  let database, target;
  const indexedDB = {deleteDatabase(name) { database = name; return pending; }};
  const location = {replace(value) { target = value; }};
  vm.runInNewContext(asset('rail.js'), {document, localStorage, sessionStorage, indexedDB, window, Event, location});
  window.dispatchEvent(Object.assign(new Event('storage'), {key:'chainhound_logout_v1', newValue:'logout'}));
  assert.equal(window.ChainhoundRail.signedOut, true);
  assert.equal(localStorage.chainhound_state_v1, undefined);
  assert.equal(localStorage['chainhound_history_scope/wallet'], undefined);
  assert.equal(localStorage.ch_alert_seen, undefined);
  assert.equal(sessionStorage.chainhound_history_running_v1, undefined);
  assert.equal(localStorage.ch_lang, 'ru');
  assert.equal(localStorage.other, 'keep');
  assert.equal(database, 'chainhound-evm-history-v1');
  pending.onsuccess();
  assert.equal(target, '/login');
});
