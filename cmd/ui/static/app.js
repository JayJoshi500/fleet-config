'use strict';
// Plain JS, no build step. Hash routing: #/ (sites) and #/device/<id>.

const $ = (sel, el = document) => el.querySelector(sel);
const $$ = (sel, el = document) => [...el.querySelectorAll(sel)];
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const fmtTime = iso => { const d = new Date(iso); return isNaN(d) ? iso : d.toLocaleString(); };

function banner(msg, ok = false) {
  const b = $('#banner');
  if (!msg) { b.hidden = true; return; }
  b.textContent = msg; b.className = ok ? 'ok' : ''; b.hidden = false;
}

async function api(method, path, body, headers = {}) {
  const h = { ...headers };
  let payload;
  if (body !== undefined) { h['Content-Type'] = 'application/json'; payload = JSON.stringify(body); }
  let res;
  try { res = await fetch('/api' + path, { method, headers: h, body: payload }); }
  catch (e) { throw { network: true, message: 'Cannot reach the API (' + e.message + '). Your edits are still on screen.' }; }
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { /* non-JSON error page */ }
  if (!res.ok) throw { status: res.status, data, message: data?.error?.message || `${res.status} ${res.statusText}` };
  return data;
}

// ---------- diff (line based, keys sorted so order never causes noise) ----------
function sortKeys(v) {
  if (Array.isArray(v)) return v.map(sortKeys);
  if (v && typeof v === 'object') return Object.fromEntries(Object.keys(v).sort().map(k => [k, sortKeys(v[k])]));
  return v;
}
const toLines = v => JSON.stringify(sortKeys(v), null, 2).split('\n');
function diffLines(a, b) {
  const n = a.length, m = b.length;
  const dp = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0));
  for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--)
    dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
  const out = []; let i = 0, j = 0;
  while (i < n && j < m) {
    if (a[i] === b[j]) { out.push([' ', a[i]]); i++; j++; }
    else if (dp[i + 1][j] >= dp[i][j + 1]) out.push(['-', a[i++]]);
    else out.push(['+', b[j++]]);
  }
  while (i < n) out.push(['-', a[i++]]);
  while (j < m) out.push(['+', b[j++]]);
  return out;
}
function renderDiff(a, b) {
  const d = diffLines(toLines(a), toLines(b));
  if (!d.some(x => x[0] !== ' ')) return '<p class="muted small">No differences.</p>';
  return '<pre class="diff">' + d.map(([t, l]) =>
    `<span class="${t === '+' ? 'add' : t === '-' ? 'del' : 'ctx'}">${t} ${esc(l)}</span>`).join('') + '</pre>';
}

// ---------- routing ----------
window.addEventListener('hashchange', route);
route();

