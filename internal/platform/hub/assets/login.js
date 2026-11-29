// Chainhound - sign-in page
(function () {
  'use strict';

  var TEXT = {
    en: {
      language: 'Language', title: 'Chainhound - Sign in', sub: 'investigation hub', label: 'Password', submit: 'SIGN IN', wait: 'CHECKING',
      wrong: 'Wrong password.', network: 'The server did not answer.', empty: 'Enter the password.',
      locked: 'Too many attempts. Try again in {0} s.',
      plain: 'This connection is not encrypted: the password can be read on the way. Use an SSH tunnel or HTTPS.'
    },
    ru: {
      language: 'Язык', title: 'Chainhound - Вход', sub: 'центр расследований', label: 'Пароль', submit: 'ВОЙТИ', wait: 'ПРОВЕРКА',
      wrong: 'Неверный пароль.', network: 'Сервер не ответил.', empty: 'Введите пароль.',
      locked: 'Слишком много попыток. Повторите через {0} с.',
      plain: 'Соединение не зашифровано: пароль можно перехватить по дороге. Используйте SSH-туннель или HTTPS.'
    }
  };

  var lang = 'en';
  try { if (localStorage.getItem('ch_lang') === 'ru') lang = 'ru'; } catch (e) {}
  function t(key, arg) {
    var s = TEXT[lang][key] || key;
    return arg === undefined ? s : s.replace('{0}', arg);
  }
  function el(id) { return document.getElementById(id); }

  var form = el('form'), input = el('password'), button = el('submit'), msg = el('msg');
  var busy = false, lockTimer = null, lockLeft = 0;
  var messageKey = '', responseError = '';

  // target - where to go after signing in: a local path only, never another site
  function target() {
    var next = '';
    try { next = new URLSearchParams(location.search).get('next') || ''; } catch (e) {}
    if (!next) next = '/hub';
    if (next.charAt(0) !== '/' || /[\\\x00-\x1f\x7f]/.test(next)) return '/hub';
    try {
      var dest = new URL(next, location.origin);
      if (dest.origin !== location.origin || dest.pathname.indexOf('/login') === 0 || next.startsWith('//')) return '/hub';
      if (!dest.hash && location.hash) dest.hash = location.hash;
      return dest.href;
    } catch (e) { return '/hub'; }
  }

  function paint() {
    document.documentElement.lang = lang;
    document.title = t('title');
    el('sub').textContent = t('sub');
    el('label').textContent = t('label');
    ['en', 'ru'].forEach(function (code) {
      var control = el('lang-' + code);
      control.classList.toggle('on', lang === code);
      control.setAttribute('aria-pressed', String(lang === code));
    });
    document.querySelector('.langs').setAttribute('aria-label', t('language'));
    var host = location.hostname;
    var local = host === 'localhost' || host === '127.0.0.1' || host === '[::1]' || /\.localhost$/.test(host);
    var plain = el('plain');
    plain.hidden = location.protocol === 'https:' || local;
    plain.textContent = t('plain');
    paintState();
  }

  function paintState() {
    button.textContent = busy ? t('wait') : t('submit');
    button.disabled = busy || lockLeft > 0;
    var message = lockLeft > 0 ? t('locked', lockLeft) : (messageKey ? t(messageKey) : responseError);
    msg.textContent = message;
    msg.hidden = !message;
  }

  function lock(seconds) {
    lockLeft = Math.max(1, Math.ceil(seconds));
    clearInterval(lockTimer);
    lockTimer = setInterval(function () {
      lockLeft -= 1;
      if (lockLeft <= 0) {
        clearInterval(lockTimer);
        lockLeft = 0;
      }
      paintState();
    }, 1000);
    paintState();
  }

  function setLang(next) {
    lang = next;
    try { localStorage.setItem('ch_lang', next); } catch (e) {}
    paint();
  }

  function submit(event) {
    event.preventDefault();
    if (busy || lockLeft > 0) return;
    if (!input.value) {
      messageKey = 'empty';
      paintState();
      input.focus();
      return;
    }
    busy = true;
    messageKey = '';
    responseError = '';
    paintState();
    fetch('/api/v1/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Chainhound': '1' },
      body: JSON.stringify({ password: input.value })
    }).then(function (resp) {
      return resp.json().catch(function () { return {}; }).then(function (data) { return { status: resp.status, data: data }; });
    }).then(function (r) {
      busy = false;
      if (r.status === 200) {
        input.value = '';
        location.replace(target());
        return;
      }
      input.select();
      if (r.status === 429) lock(r.data.retry_after || 5);
      else if (r.status === 401) messageKey = 'wrong';
      else responseError = r.data.error || ('HTTP ' + r.status);
      paintState();
    }).catch(function () {
      busy = false;
      messageKey = 'network';
      paintState();
    });
  }

  form.addEventListener('submit', submit);
  el('lang-en').addEventListener('click', function () { setLang('en'); });
  el('lang-ru').addEventListener('click', function () { setLang('ru'); });
  paint();

  // already signed in, or protection switched off meanwhile: nothing to ask
  fetch('/api/v1/session').then(function (r) { return r.ok ? r.json() : null; }).then(function (s) {
    if (s && s.authenticated) location.replace(target());
  }).catch(function () {});
})();
