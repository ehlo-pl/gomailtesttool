'use strict';

const $ = id => document.getElementById(id);
const pages = ['send', 'queue', 'actions'];
let key = sessionStorage.getItem('apiKey') || '';
let protocols = [];
let running = null; // AbortController of the action in progress
let queueTimer = 0;

// el creates an element. Text is always set as text, never as HTML: it can
// come from mail servers.
function el(tag, props = {}, ...children) {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...children);
  return node;
}

class KeyError extends Error {}

async function api(path, options = {}) {
  let response;
  try {
    response = await fetch(path, { ...options, headers: { 'X-API-Key': key, 'Content-Type': 'application/json' } });
  } catch (err) {
    if (err.name === 'AbortError') throw err;
    throw new Error('The server cannot be reached.');
  }
  if (response.status === 401) {
    logout('The key was not accepted.');
    throw new KeyError('The key was not accepted.');
  }
  return response;
}

async function readJSON(response) {
  const data = await response.json().catch(() => ({}));
  if (!response.ok) {
    const err = new Error(data.message || `The server answered ${response.status}.`);
    err.status = response.status;
    throw err;
  }
  return data;
}

// ---- Login and pages

function logout(message = '') {
  key = '';
  sessionStorage.removeItem('apiKey');
  if (running) running.abort();
  clearInterval(queueTimer);
  for (const id of [...pages, 'nav', 'logout']) $(id).hidden = true;
  $('login').hidden = false;
  $('login-status').textContent = message;
  $('login-status').className = 'bad';
  $('key').value = '';
  $('key').focus();
}

async function start() {
  const actions = await readJSON(await api('api/actions'));
  const summary = await readJSON(await api('../'));
  sessionStorage.setItem('apiKey', key);
  $('version').textContent = summary.version;
  fillBackends(summary.endpoints);
  fillProtocols(actions);
  $('login').hidden = true;
  $('nav').hidden = $('logout').hidden = false;
  show(pages.includes(location.hash.slice(1)) ? location.hash.slice(1) : 'send');
}

function show(page) {
  for (const id of pages) $(id).hidden = id !== page;
  for (const button of $('nav').children) {
    if (button.dataset.page === page) button.setAttribute('aria-current', 'page');
    else button.removeAttribute('aria-current');
  }
  history.replaceState(null, '', '#' + page);
  clearInterval(queueTimer);
  if (page === 'queue') {
    loadQueue();
    queueTimer = setInterval(loadQueue, 5000);
  }
}

$('login-form').addEventListener('submit', async event => {
  event.preventDefault();
  key = $('key').value.trim();
  $('login-status').textContent = '';
  try {
    await start();
  } catch (err) {
    $('login-status').textContent = err.message;
    $('login-status').className = 'bad';
  }
});
$('logout').addEventListener('click', () => logout());
$('nav').addEventListener('click', event => {
  if (event.target.dataset.page) show(event.target.dataset.page);
});

// ---- Send

const backends = {
  smtp: { label: 'SMTP', fields: ['from', 'bcc', 'priority'] },
  msgraph: { label: 'Microsoft Graph', fields: ['bcc', 'priority', 'bodyHTML'] },
  ews: { label: 'EWS', fields: ['bodyHTML'] },
  gmail: { label: 'Gmail', fields: ['bcc', 'priority', 'bodyHTML'] },
};

function fillBackends(endpoints) {
  const select = $('backend');
  select.replaceChildren();
  let first = '';
  for (const [name, backend] of Object.entries(backends)) {
    const usable = endpoints.some(e => e.path === `/${name}/sendmail` && e.available);
    select.append(el('option', { value: name, textContent: backend.label + (usable ? '' : ' (not configured)'), disabled: !usable }));
    if (usable && !first) first = name;
  }
  select.value = first;
  const note = $('backend-note');
  note.hidden = first !== '';
  note.textContent = 'No mail server is configured. Set its environment variables, such as SMTPHOST, and restart the server.';
  $('send-form').querySelector('button').disabled = first === '';
  showBackendFields();
}

function showBackendFields() {
  const fields = backends[$('backend').value]?.fields || [];
  for (const node of $('send-form').querySelectorAll('[data-field]')) node.hidden = !fields.includes(node.dataset.field);
}
$('backend').addEventListener('change', showBackendFields);

const addresses = text => text.split(/[,;\n]/).map(a => a.trim()).filter(Boolean);