function route() {
  banner('');
  const m = location.hash.match(/^#\/device\/(\d+)$/);
  (m ? renderDevice(Number(m[1])) : renderHome()).catch(e => {
    banner(e.message || String(e));
    $('#app').innerHTML = '<button id="retry">Retry</button>';
    $('#retry').onclick = route;
  });
}

// ---------- sites & devices ----------
async function renderHome() {
  const [sites, devices] = await Promise.all([api('GET', '/sites'), api('GET', '/devices')]);
  const app = $('#app');
  if (!sites.length) { app.innerHTML = '<p class="muted">No sites yet. Create one via the API (see README).</p>'; return; }
  app.innerHTML = '<h1>Sites</h1>' + sites.map(s => {
    const ds = devices.filter(d => d.site_id === s.id);
    return `<div class="card"><div class="row"><strong>${esc(s.name)}</strong><span class="muted small">${esc(s.timezone)}</span></div>
      ${ds.length ? '<ul class="plain">' + ds.map(d => `<li class="row"><a href="#/device/${d.id}">${esc(d.name)}</a>
        <span class="muted small">${esc(d.type)} · v${d.current_version}</span></li>`).join('') + '</ul>' : '<p class="muted small">No devices.</p>'}</div>`;
  }).join('');
}

// ---------- device page ----------
const KNOWN = ['capture_interval_s', 'light_mode', 'upload_bandwidth_kbps', 'night_mode'];

async function renderDevice(id) {
  const dev = await api('GET', `/devices/${id}`);
  const site = await api('GET', `/sites/${dev.site_id}`);
  const st = { id, dev, baseVersion: dev.current.version, baseConfig: dev.current.config, extra: {}, extraNight: {} };
  const cfg = dev.current.config;
  st.extra = Object.fromEntries(Object.entries(cfg).filter(([k]) => !KNOWN.includes(k))); // preserved on save
  const nm = cfg.night_mode || {};

  $('#app').innerHTML = `
    <p class="small"><a href="#/">← Sites</a> / ${esc(site.name)}</p>
    <h1>${esc(dev.name)} <span class="badge">${esc(dev.type)}</span></h1>
    <p class="muted small" id="meta"></p>
    <div id="conflict"></div>
    <div class="card">
      <h2 style="margin-top:0">Configuration</h2>
      <div id="general-errors"></div>
      <div class="grid">
        <div><label for="f-capture_interval_s">Capture interval (s)</label>
          <input id="f-capture_interval_s" type="number" step="1" value="${esc(cfg.capture_interval_s)}"><div class="err" data-field="capture_interval_s"></div></div>
        <div><label for="f-light_mode">Light mode</label>
          <select id="f-light_mode">${['on', 'off', 'auto'].map(o => `<option ${cfg.light_mode === o ? 'selected' : ''}>${o}</option>`).join('')}
            ${['on', 'off', 'auto'].includes(cfg.light_mode) ? '' : `<option selected>${esc(cfg.light_mode)}</option>`}</select><div class="err" data-field="light_mode"></div></div>
        <div><label for="f-upload_bandwidth_kbps">Upload bandwidth (kbps)</label>
          <input id="f-upload_bandwidth_kbps" type="number" step="1" value="${esc(cfg.upload_bandwidth_kbps)}"><div class="err" data-field="upload_bandwidth_kbps"></div></div>
        <div><label><input id="f-nm_enabled" type="checkbox" ${nm.enabled ? 'checked' : ''}> Night mode enabled</label>
          <div class="err" data-field="night_mode"></div><div class="err" data-field="night_mode.enabled"></div></div>
        <div><label for="f-nm_start">Night mode start (HH:MM)</label>
          <input id="f-nm_start" type="text" value="${esc(nm.start ?? '')}" placeholder="22:00"><div class="err" data-field="night_mode.start"></div></div>
        <div><label for="f-nm_end">Night mode end (HH:MM)</label>
          <input id="f-nm_end" type="text" value="${esc(nm.end ?? '')}" placeholder="05:00"><div class="err" data-field="night_mode.end"></div></div>
      </div>
      <div class="grid">
        <div><label for="author">Your name (author)</label>
          <input id="author" type="text" maxlength="100" value="${esc(localStorage.getItem('author') || '')}"><div class="err" data-field="author"></div></div>
        <div><label for="message">Message (optional)</label>
          <input id="message" type="text" maxlength="500" placeholder="Why this change?"><div class="err" data-field="message"></div></div>
      </div>
      <p><button class="primary" id="save">Save new version</button></p>
    </div>
    <h2>History</h2>
    <div id="history"></div>`;

  const setMeta = () => { $('#meta').textContent = `Current version ${st.baseVersion} · you are editing on top of version ${st.baseVersion}`; };
  setMeta();
  st.setMeta = setMeta;
  $('#save').onclick = () => save(st);
  await loadHistory(st, true);
}

const num = v => (v === '' || v == null) ? null : Number(v);
function readForm(st) {
  const nm = { enabled: $('#f-nm_enabled').checked };
  const s = $('#f-nm_start').value.trim(), e = $('#f-nm_end').value.trim();
  if (s) nm.start = s;
  if (e) nm.end = e;
  return { ...st.extra, capture_interval_s: num($('#f-capture_interval_s').value), light_mode: $('#f-light_mode').value,
    upload_bandwidth_kbps: num($('#f-upload_bandwidth_kbps').value), night_mode: nm };
}
function writeForm(cfg) {
  const nm = cfg.night_mode || {};
  $('#f-capture_interval_s').value = cfg.capture_interval_s ?? '';
  $('#f-light_mode').value = cfg.light_mode;
  $('#f-upload_bandwidth_kbps').value = cfg.upload_bandwidth_kbps ?? '';
  $('#f-nm_enabled').checked = !!nm.enabled;
  $('#f-nm_start').value = nm.start ?? '';
  $('#f-nm_end').value = nm.end ?? '';
}

function clearErrors() {
  $$('.err').forEach(e => e.textContent = '');
  $$('input.invalid, select.invalid').forEach(e => e.classList.remove('invalid'));
  $('#general-errors').innerHTML = '';
}
function showFieldErrors(fields) {
  const general = [];
  for (const f of fields) {
    const slot = $(`.err[data-field="${CSS.escape(f.field)}"]`);
    if (slot) {
      slot.textContent = f.message;
      const input = slot.parentElement.querySelector('input:not([type=checkbox]), select');
      if (input) input.classList.add('invalid');
    } else general.push(f);
  }
  if (general.length) $('#general-errors').innerHTML =
    '<div class="errlist">Please fix:<ul>' + general.map(f => `<li><code>${esc(f.field)}</code>: ${esc(f.message)}</li>`).join('') + '</ul></div>';
}

function needAuthor() {
  const a = $('#author').value.trim();
  if (!a) { $('.err[data-field="author"]').textContent = 'Enter your name so the change is attributed.'; $('#author').focus(); return null; }
  localStorage.setItem('author', a);
  return a;
}

async function save(st) {
  clearErrors(); banner('');
  const author = needAuthor(); if (!author) return;
  const config = readForm(st);
  const btn = $('#save'); btn.disabled = true;
  try {
    const cv = await api('PUT', `/devices/${st.id}/config`,
      { base_version: st.baseVersion, config, message: $('#message').value.trim() }, { 'X-User': author });
    st.baseVersion = cv.version; st.baseConfig = cv.config;
    $('#conflict').innerHTML = ''; $('#message').value = '';
    st.setMeta(); banner(`Saved as version ${cv.version}.`, true);
    await loadHistory(st, true);
  } catch (e) {
    if (e.status === 422 && e.data?.error?.fields) { showFieldErrors(e.data.error.fields); banner('Not saved: some values are invalid. Your edits are kept.'); }
    else if (e.status === 409 && e.data?.error?.code === 'version_conflict') showConflict(st, e.data.current, config);
    else banner('Not saved: ' + e.message);
  } finally { btn.disabled = false; }
}

function showConflict(st, theirs, mine) {
  banner('Not saved: someone else changed this device first. Your edits are still in the form.');
  const box = $('#conflict');
  box.innerHTML = `<div class="card conflict">
    <strong>Conflict.</strong> ${esc(theirs.author)} saved version ${theirs.version} (${esc(fmtTime(theirs.created_at))})
    ${theirs.message ? `— “${esc(theirs.message)}”` : ''} while you were editing version ${st.baseVersion}.
    <h2>What they changed (v${st.baseVersion} → v${theirs.version})</h2>${renderDiff(st.baseConfig, theirs.config)}
    <h2>What saving your edit would do to v${theirs.version}</h2>${renderDiff(theirs.config, mine)}
    <p class="small muted">“Keep my edits” re-bases your form on v${theirs.version}; saving then overwrites any field you also touched,
    so check the second diff first.</p>
    <p><button id="keep" class="primary">Keep my edits, rebase onto v${theirs.version}</button>
       <button id="reload">Discard my edits, load v${theirs.version}</button></p></div>`;
  $('#keep').onclick = () => {
    st.baseVersion = theirs.version; st.baseConfig = theirs.config; st.setMeta();
    box.innerHTML = ''; banner(`Rebased onto v${theirs.version}. Review and save again.`, true);
  };
  $('#reload').onclick = () => {
    st.baseVersion = theirs.version; st.baseConfig = theirs.config;
    st.extra = Object.fromEntries(Object.entries(theirs.config).filter(([k]) => !KNOWN.includes(k)));
    writeForm(theirs.config); clearErrors(); st.setMeta(); box.innerHTML = ''; banner('Loaded the latest version.', true);
    loadHistory(st, true);
  };
  box.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
}

// ---------- history ----------
async function loadHistory(st, reset) {
  const el = $('#history');
  if (reset) { st.next = null; el.innerHTML = ''; }
  const q = '?limit=10' + (st.next ? `&before=${st.next}` : '');
  let page;
  try { page = await api('GET', `/devices/${st.id}/versions${q}`); }
  catch (e) { banner('Could not load history: ' + e.message); return; }
  $('#more')?.remove();
  for (const v of page.items) el.insertAdjacentHTML('beforeend', versionRow(st, v));
  st.next = page.next_before;
  if (st.next) el.insertAdjacentHTML('beforeend', '<p id="more"><button id="morebtn">Load older versions</button></p>');
  $('#morebtn')?.addEventListener('click', () => loadHistory(st, false));
  $$('.diffbtn', el).forEach(b => b.onclick = () => toggleDiff(st, Number(b.dataset.v), b));
  $$('.rollbtn', el).forEach(b => b.onclick = () => rollback(st, Number(b.dataset.v)));
}

function versionRow(st, v) {
  const current = v.version === st.baseVersion && !$('#conflict').innerHTML;
  return `<div class="card" id="ver-${v.version}"><div class="row">
    <div><strong>v${v.version}</strong> ${current ? '<span class="badge cur">current</span>' : ''}
      ${v.rollback_of ? `<span class="badge">rollback to v${v.rollback_of}</span>` : ''}
      <span class="muted small"> ${esc(v.author)} · ${esc(fmtTime(v.created_at))}</span>
      ${v.message ? `<div class="small">${esc(v.message)}</div>` : ''}</div>
    <div><button class="diffbtn" data-v="${v.version}">${v.version === 1 ? 'View' : 'Diff vs v' + (v.version - 1)}</button>
      ${current ? '' : `<button class="rollbtn danger" data-v="${v.version}">Roll back to this</button>`}</div></div>
    <div class="diffbox"></div></div>`;
}

async function toggleDiff(st, v, btn) {
  const box = $(`#ver-${v} .diffbox`);
  if (box.innerHTML) { box.innerHTML = ''; return; }
  try {
    const cur = await api('GET', `/devices/${st.id}/versions/${v}`);
    box.innerHTML = v === 1
      ? `<pre class="diff">${esc(JSON.stringify(sortKeys(cur.config), null, 2))}</pre>`
      : renderDiff((await api('GET', `/devices/${st.id}/versions/${v - 1}`)).config, cur.config);
  } catch (e) { box.innerHTML = `<div class="errlist">Could not load diff: ${esc(e.message)}</div>`; }
}

async function rollback(st, v) {
  banner('');
  const author = needAuthor(); if (!author) { window.scrollTo(0, 0); return; }
  if (!confirm(`Roll back to version ${v}?\n\nThis creates a NEW version with version ${v}'s settings. History is kept.\nUnsaved edits in the form are not affected.`)) return;
  try {
    const cv = await api('POST', `/devices/${st.id}/rollback`, { to_version: v, base_version: st.baseVersion }, { 'X-User': author });
    banner(`Rolled back: version ${cv.version} now has version ${v}'s settings. Reloading…`, true);
    setTimeout(route, 600);
  } catch (e) {
    if (e.status === 409) banner('Not rolled back: the device changed since you opened this page. Reload to see the latest version, then try again.');
    else banner('Rollback failed: ' + e.message);
  }
}