$('send-form').addEventListener('submit', async event => {
  event.preventDefault();
  const name = $('backend').value;
  const status = $('send-status');
  const button = event.target.querySelector('button');
  const message = { to: addresses($('to').value), subject: $('subject').value, body: $('body').value };
  if ($('cc').value.trim()) message.cc = addresses($('cc').value);
  for (const field of backends[name].fields) {
    const value = $(field).value;
    if (value.trim()) message[field] = field === 'bcc' ? addresses(value) : value;
  }
  button.disabled = true;
  status.replaceChildren(el('p', { textContent: 'Sending…' }));
  try {
    const result = await readJSON(await api(`../${name}/sendmail`, { method: 'POST', body: JSON.stringify(message) }));
    if (result.status === 'queued') {
      const link = el('button', { type: 'button', className: 'quiet', textContent: 'Show in queue' });
      link.addEventListener('click', () => { show('queue'); $('queue-id').value = result.id; lookUp(); });
      status.replaceChildren(
        el('p', { textContent: `Not sent yet: the message is in the queue (${result.id}).` }),
        el('p', { className: 'hint', textContent: result.reason || '' }), link);
    } else {
      status.replaceChildren(el('p', { className: 'good', textContent: 'Sent.' }));
    }
  } catch (err) {
    status.replaceChildren(el('p', { className: 'bad', textContent: 'Not sent: ' + err.message }));
  } finally {
    button.disabled = false;
  }
});

// ---- Queue

const time = value => new Date(value).toLocaleString();

async function loadQueue() {
  if (document.hidden) return;
  const note = $('queue-note');
  try {
    const q = await readJSON(await api('../queue'));
    note.hidden = true;
    $('queue-content').hidden = false;
    $('totals').replaceChildren(...[['Waiting', q.queued], ['Sending', q.sending], ['Sent', q.sent], ['Failed', q.failed]]
      .map(([label, value]) => el('div', {}, el('dt', { textContent: label }), el('dd', { textContent: value }))));
    listing($('paused'), 'Paused servers', (q.pausedRoutes || []).map(p => `${p.route}: ${p.reason} (next try: ${time(p.nextTry)})`));
    listing($('failures'), 'Recent failures', (q.recentFailures || []).map(f => `${f.id}: ${f.lastError}`));
  } catch (err) {
    if (err instanceof KeyError) return;
    note.textContent = err.message;
    note.hidden = false;
    if (err.status === 503) $('queue-content').hidden = true;
  }
}

function listing(node, title, items) {
  node.replaceChildren();
  if (items.length) node.append(el('h3', { textContent: title }), el('ul', {}, ...items.map(textContent => el('li', { textContent }))));
}

const messageFields = [['state', 'State'], ['attempts', 'Attempts'], ['messageId', 'Message-ID'],
  ['created', 'Created', time], ['nextAttempt', 'Next attempt', time], ['finished', 'Finished', time], ['response', 'Answer'], ['lastError', 'Last error']];

async function lookUp() {
  const node = $('message');
  try {
    const m = await readJSON(await api('../queue/' + encodeURIComponent($('queue-id').value.trim())));
    const list = el('dl', { className: 'details notice' });
    for (const [field, label, format] of messageFields) {
      if (m[field] !== undefined && m[field] !== '') {
        list.append(el('dt', { textContent: label }), el('dd', { textContent: format ? format(m[field]) : m[field] }));
      }
    }
    node.replaceChildren(list);
  } catch (err) {
    node.replaceChildren(el('p', { className: 'bad', textContent: err.message }));
  }
}
$('lookup-form').addEventListener('submit', event => { event.preventDefault(); lookUp(); });

// ---- Actions

function fillProtocols(data) {
  protocols = data.protocols || [];
  $('actions-note').hidden = data.enabled;
  $('action-form').hidden = !data.enabled;
  if (!data.enabled) return;
  $('protocol').replaceChildren(...protocols.map(p => el('option', { value: p.name, textContent: p.name })));
  fillActions();
}

const currentProtocol = () => protocols.find(p => p.name === $('protocol').value);
const currentAction = () => currentProtocol()?.actions.find(a => a.name === $('action').value);

function fillActions() {
  $('action').replaceChildren(...(currentProtocol()?.actions || []).map(a => el('option', { value: a.name, textContent: a.name })));
  if (currentProtocol()?.actions.some(a => a.name === 'testconnect')) $('action').value = 'testconnect';
  fillFlags();
}

function fillFlags() {
  // What was typed stays when only the action changes.
  const old = {};
  for (const input of $('action-form').querySelectorAll('[data-flag]')) old[input.dataset.scope + input.dataset.flag] = input.value;
  $('flags').replaceChildren();
  $('more-flags').replaceChildren();
  const action = currentAction();
  $('action-help').textContent = action ? action.long || action.short : '';
  for (const flag of action?.flags || []) {
    const id = 'flag-' + flag.name;
    let input;
    const hint = flag.configured ? 'set on the server' : flag.default || '';
    if (flag.type === 'bool') {
      input = el('select', {}, el('option', { value: '', textContent: flag.configured ? 'server setting' : `default (${flag.default === 'true' ? 'yes' : 'no'})` }),
        el('option', { value: 'true', textContent: 'yes' }), el('option', { value: 'false', textContent: 'no' }));
    } else if (flag.type.startsWith('string') && (flag.name.startsWith('body') && !flag.name.includes('-') || flag.type !== 'string')) {
      input = el('textarea', { rows: 3, placeholder: flag.type === 'string' ? hint : 'one per line' });
    } else {
      input = el('input', { type: flag.secret ? 'password' : 'text', placeholder: hint, autocomplete: flag.secret ? 'new-password' : 'off', spellcheck: false });
    }
    input.id = id;
    input.dataset.flag = flag.name;
    input.dataset.list = flag.type === 'stringArray' || flag.type === 'stringSlice' ? '1' : '';
    input.dataset.scope = currentProtocol().name + ' ';
    input.value = old[input.dataset.scope + flag.name] || '';
    input.setAttribute('aria-describedby', id + '-hint');
    const field = el('div', { className: 'field' }, el('label', { htmlFor: id, textContent: flag.name }), input,
      el('p', { className: 'hint', id: id + '-hint', textContent: flag.usage }));
    (flag.common ? $('flags') : $('more-flags')).append(field);
  }
  $('more').hidden = !$('more-flags').hasChildNodes();
}
$('protocol').addEventListener('change', fillActions);
$('action').addEventListener('change', fillFlags);

function values() {
  const flags = {};
  for (const input of $('action-form').querySelectorAll('[data-flag]')) {
    if (input.value.trim() === '') continue;
    flags[input.dataset.flag] = input.dataset.list ? input.value.split('\n').map(v => v.trim()).filter(Boolean) : input.value;
  }
  return flags;
}

function print(text, className = '') {
  const output = $('output');
  const atEnd = output.scrollHeight - output.scrollTop - output.clientHeight < 40;
  output.append(el('span', { className, textContent: text + '\n' }));
  if (atEnd) output.scrollTop = output.scrollHeight;
}

function finished(text, good) {
  $('result-title').textContent = text;
  $('result-title').className = good ? 'good' : 'bad';
}

const exitTexts = { 0: 'Succeeded', 75: 'Queued: the message is not delivered yet' };

$('action-form').addEventListener('submit', async event => {
  event.preventDefault();
  const action = currentAction();
  const name = `${$('protocol').value} ${action.name}`;
  if (action.changes && !confirm(`Run "${name}"? It can send mail or change data in the mailbox.`)) return;
  running = new AbortController();
  $('run').disabled = true;
  $('stop').disabled = false;
  $('output').replaceChildren();
  $('result').hidden = false;
  $('result-title').className = '';
  $('result-title').textContent = `Running ${name}…`;
  $('result').scrollIntoView({ block: 'start' });
  let ended = false;
  try {
    const response = await api('api/run', {
      method: 'POST', signal: running.signal,
      body: JSON.stringify({ protocol: $('protocol').value, action: action.name, flags: values() }),
    });
    if (!response.ok) await readJSON(response);
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let rest = '';
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      const parts = (rest + decoder.decode(value, { stream: true })).split('\n');
      rest = parts.pop();
      for (const part of parts) {
        const e = JSON.parse(part);
        if (e.type === 'output') print(e.text || '', e.stream);
        else if (e.type === 'error') print(e.text, 'bad');
        else {
          ended = true;
          finished(`${name}: ${exitTexts[e.code] || `Failed (exit code ${e.code})`}`, e.code === 0);
        }
      }
    }
    if (!ended) finished(`${name}: The connection to the server was lost`, false);
  } catch (err) {
    if (err.name === 'AbortError') finished(`${name}: Stopped`, false);
    else { print(err.message, 'bad'); finished(`${name}: Failed`, false); }
  } finally {
    running = null;
    $('run').disabled = false;
    $('stop').disabled = true;
  }
});
$('stop').addEventListener('click', () => running?.abort());

if (key) start().catch(err => { if (!(err instanceof KeyError)) logout(err.message); });
else logout();
