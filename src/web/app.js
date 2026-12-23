/* fnlogs 前端：原生 JS，无构建步骤，单文件 */
'use strict';

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));

const state = {
  view: 'overview',
  range: '24h',
  devices: [],
  cfg: null,
  livePaused: false,
  es: null,
  pollTimer: null,
  lastLiveId: 0,
  liveCount: 0,
  searchOffset: 0,
  searchQS: '',
  overviewTimer: null,
  ingTab: 'openwrt',
  clearAIKey: false,
};

const SEV = ['紧急', '警报', '严重', '错误', '警告', '通知', '信息', '调试'];
const SEV_SHORT = ['emerg', 'alert', 'crit', 'err', 'warn', 'notice', 'info', 'debug'];
const FAC = ['kern', 'user', 'mail', 'daemon', 'auth', 'syslog', 'lpr', 'news', 'uucp', 'cron',
  'authpriv', 'ftp', 'ntp', 'audit', 'alert', 'clock', 'local0', 'local1', 'local2', 'local3',
  'local4', 'local5', 'local6', 'local7'];

const TITLES = {
  overview: ['概览', '一眼看清谁在发日志、发了多少'],
  live: ['实时日志', '新日志通过事件流实时推送'],
  search: ['搜索', '全文索引 + 结构化筛选'],
  devices: ['设备', '自动发现的上报来源'],
  rules: ['告警规则', '命中条件后推送到 IM 或邮件'],
  reports: ['报告', 'AI 分析的日报 / 周报与告警解读'],
  settings: ['设置', '采集通道、保留策略与接入方式'],
};

/* ---------------- 基础工具 ---------------- */

async function api(path, body, method) {
  const opt = { headers: {} };
  if (body !== undefined) {
    opt.method = method || 'POST';
    opt.headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  } else if (method) {
    opt.method = method;
  }
  const res = await fetch('api/' + path, opt);
  const text = await res.text();
  let data = {};
  try { data = text ? JSON.parse(text) : {}; } catch (e) { data = { error: text }; }
  if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
  return data;
}

function toast(msg, bad) {
  const el = document.createElement('div');
  el.className = 'toast' + (bad ? ' bad' : '');
  el.textContent = msg;
  $('#toasts').appendChild(el);
  setTimeout(() => { el.style.opacity = '0'; el.style.transition = 'opacity .3s'; }, 2400);
  setTimeout(() => el.remove(), 2800);
}

const fmtInt = n => (n || 0).toLocaleString('zh-CN');
function fmtSize(mb) {
  if (!mb && mb !== 0) return '—';
  if (mb < 1) return (mb * 1024).toFixed(0) + ' KB';
  if (mb < 1024) return mb.toFixed(mb < 10 ? 1 : 0) + ' MB';
  return (mb / 1024).toFixed(2) + ' GB';
}
const pad = n => String(n).padStart(2, '0');
function fmtTime(ms, withDate) {
  const d = new Date(ms);
  const hms = `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  if (!withDate) return hms;
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${hms}`;
}
function fmtRel(ms) {
  if (!ms) return '—';
  const d = Date.now() - ms;
  if (d < 60000) return Math.max(1, Math.floor(d / 1000)) + ' 秒前';
  if (d < 3600000) return Math.floor(d / 60000) + ' 分钟前';
  if (d < 86400000) return Math.floor(d / 3600000) + ' 小时前';
  return Math.floor(d / 86400000) + ' 天前';
}
function esc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, c =>
    ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}
function sevBadge(v) {
  const i = Math.max(0, Math.min(7, v | 0));
  return `<span class="sev s${i}" title="${SEV[i]}">${SEV_SHORT[i]}</span>`;
}

/* ---------------- 主题 ---------------- */

function applyTheme(t) {
  document.documentElement.dataset.theme = t;
  $('#themeLabel').textContent = t === 'light' ? '浅色' : '深色';
  localStorage.setItem('fnlogs-theme', t);
}
function initTheme() {
  const saved = localStorage.getItem('fnlogs-theme');
  const sysDark = !window.matchMedia || !window.matchMedia('(prefers-color-scheme: light)').matches;
  applyTheme(saved || (sysDark ? 'dark' : 'light'));
}

/* ---------------- 视图切换 ---------------- */

function showView(v) {
  state.view = v;
  $$('#nav button').forEach(b => b.classList.toggle('active', b.dataset.view === v));
  $$('.view').forEach(s => s.classList.toggle('active', s.id === 'view-' + v));
  const [t, sub] = TITLES[v] || ['', ''];
  $('#pageTitle').textContent = t;
  $('#pageSub').textContent = sub;

  clearInterval(state.overviewTimer);
  stopLive();

  if (v === 'overview') loadOverview(true);
  if (v === 'live') startLive();
  if (v === 'search' && !$('#searchList').children.length) doSearch(true);
  if (v === 'devices') loadDevices();
  if (v === 'rules') loadRules();
  if (v === 'reports') loadReports();
  if (v === 'settings') loadConfig();
  if (location.hash !== '#' + v) history.replaceState(null, '', '#' + v);
}

/* ---------------- 概览 ---------------- */

async function loadOverview(first) {
  clearInterval(state.overviewTimer);
  try {
    const o = await api('overview');
    $('#stToday').textContent = fmtInt(o.today);
    $('#stLast24').textContent = fmtInt(o.last24);
    $('#stHosts').textContent = fmtInt(o.hosts);
    $('#stSize').textContent = fmtSize(o.db_size_mb);
    $('#stRetention').textContent = `保留 ${o.retention_days} 天 / 上限 ${fmtSize(o.max_db_mb)}`;
    $('#stTodayTip').textContent = o.total ? `累计 ${fmtInt(o.total)} 条` : '还没有日志';
    $('#stRateTip').textContent = `当前 ${o.rate.toFixed(1)} 条/秒`;
    $('#sideRate').textContent = o.rate.toFixed(o.rate < 10 ? 1 : 0);

    const max = Math.max(1, ...o.buckets.map(b => b.n));
    const bt = o.buckets.map(b => new Date(b.t));
    if (bt.length) {
      const lab = i => `${pad(bt[i].getHours())}:00`;
      $('#chartX').innerHTML = [0, 6, 12, 18, bt.length - 1]
        .map(i => `<span>${i === bt.length - 1 ? '现在' : lab(i)}</span>`).join('');
    }
    $('#chart').innerHTML = o.buckets.map(b => {
      const h = Math.round((b.n / max) * 100);
      const t = new Date(b.t);
      return `<div class="bar" data-empty="${b.n ? 0 : 1}" style="height:${Math.max(2, h)}%"
        title="${pad(t.getHours())}:00 · ${fmtInt(b.n)} 条"></div>`;
    }).join('');

    const sevTotal = Object.values(o.severity).reduce((a, b) => a + b, 0) || 1;
    const sevRows = Object.keys(o.severity)
      .map(Number).sort((a, b) => a - b)
      .map(k => {
        const n = o.severity[k];
        const pct = Math.round(n / sevTotal * 100);
        return `<div class="row" style="grid-template-columns:58px minmax(0,1fr) 76px">
          <div>${sevBadge(k)}</div>
          <div class="bar-mini"><i style="width:${Math.max(2, pct)}%"></i></div>
          <div class="dim mono" style="text-align:right">${fmtInt(n)}</div>
        </div>`;
      }).join('');
    $('#sevBars').innerHTML = sevRows || `<div class="empty">近 24 小时没有日志</div>`;

    $('#topHosts').innerHTML = o.top_hosts.length ? o.top_hosts.map(h => `
      <div class="row" style="grid-template-columns:minmax(0,1fr) 96px">
        <div class="trunc"><b>${esc(h.host || h.ip)}</b> <span class="dim">${esc(h.ip || '')}</span></div>
        <div class="dim mono" style="text-align:right">${fmtInt(h.n)}</div>
      </div>`).join('') : `<div class="empty">还没有设备上报</div>`;

    $('#recent').innerHTML = o.recent && o.recent.length ? o.recent.map(e => `
      <div class="row" style="grid-template-columns:62px 96px minmax(0,1fr)">
        <div>${sevBadge(e.severity)}</div>
        <div class="trunc dim">${esc(e.host || e.ip)}</div>
        <div class="trunc" title="${esc(e.msg)}">${esc(e.msg)}</div>
      </div>`).join('') : `<div class="empty">没有异常记录</div>`;

    if (first) refreshDeviceOptions();
  } catch (e) {
    toast('加载概览失败：' + e.message, true);
  }
  state.overviewTimer = setInterval(() => { if (state.view === 'overview') loadOverview(false); }, 15000);
}

/* ---------------- 单框下拉（显示 + 下拉合一，只能从已有项里选，可多选） ---------------- */

const combos = {};

function initCombo(id, onChange) {
  const wrap = $('#' + id);
  if (!wrap) return null;
  const input = wrap.querySelector('.combo-input');
  const list = wrap.querySelector('.combo-list');
  const multi = wrap.dataset.multi === '1';
  const c = {
    items: [],
    value: '',
    sel: [],
    multi,
    placeholder: wrap.dataset.placeholder || '',
    setItems(items, val) {
      c.items = items || [];
      if (multi) {
        let arr = Array.isArray(val) ? val.slice() : (val ? [val] : []);
        const hasEmpty = c.items.some(x => x.value === '');
        arr = arr.filter(v => c.items.some(x => x.value === v));
        // 空值项（全部/不限制）与其他项互斥
        if (arr.includes('')) arr = [''];
        if (!arr.length && hasEmpty) arr = [''];
        c.sel = arr;
        c.value = arr.length === 1 ? arr[0] : '';
      } else {
        if (val !== undefined) c.value = Array.isArray(val) ? (val[0] || '') : (val || '');
        if (!c.items.some(x => x.value === c.value)) c.value = '';
      }
      c.render();
    },
    setValue(v, silent) {
      if (multi) {
        c.setItems(c.items, v);
      } else {
        v = v || '';
        c.value = c.items.some(x => x.value === v) ? v : '';
        c.render();
      }
      if (!silent && onChange) onChange(c.values());
    },
    values() { return multi ? c.sel.slice() : (c.value ? [c.value] : []); },
    value() { return multi ? (c.sel.length ? c.sel[0] : '') : c.value; },
    label() {
      const vals = c.values();
      return vals.map(v => (c.items.find(x => x.value === v) || {}).label).filter(Boolean).join('、');
    },
    render() {
      const cur = multi ? null : c.items.find(x => x.value === c.value);
      if (multi) {
        const labels = c.sel.map(v => (c.items.find(x => x.value === v) || {}).label).filter(Boolean);
        input.value = labels.join('、');
        input.title = labels.length ? labels.join('、') : c.placeholder;
        wrap.classList.toggle('has-value', labels.length > 0);
      } else {
        input.value = cur ? cur.label : '';
        input.title = cur ? cur.label : c.placeholder;
        wrap.classList.toggle('has-value', !!cur);
      }
      input.placeholder = c.placeholder;
      const isOn = v => multi ? c.sel.includes(v) : v === c.value;
      list.innerHTML = c.items.length ? c.items.map(x => multi
        ? `<div class="combo-opt${isOn(x.value) ? ' on' : ''}${x.value === '' ? ' empty' : ''}" role="option" data-combo-val="${esc(x.value)}"><i class="combo-ck"></i><span>${esc(x.label)}</span></div>`
        : `<div class="combo-opt${isOn(x.value) ? ' on' : ''}${x.value === '' ? ' empty' : ''}" role="option" data-combo-val="${esc(x.value)}">${esc(x.label)}</div>`).join('')
        + (multi ? '<div class="combo-tip">可多选，点空白处收起</div>' : '')
        : '<div class="combo-none">暂无可选设备</div>';
    },
    pick(v) {
      if (!multi) {
        c.setValue(v);
        c.close();
        return;
      }
      if (v === '') {
        c.sel = [''];
      } else {
        c.sel = c.sel.filter(x => x !== '');
        if (c.sel.includes(v)) c.sel = c.sel.filter(x => x !== v);
        else c.sel.push(v);
        if (!c.sel.length && c.items.some(x => x.value === '')) c.sel = [''];
      }
      c.value = c.sel.length === 1 ? c.sel[0] : '';
      c.render();
      if (onChange) onChange(c.values());
    },
    open() {
      if (wrap.classList.contains('open')) return;
      Object.values(combos).forEach(o => { if (o && o !== c) o.close(); });
      wrap.classList.add('open');
    },
    close() { wrap.classList.remove('open'); },
    toggle() { wrap.classList.contains('open') ? c.close() : c.open(); },
  };
  input.readOnly = true;
  input.addEventListener('click', () => c.toggle());
  input.addEventListener('keydown', ev => {
    if (ev.key === 'ArrowDown' || ev.key === ' ' || ev.key === 'Enter') { ev.preventDefault(); c.toggle(); }
    else if (ev.key === 'Escape') c.close();
  });
  wrap.querySelector('.combo-btn').addEventListener('click', ev => {
    ev.preventDefault(); ev.stopPropagation(); c.toggle();
  });
  list.addEventListener('mousedown', ev => {
    ev.preventDefault();
    const it = ev.target.closest('[data-combo-val]');
    if (!it) return;
    c.pick(it.dataset.comboVal);
  });
  document.addEventListener('click', ev => { if (!wrap.contains(ev.target)) c.close(); });
  combos[id] = c;
  return c;
}

/* ---------------- 设备下拉 ---------------- */

async function refreshDeviceOptions() {
  try {
    const d = await api('devices');
    state.devices = d.devices || [];
  } catch (e) { return; }
  // 同名不同 IP 的设备会有多个 key，下拉里把 IP 也带上，避免看起来重复
  const hostCount = {};
  state.devices.forEach(x => { hostCount[x.host] = (hostCount[x.host] || 0) + 1; });
  const label = x => {
    const base = x.alias ? `${x.alias} (${x.host || x.ip})` : (x.host || x.ip);
    if (hostCount[x.host] > 1 && x.ip) return `${base} · ${x.ip}`;
    return base;
  };
  const all = state.devices.map(x => ({ value: x.key || x.host, label: label(x) }));
  const opts = ['<option value="">全部设备</option>'].concat(
    all.map(x => `<option value="${esc(x.value)}">${esc(x.label)}</option>`)
  ).join('');
  const s1 = $('#liveHost'), s2 = $('#sHost'), v1 = s1.value, v2 = s2.value;
  s1.innerHTML = opts; s2.innerHTML = opts;
  s1.value = v1; s2.value = v2;
  // 报告页「设备 AI 报告」单框：只列设备，可多选，选中值保持
  if (combos.repDevice) combos.repDevice.setItems(all, combos.repDevice.values());
  // 设置页「仅分析哪些设备」单框：第一项为全部设备，可多选
  if (combos.repScope) combos.repScope.setItems([{ value: '', label: '全部设备（不限制）' }].concat(all), combos.repScope.values());
  updateRepDeviceBtn();
}

function updateRepDeviceBtn() {
  const btn = $('#repDeviceBtn');
  if (!btn) return;
  const n = combos.repDevice ? combos.repDevice.values().length : 0;
  btn.textContent = n > 1 ? `设备 AI 报告（${n} 台）` : '设备 AI 报告';
}

/* ---------------- 实时 ---------------- */

function liveQS() {
  const p = new URLSearchParams();
  const host = $('#liveHost').value;
  const sev = $('#liveSev').value;
  const q = $('#liveQ').value.trim();
  if (host) p.set('dev', host);
  if (sev) p.set('sev', sev === '6' ? '0,1,2,3,4,5,6' : sev === '4' ? '0,1,2,3,4' : '0,1,2,3');
  if (q) p.set('q', q);
  return p.toString();
}

async function startLive() {
  stopLive();
  const list = $('#liveList');
  list.innerHTML = '';
  state.liveCount = 0;
  const qs = liveQS();

  // 先铺一层最近的日志，避免白屏
  try {
    const r = await api('logs?range=1h&limit=80&' + qs);
    const rows = (r.logs || []).slice().reverse();
    rows.forEach(e => appendLive(e, true));
    list.scrollTop = list.scrollHeight;
  } catch (e) { /* 忽略 */ }

  connectSSE(qs);
}

function connectSSE(qs) {
  const es = new EventSource('api/tail?' + qs);
  state.es = es;
  let got = false;
  es.onmessage = ev => {
    got = true;
    try { appendLive(JSON.parse(ev.data)); } catch (e) { /* ignore */ }
  };
  es.onerror = () => {
    es.close();
    if (state.es === es) state.es = null;
    if (!got) startPolling(qs);
  };
}

function startPolling(qs) {
  stopPolling();
  state.pollTimer = setInterval(async () => {
    try {
      const r = await api('logs/since?id=' + state.lastLiveId + '&limit=200&' + qs);
      (r.logs || []).forEach(e => appendLive(e));
    } catch (e) { /* ignore */ }
  }, 2500);
}

function stopPolling() {
  clearInterval(state.pollTimer);
  state.pollTimer = null;
}

function stopLive() {
  if (state.es) { state.es.close(); state.es = null; }
  stopPolling();
}

function appendLive(e, silent) {
  if (!e || state.livePaused) return;
  if (e.id && e.id <= state.lastLiveId && !silent) return;
  if (e.id) state.lastLiveId = Math.max(state.lastLiveId, e.id);
  const list = $('#liveList');
  const div = document.createElement('div');
  const date = new Date(e.ts);
  const today = new Date().toDateString() === date.toDateString();
  div.className = `live-item s${e.severity}`;
  div.innerHTML = `<div class="t">${today ? fmtTime(e.ts) : fmtTime(e.ts, true)}</div>
    <div class="h" title="${esc(e.ip)}">${esc(e.host || e.ip)}</div>
    <div>${sevBadge(e.severity)}</div>
    <div class="m">${esc(e.msg)}</div>`;
  list.appendChild(div);
  state.liveCount++;
  while (list.children.length > 600) list.removeChild(list.firstChild);
  if ($('#followChk').checked) list.scrollTop = list.scrollHeight;
}

/* ---------------- 搜索 ---------------- */

function searchQS() {
  const p = new URLSearchParams();
  if (state.range && state.range !== 'all') p.set('range', state.range);
  const host = $('#sHost').value;
  const sev = $('#sSev').value;
  const q = $('#sQ').value.trim();
  if (host) p.set('dev', host);
  if (sev) p.set('sev', sev);
  if (q) p.set('q', q);
  if ($('#sRegex').checked) p.set('regex', '1');
  return p.toString();
}

function highlight(msg, q) {
  let out = esc(msg);
  if (!q) return out;
  const terms = q.split(/\s+/).filter(t => t && !/[|()[\].*+?^$]/.test(t)).slice(0, 6);
  terms.sort((a, b) => b.length - a.length);
  for (const t of terms) {
    const re = new RegExp('(' + esc(t).replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + ')', 'gi');
    out = out.replace(re, '<mark>$1</mark>');
  }
  return out;
}

async function doSearch(reset) {
  if (reset) {
    state.searchOffset = 0;
    state.searchQS = searchQS();
    $('#searchList').innerHTML = '<div class="empty">正在检索…</div>';
  }
  const qs = state.searchQS + '&limit=100&offset=' + state.searchOffset;
  try {
    const r = await api('logs?' + qs);
    const list = $('#searchList');
    if (reset) list.innerHTML = '';
    if (!r.logs || !r.logs.length) {
      if (reset) list.innerHTML = `<div class="empty"><b>没有匹配的日志</b>换个关键词或放宽时间范围试试</div>`;
      $('#sMore').style.display = 'none';
      return;
    }
    const q = $('#sQ').value.trim();
    const frag = document.createDocumentFragment();
    for (const e of r.logs) {
      const row = document.createElement('div');
      row.className = 'logline';
      row.innerHTML = `<div class="time">${fmtTime(e.ts, true)}</div>
        <div class="host" title="${esc(e.ip)}">${esc(e.host || e.ip)}</div>
        <div>${sevBadge(e.severity)}</div>
        <div class="msg">${highlight(e.msg, q)}</div>`;
      row.addEventListener('click', () => {
        const old = row.querySelector('.raw');
        if (old) { old.remove(); row.classList.remove('open'); return; }
        const raw = document.createElement('div');
        raw.className = 'raw';
        raw.textContent = `时间：${new Date(e.ts).toLocaleString('zh-CN')}\n主机：${e.host || '—'}    IP：${e.ip || '—'}\n程序：${e.app || '—'}\n级别：${SEV[e.severity] || e.severity}    设施：${FAC[e.facility] || e.facility}    通道：${e.proto || '—'}\n\n${e.msg}${e.raw ? '\n\n原始报文：\n' + e.raw : ''}`;
        row.appendChild(raw);
        row.classList.add('open');
      });
      frag.appendChild(row);
    }
    list.appendChild(frag);
    state.searchOffset += r.logs.length;
    $('#sMore').style.display = r.has_more ? '' : 'none';
  } catch (e) {
    toast('搜索失败：' + e.message, true);
    if (reset) $('#searchList').innerHTML = `<div class="empty">${esc(e.message)}</div>`;
  }
}

/* ---------------- 设备 ---------------- */

async function loadDevices() {
  try {
    const d = await api('devices');
    state.devices = d.devices || [];
    const body = $('#devBody');
    if (!state.devices.length) {
      body.innerHTML = `<tr><td colspan="6"><div class="empty"><b>还没有设备</b>按「设置 → 设备接入」把设备指向这台 NAS 即可</div></td></tr>`;
      return;
    }
    body.innerHTML = state.devices.map(x => `
      <tr>
        <td><b>${esc(x.alias || x.host)}</b>${x.alias ? ` <span class="dim">${esc(x.host)}</span>` : ''}${x.muted ? ' <span class="dim">· 已静音</span>' : ''}</td>
        <td class="mono" data-label="IP">${esc(x.ip || '—')}</td>
        <td class="mono" data-label="累计条数">${fmtInt(x.n)}</td>
        <td class="mono" data-label="首次出现">${x.first_ts ? fmtTime(x.first_ts, true) : '—'}</td>
        <td class="mono" data-label="最近上报">${x.last_ts ? fmtRel(x.last_ts) : '—'}</td>
        <td style="white-space:nowrap">
          <button class="btn ghost sm" data-act="alias" data-key="${esc(x.key || x.host)}">别名</button>
          <button class="btn ghost sm" data-act="logs" data-key="${esc(x.key || x.host)}">查看</button>
          <button class="btn ghost sm" data-act="download" data-key="${esc(x.key || x.host)}">下载</button>
          <button class="btn ghost sm" data-act="mute" data-key="${esc(x.key || x.host)}" data-muted="${x.muted ? 1 : 0}">${x.muted ? '取消静音' : '静音'}</button>
          <button class="btn danger sm" data-act="del" data-key="${esc(x.key || x.host)}">删除</button>
        </td>
      </tr>`).join('');

    body.onclick = async ev => {
      const btn = ev.target.closest('button[data-act]');
      if (!btn) return;
      const key = btn.dataset.key;
      const dev = state.devices.find(d => (d.key || d.host) === key);
      if (!dev) return;
      if (btn.dataset.act === 'logs') {
        showView('search');
        $('#sHost').value = dev.key || dev.host;
        $('#sQ').value = '';
        $('#rangeSeg').querySelectorAll('button').forEach(b => b.classList.toggle('on', b.dataset.range === '24h'));
        state.range = '24h';
        doSearch(true);
      } else if (btn.dataset.act === 'download') {
        openDownload({
          title: '下载日志',
          sub: (dev.alias || dev.host) + (dev.ip ? ' · ' + dev.ip : ''),
          devKey: dev.key || dev.host,
          splitDefault: false,
        });
      } else if (btn.dataset.act === 'alias') {
        const r = await uiDialog({
          title: '设备信息',
          sub: `${dev.host}${dev.ip ? ' · ' + dev.ip : ''}`,
          fields: [
            { id: 'alias', label: '别名（留空则显示主机名）', value: dev.alias || '', placeholder: '例如：路由器 / 车库摄像头' },
            { id: 'note', label: '备注', value: dev.note || '', placeholder: '可选' },
          ],
          okText: '保存',
        });
        if (!r) return;
        try {
          await api('devices', { key: dev.key, alias: r.alias.trim(), note: r.note.trim(), muted: dev.muted });
          toast('已保存');
          loadDevices();
          refreshDeviceOptions();
        } catch (e) { toast('保存失败：' + e.message, true); }
      } else if (btn.dataset.act === 'mute') {
        await api('devices', { key: dev.key, alias: dev.alias || '', note: dev.note || '', muted: !dev.muted });
        loadDevices();
        refreshDeviceOptions();
      } else if (btn.dataset.act === 'del') {
        const ok = await uiConfirm(`删除设备「${dev.alias || dev.host}」${dev.ip ? '（' + dev.ip + '）' : ''}及其 ${fmtInt(dev.n)} 条日志？\n此操作不可恢复。`, '删除');
        if (!ok) return;
        try {
          const r = await api('devices?key=' + encodeURIComponent(dev.key), undefined, 'DELETE');
          toast(`已删除「${dev.alias || dev.host}」，清理 ${fmtInt(r.deleted)} 条日志`);
          loadDevices();
          refreshDeviceOptions();
        } catch (e) { toast('删除失败：' + e.message, true); }
      }
    };
  } catch (e) { toast('加载设备失败：' + e.message, true); }
}

/* ---------------- 规则 ---------------- */

async function loadRules() {
  try {
    const r = await api('rules');
    const rules = r.rules || [];
    if (!rules.length) {
      $('#ruleList').innerHTML = `<div class="card"><div class="empty"><b>还没有告警规则</b>例如：某台设备 5 分钟内出现 3 条错误就推送</div></div>`;
    } else {
      $('#ruleList').innerHTML = rules.map(x => `
        <div class="card">
          <div class="card-h">
            <h3>${esc(x.name)}</h3>
            <span class="pill ${x.enabled ? '' : 'warn'}" style="margin-left:auto"><i class="dot"></i>${x.enabled ? '启用' : '停用'}</span>
          </div>
          <div class="hint-tip" style="margin-bottom:10px">
            设备 <code>${esc(x.host || '全部')}</code> · 级别 ≤ <code>${SEV[x.sev_max] || x.sev_max}</code>
            ${x.keyword ? ` · 关键词 <code>${esc(x.keyword)}</code>` : ' · 关键词留空（全部推送）'}
            ${x.exclude ? ` · 排除 <code>${esc(x.exclude)}</code>` : ''}<br>
            命中关键词即推送 · 合并 ${x.merge_sec || 60} 秒 · 冷却 ${Math.round((x.cooldown || 300) / 60)} 分钟 · 通道 ${esc(RULE_CH_LABEL[x.channel] || x.channel)}
            ${x.last_fire ? `<br>上次触发 ${fmtRel(x.last_fire)}（命中 ${x.last_count} 条）` : ''}
          </div>
          <div style="display:flex;gap:8px">
            <button class="btn ghost sm" data-act="edit" data-id="${x.id}">编辑</button>
            <button class="btn ghost sm" data-act="test" data-id="${x.id}">测试通知</button>
            <button class="btn danger sm" data-act="del" data-id="${x.id}" style="margin-left:auto">删除</button>
          </div>
        </div>`).join('');
    }
    $('#ruleList').onclick = async ev => {
      const btn = ev.target.closest('button[data-act]');
      if (!btn) return;
      const rule = rules.find(r => String(r.id) === btn.dataset.id);
      if (btn.dataset.act === 'del') {
        if (!(await uiConfirm('删除规则「' + rule.name + '」？', '删除'))) return;
        await api('rules?id=' + rule.id, undefined, 'DELETE');
        loadRules();
      } else if (btn.dataset.act === 'edit') {
        openRuleModal(rule);
      } else if (btn.dataset.act === 'test') {
        btn.disabled = true;
        try {
          const res = await api('rules/test', rule);
          toast(res.ok ? `已发送测试通知（命中 ${res.count} 条）` : '通知失败：' + res.error, !res.ok);
        } catch (e) { toast('测试失败：' + e.message, true); }
        btn.disabled = false;
      }
    };
  } catch (e) { toast('加载规则失败：' + e.message, true); }
}

const RULE_CHANNELS = [
  ['webhook', '通用 Webhook'],
  ['wecom', '企业微信机器人'],
  ['dingtalk', '钉钉机器人'],
  ['feishu', '飞书机器人'],
  ['pushplus', 'PushPlus'],
  ['bark', 'Bark'],
  ['email', '邮件（SMTP）'],
];
const RULE_CH_LABEL = Object.fromEntries(RULE_CHANNELS);
const RULE_TARGET_HINTS = {
  webhook: { ph: 'https://example.com/hook', tip: '向该地址 POST JSON：含 title / text / fields（结构化字段）。' },
  wecom: { ph: 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...', tip: '企业微信群机器人 Webhook 地址。' },
  dingtalk: { ph: 'https://oapi.dingtalk.com/robot/send?access_token=...', tip: '钉钉群机器人 Webhook 地址。' },
  feishu: { ph: 'https://open.feishu.cn/open-apis/bot/v2/hook/...', tip: '飞书群机器人 Webhook 地址。' },
  pushplus: { ph: 'PushPlus token（或 token|群组编码）', tip: '填 PushPlus token；可选 |群组编码。也可填 JSON：{"token":"...","template":"html"}（默认纯文本，标题单独传不重复）。' },
  bark: { ph: 'https://api.day.app/你的key', tip: '填 Bark 推送地址或仅填设备 key；标题与正文分开传，正文不重复标题。' },
  email: { ph: 'admin@example.com', tip: '发件服务器用下方「访问与通知」里的 SMTP 配置。' },
};
function syncRuleTargetHint() {
  const ch = $('#rmCh'), inp = $('#rmTarget'), hint = $('#rmTargetHint');
  if (!ch || !inp || !hint) return;
  const h = RULE_TARGET_HINTS[ch.value] || { ph: '', tip: '' };
  inp.placeholder = h.ph;
  hint.textContent = h.tip;
}

function openRuleModal(rule) {
  const r = rule || { name: '', enabled: true, host: '', sev_max: 7, keyword: '', exclude: '', merge_sec: 60, cooldown: 300, channel: 'webhook', target: '' };
  const hostOpts = ['<option value="">全部设备</option>']
    .concat(state.devices.map(d => `<option value="${esc(d.host)}">${esc(d.alias || d.host)}</option>`)).join('');
  $('#modal').innerHTML = `
    <h3>${rule ? '编辑规则' : '新建告警规则'}</h3>
    <div class="sub">设备字段支持通配符，例如 <code>router-*</code></div>
    <div class="form-rows">
      <label class="fld"><span>规则名称</span><input type="text" id="rmName" value="${esc(r.name)}" placeholder="例如：核心路由大量错误"></label>
      <div class="row2">
        <label class="fld"><span>设备（可留空）</span>
          <input type="text" id="rmHost" list="rmHostList" value="${esc(r.host)}" placeholder="全部设备或 router-*">
          <datalist id="rmHostList">${hostOpts}</datalist>
        </label>
        <label class="fld"><span>级别不高于（过滤用，通知里不显示级别）</span>
          <select id="rmSev">${SEV.map((n, i) => `<option value="${i}" ${i === r.sev_max ? 'selected' : ''}>${i === 7 ? '全部级别（不限）' : n + ' 及更严重'}</option>`).join('')}</select>
        </label>
      </div>
      <label class="fld"><span>关键词（空格分隔 = 且，一条日志需同时包含所有词；留空 = 不过滤，可用于推送全部日志）</span>
        <input type="text" id="rmKw" value="${esc(r.keyword)}" placeholder="例如：ssh 失败">
      </label>
      <label class="fld"><span>排除词（空格分隔，含任意一个词就不推送）</span>
        <input type="text" id="rmEx" value="${esc(r.exclude || '')}" placeholder="例如：普通登录规则填 ssh，即可排除 SSH 登录">
      </label>
      <div class="row2">
        <label class="fld"><span>合并窗口（秒，默认 60；窗口内相同命中合并成一条）</span><input type="number" id="rmMerge" value="${r.merge_sec || 60}" min="1" max="3600"></label>
        <label class="fld"><span>重复提醒冷却（分钟，默认 5）</span><input type="number" id="rmCool" value="${Math.max(1, Math.round((r.cooldown || 300) / 60))}" min="1"></label>
      </div>
      <div class="row2">
        <label class="fld"><span>通知通道</span>
          <select id="rmCh">
            ${RULE_CHANNELS.map(([v, n]) => `<option value="${v}" ${v === r.channel ? 'selected' : ''}>${n}</option>`).join('')}
          </select>
        </label>
        <label class="fld"><span>通知目标（随通道变化）</span>
          <input type="text" id="rmTarget" value="${esc(r.target)}" placeholder="">
          <span class="hint-tip" id="rmTargetHint"></span>
        </label>
      </div>
      <label class="check"><input type="checkbox" id="rmOn" ${r.enabled ? 'checked' : ''}>启用这条规则</label>
    </div>
    <div class="actions">
      <button class="btn ghost" id="rmCancel">取消</button>
      <button class="btn" id="rmSave">保存</button>
    </div>`;
  $('#mask').classList.add('show');
  $('#rmCh').onchange = syncRuleTargetHint;
  syncRuleTargetHint();
  $('#rmCancel').onclick = closeModal;
  $('#rmSave').onclick = async () => {
    const payload = {
      id: r.id || 0,
      name: $('#rmName').value.trim() || '未命名规则',
      enabled: $('#rmOn').checked,
      host: $('#rmHost').value.trim(),
      sev_max: Number($('#rmSev').value),
      keyword: $('#rmKw').value.trim(),
      exclude: $('#rmEx').value.trim(),
      merge_sec: Number($('#rmMerge').value) || 60,
      cooldown: (Number($('#rmCool').value) || 5) * 60,
      channel: $('#rmCh').value,
      target: $('#rmTarget').value.trim(),
    };
    try {
      await api('rules', payload);
      closeModal();
      loadRules();
      toast('规则已保存');
    } catch (e) { toast('保存失败：' + e.message, true); }
  };
}

function closeModal() { $('#mask').classList.remove('show'); $('#modal').classList.remove('wide'); }

/* ---------------- 告警列表（含 AI 建议） ---------------- */

async function loadAlerts() {
  const card = $('#alertCard');
  card.style.display = '';
  try {
    const r = await api('alerts?limit=80');
    const list = r.alerts || [];
    $('#alertList').innerHTML = list.length ? list.map(a => `
      <div class="alert-row">
        <div class="mono dim a-time">${fmtTime(a.ts, true)}</div>
        <div class="trunc a-name"><b>${esc(a.name)}</b></div>
        <div class="trunc a-msg" title="${esc(a.message)}">${a.ok ? '' : '⚠ '}${esc(a.message)}</div>
        <div class="alert-acts"><button class="btn ghost sm" data-alert-ai="${a.id}">${a.advice ? '查看建议' : 'AI 分析'}</button></div>
        ${a.advice ? `<div class="advice md" style="display:none">${mdToHtml(a.advice)}</div>` : ''}
      </div>`).join('') : `<div class="empty">还没有触发过告警</div>`;
  } catch (e) { toast('加载告警失败：' + e.message, true); }
}

async function analyzeAlert(btn) {
  if ($('#cfAIEnable') && !$('#cfAIEnable').checked) { toast('AI 总开关已关闭，请到设置里开启', true); return; }
  const row = btn.closest('.alert-row');
  const box = row.querySelector('.advice');
  if (box) {
    const show = box.style.display === 'none';
    box.style.display = show ? '' : 'none';
    btn.textContent = show ? '收起建议' : '查看建议';
    return;
  }
  btn.disabled = true;
  btn.textContent = '分析中…';
  try {
    const r = await api('ai/analyze', { alert_id: Number(btn.dataset.alertAi) });
    const d = document.createElement('div');
    d.className = 'advice md';
    d.innerHTML = mdToHtml(r.advice || '');
    row.appendChild(d);
    btn.disabled = false;
    btn.textContent = '收起建议';
  } catch (e) {
    btn.disabled = false;
    btn.textContent = 'AI 分析';
    toast('分析失败：' + e.message, true);
  }
}

async function analyzeRecentAlerts() {
  if ($('#cfAIEnable') && !$('#cfAIEnable').checked) { toast('AI 总开关已关闭，请到设置里开启', true); return; }
  const btns = [$('#repAlerts'), $('#alertsAIAnalyze')].filter(Boolean);
  btns.forEach(b => b.disabled = true);
  toast('AI 正在分析最近告警，请稍候…');
  try {
    const r = await api('ai/analyze', { limit: 15 });
    if (r.warning) toast('AI 调用失败：' + r.warning, true);
    else toast('分析完成，已保存到报告');
    if (state.view === 'reports') loadReports();
    if (r.report && r.report.id) openReport(r.report.id);
  } catch (e) { toast('分析失败：' + e.message, true); }
  finally { btns.forEach(b => b.disabled = false); }
}

/* ---------------- 报告 ---------------- */

const KIND_LABEL = { daily: '日报', weekly: '周报', alert: '告警分析', device: '设备报告', manual: '报告' };
const repKind = kind => KIND_LABEL[kind] || kind || '报告';

/* 极简 Markdown 渲染（标题/列表/表格/代码/粗体/行内代码），先转义再拼，避免注入 */
function mdToHtml(src) {
  const esc0 = x => String(x).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  const inline = x => x
    .replace(/`([^`]+)`/g, '<code>$1</code>')
    .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
    .replace(/\[([^\]]+)\]\((https?:[^)\s]+)\)/g, '<a href="$2" target="_blank" rel="noopener">$1</a>');
  const lines = esc0(src || '').split('\n');
  let html = '', list = null, code = false, table = false;
  const closeList = () => { if (list) { html += `</${list}>`; list = null; } };
  const closeTable = () => { if (table) { html += '</tbody></table>'; table = false; } };
  for (const line of lines) {
    if (/^```/.test(line.trim())) {
      if (!code) { closeList(); closeTable(); html += '<pre><code>'; code = true; }
      else { html += '</code></pre>'; code = false; }
      continue;
    }
    if (code) { html += line + '\n'; continue; }
    const h = line.match(/^(#{1,4})\s+(.*)$/);
    if (h) {
      closeList(); closeTable();
      const lv = Math.min(h[1].length + 1, 5);
      html += `<h${lv}>${inline(h[2])}</h${lv}>`;
      continue;
    }
    if (/^\s*\|.*\|\s*$/.test(line)) {
      if (/^[\s|:\-]+$/.test(line)) continue;
      const cells = line.trim().replace(/^\||\|$/g, '').split('|').map(c => inline(c.trim()));
      if (!table) {
        closeList();
        table = true;
        html += '<table><thead><tr>' + cells.map(c => `<th>${c}</th>`).join('') + '</tr></thead><tbody>';
      } else {
        html += '<tr>' + cells.map(c => `<td>${c}</td>`).join('') + '</tr>';
      }
      continue;
    }
    closeTable();
    const ul = line.match(/^\s*[-*]\s+(.*)$/);
    const ol = line.match(/^\s*\d+[.)]\s+(.*)$/);
    if (ul || ol) {
      const kind = ul ? 'ul' : 'ol';
      if (list !== kind) { closeList(); html += `<${kind}>`; list = kind; }
      html += `<li>${inline((ul || ol)[1])}</li>`;
      continue;
    }
    closeList();
    if (/^\s*>\s?/.test(line)) { html += `<blockquote>${inline(line.replace(/^\s*>\s?/, ''))}</blockquote>`; continue; }
    if (/^\s*(-{3,}|\*{3,})\s*$/.test(line)) { html += '<hr>'; continue; }
    if (!line.trim()) continue;
    html += `<p>${inline(line)}</p>`;
  }
  closeList(); closeTable();
  if (code) html += '</code></pre>';
  return html;
}

async function loadAIUsage() {
  try {
    const r = await api('ai/usage');
    const u = r.usage || {};
    $('#auCalls').textContent = fmtInt(u.calls || 0);
    $('#auCallsTip').textContent = `成功 ${fmtInt(u.ok_calls || 0)} · 失败 ${fmtInt(u.failed_calls || 0)}`;
    $('#auIn').textContent = fmtInt(u.prompt_tokens || 0);
    $('#auCache').textContent = '缓存命中 ' + fmtInt(u.cached_tokens || 0);
    $('#auOut').textContent = fmtInt(u.completion_tokens || 0);
    const cost = Number(u.cost_cny || 0);
    $('#auCost').textContent = '¥' + (cost > 0 && cost < 0.01 ? cost.toFixed(4) : cost.toFixed(2));
    $('#auCostTip').textContent = u.unpriced_calls
      ? `${u.unpriced_calls} 次调用无内置价格（未计入）`
      : '按调用时段的峰谷价估算';
    $('#auHint').textContent = 'DeepSeek 官方峰谷计价 · 估算' + (u.unpriced_calls ? '（部分模型无价格）' : '');
    const list = u.by_model || [];
    $('#auModels').innerHTML = list.length ? list.map(m => `
      <div class="row" style="grid-template-columns:minmax(0,1fr) auto auto;gap:8px">
        <div class="mono trunc" title="${esc(m.model)}">${esc(m.model)}</div>
        <div class="dim" style="font-size:11.5px">${fmtInt(m.calls)} 次 · 入 ${fmtInt(m.prompt_tokens)} / 出 ${fmtInt(m.completion_tokens)}</div>
        <div class="mono" style="font-size:12px">¥${(Number(m.cost_cny || 0) < 0.01 && m.cost_cny > 0 ? Number(m.cost_cny).toFixed(4) : Number(m.cost_cny || 0).toFixed(2))}</div>
      </div>`).join('') : '<div class="dim" style="font-size:11.5px;padding:6px 4px">还没有调用记录；点「测试连接」或生成一次报告后这里会有数据</div>';
  } catch (e) { /* 用量区静默失败，不影响报告列表 */ }
}

async function loadReports() {
  refreshDeviceOptions();
  loadAIUsage();
  const box = $('#repList');
  try {
    const r = await api('reports?limit=60');
    const sched = r.schedule || {};
    const aiTip = r.ai_ready
      ? `AI 模型：${r.model || '已配置'}${sched.enable ? ` · 自动报告：每天 ${sched.hour}:00${sched.with_ai ? '（含 AI 分析）' : ''}` : ' · 自动报告已关闭'}`
      : '未配置 AI 模型：报告只含本地统计；到「设置 → AI 分析」配置后才会附带建议';
    $('#repHint').textContent = aiTip + (sched.device_name ? ` · 日报/周报仅分析：${sched.device_name}` : '');
    const list = r.reports || [];
    box.innerHTML = list.length ? list.map(x => `
      <div class="rep-row">
        <div class="rep-title"><span class="rep-kind ${esc(x.kind)}">${esc(repKind(x.kind))}</span><span>${esc(x.title)}</span>${x.ai_ok ? '<span class="rep-ai">AI</span>' : ''}</div>
        <div class="rep-acts">
          <button class="btn ghost sm" data-rep-view="${x.id}">查看</button>
          <button class="btn danger sm" data-rep-del="${x.id}">删除</button>
        </div>
        <div class="rep-meta">${x.period_end > x.period_start ? `${fmtTime(x.period_start, true)} ~ ${fmtTime(x.period_end - 1, true)} · ` : ''}生成于 ${fmtTime(x.created, true)}${x.model ? ' · ' + esc(x.model) : ''}</div>
      </div>`).join('') : '<div class="empty"><b>还没有报告</b>点上方「生成日报 / 生成周报」试试；开启自动报告后会定时生成</div>';
  } catch (e) {
    box.innerHTML = `<div class="empty">读取报告失败：${esc(e.message)}</div>`;
  }
}

async function openReport(id) {
  const box = $('#modal');
  box.classList.add('wide');
  box.innerHTML = '<div class="empty">加载中…</div>';
  $('#mask').classList.add('show');
  try {
    const r = await api('reports?id=' + Number(id));
    const rep = r.report;
    box.innerHTML = `
      <h3>${esc(rep.title)}</h3>
      <div class="sub">${esc(repKind(rep.kind))} · 生成于 ${fmtTime(rep.created, true)}${rep.model ? ' · 模型 ' + esc(rep.model) : ' · 仅本地统计'}</div>
      <div class="md report-md">${mdToHtml(rep.content || '')}</div>
      ${rep.ai_ok && !(rep.content || '').includes('内容由AI审查') ? '<div class="dim" style="font-size:11.5px;margin-top:8px">内容由AI审查，仅供参考。</div>' : ''}
      <div class="actions"><button class="btn ghost" id="repClose">关闭</button></div>`;
    $('#repClose').onclick = closeModal;
  } catch (e) {
    box.innerHTML = `<div class="empty">加载失败：${esc(e.message)}</div><div class="actions"><button class="btn ghost" id="repClose">关闭</button></div>`;
    $('#repClose').onclick = closeModal;
  }
}

async function generateReport(kind) {
  const btn = kind === 'weekly' ? $('#repWeekly') : $('#repDaily');
  const old = btn.textContent;
  btn.disabled = true;
  btn.textContent = '生成中…';
  try {
    const r = await api('reports', { action: 'generate', kind });
    toast('已生成：' + r.report.title);
    loadReports();
    openReport(r.report.id);
  } catch (e) { toast('生成失败：' + e.message, true); }
  finally { btn.disabled = false; btn.textContent = old; }
}

async function fetchAIModels(silent) {
  if ($('#cfAIEnable') && !$('#cfAIEnable').checked) {
    if (!silent) toast('AI 总开关已关闭，请到设置里开启', true);
    return;
  }
  const base = $('#cfAIBase').value.trim();
  const sel = $('#cfAIModelPick');
  const msg = $('#aiModelsMsg');
  if (!base) {
    if (!silent) toast('请先填写接口地址', true);
    return;
  }
  const btn = $('#aiModelsBtn');
  const old = btn.textContent;
  btn.disabled = true;
  btn.textContent = '获取中…';
  if (!silent) msg.textContent = '正在从接口获取模型列表…';
  try {
    const r = await api('ai/models', { base_url: base, api_key: $('#cfAIKey').value.trim() });
    const list = r.models || [];
    sel.innerHTML = list.length
      ? `<option value="">— 选择模型（共 ${list.length} 个）—</option>` +
        list.map(m => `<option value="${esc(m)}">${esc(m)}</option>`).join('')
      : '<option value="">接口没有返回模型</option>';
    sel.disabled = !list.length;
    const cur = $('#cfAIModel').value.trim();
    if (cur && list.includes(cur)) {
      sel.value = cur;
    } else if (!cur && list.length) {
      sel.value = list[0];
      $('#cfAIModel').value = list[0];
    }
    msg.textContent = list.length
      ? `已获取 ${list.length} 个模型（${r.endpoint}），从下拉框选择即可；不在列表里的可手填`
      : '接口没有返回模型，请手动填写模型名';
  } catch (e) {
    if (!silent) {
      msg.textContent = e.message;
      toast(e.message, true);
    }
  } finally {
    btn.disabled = false;
    btn.textContent = old;
  }
}

async function aiTest() {
  if ($('#cfAIEnable') && !$('#cfAIEnable').checked) { toast('AI 总开关已关闭，请到设置里开启', true); return; }
  const msg = $('#aiTestMsg');
  msg.textContent = '测试中…';
  try {
    const r = await api('ai/test', {
      base_url: $('#cfAIBase').value.trim(),
      model: $('#cfAIModel').value.trim(),
      api_key: $('#cfAIKey').value.trim(),
    });
    msg.textContent = `连接成功（${r.ms} ms），模型回复：${r.reply}`;
    toast('AI 模型连接成功');
  } catch (e) {
    msg.textContent = '连接失败：' + e.message;
    toast('连接失败：' + e.message, true);
  }
}

/* ---------------- AI 服务商预置（OpenAI 兼容接口地址） ---------------- */
const AI_PROVIDERS = [
  { group: '国内厂商', items: [
    { id: 'deepseek', name: 'DeepSeek（深度求索）', base: 'https://api.deepseek.com', hint: 'deepseek-flash / deepseek-chat' },
    { id: 'bailian', name: '阿里云百炼 / 通义千问（DashScope）', base: 'https://dashscope.aliyuncs.com/compatible-mode/v1', hint: 'qwen-plus / qwen3-max / qwen-turbo' },
    { id: 'ark', name: '火山方舟（豆包）', base: 'https://ark.cn-beijing.volces.com/api/v3', hint: '接入点 ID 或模型名，如 doubao-seed-1-6' },
    { id: 'zhipu', name: '智谱 GLM（BigModel）', base: 'https://open.bigmodel.cn/api/paas/v4', hint: 'glm-4-plus / glm-4-flash' },
    { id: 'moonshot', name: '月之暗面 Kimi', base: 'https://api.moonshot.cn/v1', hint: 'moonshot-v1-8k / kimi-k2' },
    { id: 'minimax', name: 'MiniMax', base: 'https://api.minimax.cn/v1', hint: 'MiniMax-M2 / abab6.5s-chat' },
    { id: 'qianfan', name: '百度智能云千帆', base: 'https://qianfan.baidubce.com/v2', hint: 'ernie-4.0-turbo-8k / deepseek-v3' },
    { id: 'tencent', name: '腾讯云 TokenHub', base: 'https://tokenhub.tencentmaas.com/v1', hint: 'hunyuan-turbos-latest' },
    { id: 'siliconflow', name: '硅基流动 SiliconFlow', base: 'https://api.siliconflow.cn/v1', hint: 'Qwen/Qwen2.5-7B-Instruct' },
    { id: 'stepfun', name: '阶跃星辰 StepFun', base: 'https://api.stepfun.com/v1', hint: 'step-2-16k / step-1-flash' },
    { id: 'baichuan', name: '百川智能', base: 'https://api.baichuan-ai.com/v1', hint: 'Baichuan4' },
    { id: 'spark', name: '讯飞星火', base: 'https://spark-api-open.xf-yun.com/v1', hint: 'generalv3.5 / 4.0Ultra' },
    { id: 'mimo', name: '小米 MiMo', base: 'https://api.xiaomimimo.com/v1', hint: 'mimo-7b-rl' },
  ]},
  { group: '海外 / 聚合', items: [
    { id: 'openai', name: 'OpenAI', base: 'https://api.openai.com/v1', hint: 'gpt-4o-mini / gpt-4.1-mini' },
    { id: 'openrouter', name: 'OpenRouter（聚合）', base: 'https://openrouter.ai/api/v1', hint: '如 deepseek/deepseek-chat' },
  ]},
  { group: '本地 / 自建', items: [
    { id: 'ollama', name: '本机 Ollama', base: 'http://127.0.0.1:11434', hint: 'qwen2.5:7b', local: true },
    { id: 'lmstudio', name: 'LM Studio（本机）', base: 'http://127.0.0.1:1234/v1', hint: '模型名见 LM Studio', local: true },
    { id: 'vllm', name: 'vLLM（本机）', base: 'http://127.0.0.1:8000/v1', hint: '启动服务时的模型名', local: true },
  ]},
  { group: '自定义', items: [
    { id: 'custom', name: '自定义（在右侧填接口地址）', base: '', hint: '手动填写模型名' },
  ]},
];
const aiProviderById = id => {
  for (const g of AI_PROVIDERS) for (const it of g.items) if (it.id === id) return it;
  return null;
};
function inferAIProvider(base) {
  const b = String(base || '').trim().replace(/\/+$/, '').toLowerCase();
  if (!b) return 'custom';
  for (const g of AI_PROVIDERS) {
    for (const it of g.items) {
      if (!it.base) continue;
      const pb = it.base.replace(/\/+$/, '').toLowerCase();
      if (b === pb || b.startsWith(pb + '/')) return it.id;
    }
  }
  return 'custom';
}
function initAIProviders() {
  const sel = $('#cfAIProvider');
  if (!sel || sel.options.length) return;
  sel.innerHTML = AI_PROVIDERS.map(g =>
    `<optgroup label="${esc(g.group)}">` +
    g.items.map(it => `<option value="${esc(it.id)}">${esc(it.name)}</option>`).join('') + '</optgroup>').join('');
}
function applyAIProvider(id) {
  const p = aiProviderById(id);
  if (!p || !p.base) {
    // 自定义：保留右侧地址不覆盖，在输入框内提示格式，聚焦方便直接改
    if ($('#cfAIModel')) $('#cfAIModel').placeholder = '手动填写模型名';
    const base = $('#cfAIBase');
    if (base) {
      base.value = ''; // 从预设切到自定义：清掉原预设地址，直接填自己的
      base.readOnly = false;
      base.placeholder = '例：https://api.example.com/v1 或 http://192.168.1.10:8000/v1';
      base.focus();
    }
    if ($('#aiModelsMsg')) $('#aiModelsMsg').textContent = '自定义：在右侧输入框填接口地址（OpenAI 兼容，一般以 /v1 结尾），再点「获取模型」';
    return;
  }
  $('#cfAIBase').placeholder = '如 https://api.deepseek.com 或 http://127.0.0.1:11434';
  $('#cfAIBase').value = p.base;
  $('#cfAIBase').readOnly = true; // 预设服务商地址固定，不可手改；要自定义请选「自定义」
  $('#cfAIModel').placeholder = '如 ' + (p.hint || '模型名');
  $('#cfAIKey').placeholder = p.local ? '本地模型一般不用填 Key' : 'sk-...';
  const sel = $('#cfAIModelPick');
  if (sel) {
    sel.innerHTML = '<option value="">— 点「获取模型」读取可选模型 —</option>';
    sel.disabled = true;
  }
  const now = $('#cfAIModel').value.trim();
  if (now && !now.includes(':')) $('#cfAIModel').value = '';
  if ($('#aiModelsMsg')) {
    $('#aiModelsMsg').textContent = `已填入「${p.name}」的接口地址 ${p.base}` + (p.local ? '（本地服务不用 Key）' : '，填好 API Key 后点「获取模型」');
  }
}

/* ---------------- 设置 ---------------- */

async function loadConfig() {
  try {
    const r = await api('config');
    const c = r.config;
    state.cfg = c;
    $('#cfPort').value = c.syslog_port;
    $('#cfExtra').value = (c.extra_ports || []).join(',');
    $('#cfUDP').checked = !!c.syslog_udp;
    $('#cfTCP').checked = !!c.syslog_tcp;
    $('#cfHTTP').checked = !!c.http_ingest;
    $('#cfAnon').checked = !!c.anon_ingest;
    $('#cfIPv6').checked = !!c.listen_ipv6;
    const sec = r.secrets || {};
    $('#cfToken').value = sec.ingest_token_masked || '';
    $('#cfToken').readOnly = true;
    $('#cfToken').title = '出于安全考虑只显示掩码；需要新值请点「重置」';
    $('#cfTail').value = (c.tail_paths || []).join('\n');
    $('#cfTailFmt').checked = !!c.tail_syslog_format;
    $('#cfDNS').checked = !!c.reverse_dns;
    $('#cfRet').value = c.retention_days;
    $('#cfMax').value = c.max_db_mb;
    $('#cfUser').value = c.web_user || 'admin';
    $('#cfPass').value = '';
    $('#cfPass').placeholder = sec.web_password_set
      ? '已设置：留空表示不修改' : '直连登录密码；留空=不改';
    if ($('#cfPassHint')) {
      $('#cfPassHint').textContent = sec.web_password_default
        ? '直连端口当前使用自动生成的随机密码（尚未由你设置）。请在「直连访问密码」填写至少 8 位的新密码并保存，随后即可用上面的用户名 + 新密码登录直连地址；通过飞牛桌面统一网关访问不需要。'
        : '直连端口（如 http://NAS:8622/app/fnlogs/）的管理、日志查询/导出接口必须用上面的用户名与密码登录（HTTP Basic）；通过飞牛桌面统一网关访问不需要。安装/升级向导里也会引导设置这里。';
    }
    $('#cfPushInterval').value = c.push_min_interval_sec || 5;
    $('#cfSMTPHost').value = c.smtp_host || '';
    $('#cfSMTPPort').value = c.smtp_port || '';
    $('#cfSMTPUser').value = c.smtp_user || '';
    $('#cfSMTPPass').value = '';
    $('#cfSMTPPass').placeholder = sec.smtp_pass_set ? '已设置：留空表示不修改' : '';
    $('#cfSMTPFrom').value = c.smtp_from || '';

    const st = r.status || {};
    const running = Object.entries(st).filter(([, v]) => v === '监听中').map(([k]) => k.replace('/', ' '));
    const bad = Object.entries(st).filter(([, v]) => v !== '监听中');
    $('#ingStatus').innerHTML = bad.length
      ? `<span style="color:#ff8f9d">${bad.map(([k, v]) => esc(k + ' ' + v)).join('；')}</span>`
      : `运行中：${running.join('、') || '未监听'}`;
    $('#cfAIEnable').checked = c.ai_enable !== false;
    initAIProviders();
    const savedBase = c.ai_base_url || '';
    const provId = inferAIProvider(savedBase);
    $('#cfAIProvider').value = provId;
    const prov = aiProviderById(provId);
    $('#cfAIBase').value = savedBase;
    $('#cfAIBase').readOnly = !!(prov && prov.base);
    $('#cfAIBase').placeholder = (prov && prov.base)
      ? '如 https://api.deepseek.com 或 http://127.0.0.1:11434'
      : '例：https://api.example.com/v1 或 http://192.168.1.10:8000/v1';
    if (prov && prov.base) {
      $('#cfAIModel').placeholder = '如 ' + (prov.hint || '模型名');
    } else {
      $('#cfAIModel').placeholder = '如 qwen2.5:7b / deepseek-chat / gpt-4o-mini';
    }
    $('#cfAIModel').value = c.ai_model || '';
    $('#cfAIModelPick').innerHTML = '<option value="">— 填好接口地址后点「获取模型」—</option>';
    $('#cfAIModelPick').disabled = true;
    $('#aiModelsMsg').textContent = savedBase
      ? '正在从接口获取模型列表…' : '先选择服务商（或在最下方填写自定义接口地址），再点「获取模型」';
    if (savedBase) fetchAIModels(true);
    $('#cfAIKey').value = '';
    $('#cfAIKey').placeholder = sec.ai_api_key_set
      ? `已设置（${sec.ai_api_key_masked || ''}）留空=不修改`
      : ((prov && prov.local) ? '本地模型一般不用填 Key' : 'sk-...（本地模型通常不用填）');
    $('#cfAITimeout').value = c.ai_timeout_sec || 90;
    $('#cfAIAutoAlert').checked = !!c.ai_auto_alert;
    $('#cfRepEnable').checked = !!c.report_enable;
    $('#cfRepAI').checked = !!c.report_ai;
    $('#cfRepHour').value = c.report_hour ?? 8;
    await refreshDeviceOptions();
    if (combos.repScope) combos.repScope.setValue(c.report_devices || [], true);
    $('#aiStatusHint').textContent = c.ai_enable === false
      ? '总开关已关闭'
      : (c.ai_base_url && c.ai_model ? `模型：${c.ai_model}` : '未配置（不联网）');
    $('#aiTestMsg').textContent = '';
    state.clearAIKey = false;
    $('#cfFnSys').checked = !!c.fn_syslog_sync;
    $('#cfFnSysPath').value = c.fn_syslog_path || '';
    loadFnSysStatus();
    $('#cfArchEnable').checked = !!c.archive_enable;
    $('#cfArchMB').value = c.archive_after_mb || '';
    $('#cfArchDays').value = c.archive_after_days || '';
    $('#cfArchDir').value = c.archive_dir || '';
    loadArchive();

    const roots = r.authorized_paths || [];
    $('#cfAuthPaths').textContent = roots.length
      ? '已授权目录：' + roots.join('、')
      : '尚未授权任何目录。需要读取共享目录里的日志文件时，先到「应用设置 → 授权目录」里添加，否则路径会被跳过。';
    renderIngestCode();
    loadDbInfo();
  } catch (e) { toast('读取设置失败：' + e.message, true); }
}

async function loadFnSysStatus() {
  try {
    const r = await api('fnos-syslog');
    const st = r.status || {};
    const parts = [];
    parts.push(st.enabled ? '自动同步已开启' : '自动同步已关闭');
    parts.push(st.exists ? (st.readable ? '库文件可读' : '库文件不可读') : '未找到库文件');
    if (st.imported) parts.push(`累计导入 ${fmtInt(st.imported)} 条`);
    if (st.last_id) parts.push(`last_id=${st.last_id}`);
    if (st.last_run) parts.push('上次同步 ' + fmtTime(st.last_run, true));
    $('#fnSysHint').textContent = parts.join(' · ');
    $('#fnSysStatus').innerHTML = (st.last_error ? `<span style="color:#ff8f9d">最近错误：${esc(st.last_error)}</span><br>` : '')
      + `库路径：<code>${esc(st.path || '')}</code><br>同步系统事件（登录审计、应用启停/崩溃、UPS/温度告警、文件操作等），设备来源显示为 <code>fnOS</code>；含登录审计信息，默认关闭，仅在可信环境按需开启。`;
  } catch (e) { $('#fnSysHint').textContent = '读取状态失败：' + e.message; }
}

async function loadArchive() {
  try {
    const r = await api('archive');
    $('#archHint').textContent = `${r.dir} · 主库 ${fmtSize(r.used_mb)}`;
    const box = $('#archList');
    if (!r.files || !r.files.length) {
      box.innerHTML = '<div class="empty" style="padding:14px 0"><b>还没有归档文件</b>满足条件后会自动生成，也可以点「立即归档」</div>';
      return;
    }
    box.innerHTML = r.files.map(f => `
      <div class="arch-row">
        <div class="arch-name">${esc(f.name)}<span class="fmt">· ${esc(f.format || '')}</span></div>
        <div class="arch-acts">
          <button class="btn ghost sm" data-arch-open="${esc(f.name)}">查看</button>
          <a class="btn ghost sm" href="api/archive/file?name=${encodeURIComponent(f.name)}" download>下载</a>
          <button class="btn danger sm" data-arch-del="${esc(f.name)}">删除</button>
        </div>
        <div class="arch-meta">${fmtTime(f.from_ts, true)} → ${fmtTime(f.to_ts, true)} · ${fmtInt(f.rows)} 条 · ${fmtSize(f.size_mb)}</div>
      </div>`).join('');
  } catch (e) { $('#archHint').textContent = '读取归档失败：' + e.message; }
}

async function openArchive(name) {
  const box = $('#modal');
  box.innerHTML = `
    <h3>归档内容</h3>
    <div class="sub mono" style="font-size:11.5px">${esc(name)}</div>
    <div style="display:flex;gap:8px;margin:10px 0 12px">
      <input type="text" id="arQ" placeholder="在归档里搜关键词（留空看最近）" style="flex:1">
      <button class="btn" id="arGo">查询</button>
    </div>
    <div id="arList" class="list" style="max-height:52vh;overflow:auto"></div>
    <div class="actions"><button class="btn ghost" id="arClose">关闭</button></div>`;
  $('#mask').classList.add('show');
  $('#arClose').onclick = closeModal;

  const run = async () => {
    const list = $('#arList');
    list.innerHTML = '<div class="empty" style="padding:18px 0">查询中…</div>';
    try {
      const r = await api('archive/search?name=' + encodeURIComponent(name) +
        '&limit=100&q=' + encodeURIComponent($('#arQ').value.trim()));
      if (!r.logs || !r.logs.length) {
        list.innerHTML = '<div class="empty" style="padding:18px 0"><b>没有匹配的记录</b>换个关键词试试</div>';
        return;
      }
      list.innerHTML = `<div class="dim" style="font-size:11.5px;padding:4px 6px">共 ${fmtInt(r.total)} 条，显示最近 ${r.logs.length} 条</div>` +
        r.logs.map(e => `
          <div class="logline" style="grid-template-columns:96px 110px 60px minmax(0,1fr);gap:8px">
            <div class="time">${fmtTime(e.ts, true)}</div>
            <div class="host">${esc(e.host || e.ip)}</div>
            <div>${sevBadge(e.severity)}</div>
            <div class="msg">${esc(e.msg)}</div>
          </div>`).join('');
    } catch (e) {
      list.innerHTML = `<div class="empty" style="padding:18px 0">查询失败：${esc(e.message)}</div>`;
    }
  };
  $('#arGo').onclick = run;
  $('#arQ').addEventListener('keydown', ev => { if (ev.key === 'Enter') run(); });
  run();
}

async function loadDbInfo() {
  try {
    const s = await api('status');
    const st = s.stats || {};
    $('#stDbInfo').textContent = `${fmtSize(st.db_size_mb)} · ${fmtInt(st.rows)} 条 · 丢弃 ${fmtInt(st.dropped)}`;
  } catch (e) { /* ignore */ }
}

function renderIngestCode() {
  const c = state.cfg || {};
  const host = location.hostname || '192.168.1.10';
  const port = c.syslog_port || 5514;
  const webPort = location.port || 8622;
  const token = $('#cfToken').readOnly ? '<Token>' : ($('#cfToken').value || '<Token>');
  const code = {
    openwrt: `# OpenWrt：把系统日志转发到 fnlogs
uci set system.@system[0].log_ip='${host}'
uci set system.@system[0].log_port='${port}'
uci set system.@system[0].log_proto='udp'
uci commit system
/etc/init.d/log restart

# 想用 TCP（更可靠，支持大面积丢包重传）改成 log_proto='tcp'`,
    linux: `# Debian/Ubuntu：rsyslog 转发
echo '*.* @${host}:${port}' > /etc/rsyslog.d/90-fnlogs.conf
systemctl restart rsyslog

# 若用 syslog-ng：
# destination fn { udp("${host}" port(${port})); };
# log { source(s_src); destination(fn); };`,
    curl: `# 任何能发 HTTP 的设备（摄像头/脚本/网关）
curl -X POST "http://${host}:${webPort}/api/ingest?token=${token}" \\
  -H 'Content-Type: application/json' \\
  -d '{"host":"cam-01","severity":4,"msg":"门磁触发"}'

# 纯文本一行一条也行：
curl -X POST "http://${host}:${webPort}/api/ingest?token=${token}&host=cam-01" \\
  -d '22:10 门磁触发'`,
    docker: `# Docker 容器日志直接送到 syslog
docker run --log-driver=syslog \\
  --log-opt syslog-address=udp://${host}:${port} \\
  --log-opt tag="{{.Name}}" \\
  your-image

# compose：
# logging:
#   driver: syslog
#   options:
#     syslog-address: "udp://${host}:${port}"`,
  }[state.ingTab];
  const pre = $('#ingCode');
  pre.textContent = '';
  const cp = document.createElement('button');
  cp.className = 'cp';
  cp.textContent = '复制';
  cp.onclick = () => { navigator.clipboard.writeText(code).then(() => toast('已复制')); };
  const t = document.createElement('span');
  t.textContent = code;
  pre.appendChild(cp);
  pre.appendChild(t);
}

async function saveConfig() {
  const c = Object.assign({}, state.cfg, {
    syslog_port: Number($('#cfPort').value) || 514,
    extra_ports: $('#cfExtra').value.split(',').map(s => Number(s.trim())).filter(n => n > 0 && n < 65536),
    syslog_udp: $('#cfUDP').checked,
    syslog_tcp: $('#cfTCP').checked,
    http_ingest: $('#cfHTTP').checked,
    anon_ingest: $('#cfAnon').checked,
    listen_ipv6: $('#cfIPv6').checked,
    // 掩码状态下不提交 Token（服务端收到空值 = 保持不变）
    ingest_token: $('#cfToken').readOnly ? '' : $('#cfToken').value.trim(),
    tail_paths: $('#cfTail').value.split('\n').map(s => s.trim()).filter(Boolean),
    tail_syslog_format: $('#cfTailFmt').checked,
    reverse_dns: $('#cfDNS').checked,
    retention_days: Number($('#cfRet').value) || 30,
    max_db_mb: Number($('#cfMax').value) || 8192,
    web_user: ($('#cfUser').value || '').trim() || 'admin',
    web_password: $('#cfPass').value,
    clear_web_password: state.clearWebPass === true,
    clear_smtp_pass: state.clearSMTPPass === true,
    push_min_interval_sec: Number($('#cfPushInterval').value) || 5,
    smtp_host: $('#cfSMTPHost').value.trim(),
    smtp_port: Number($('#cfSMTPPort').value) || 0,
    smtp_user: $('#cfSMTPUser').value.trim(),
    smtp_pass: $('#cfSMTPPass').value,
    smtp_from: $('#cfSMTPFrom').value.trim(),
    fn_syslog_sync: $('#cfFnSys').checked,
    fn_syslog_path: $('#cfFnSysPath').value.trim(),
    archive_enable: $('#cfArchEnable').checked,
    archive_after_mb: Number($('#cfArchMB').value) || 0,
    archive_after_days: Number($('#cfArchDays').value) || 0,
    archive_dir: $('#cfArchDir').value.trim(),
    ai_enable: $('#cfAIEnable').checked,
    ai_base_url: $('#cfAIBase').value.trim(),
    ai_model: $('#cfAIModel').value.trim(),
    ai_api_key: $('#cfAIKey').value.trim(),
    ai_timeout_sec: Number($('#cfAITimeout').value) || 90,
    ai_auto_alert: $('#cfAIAutoAlert').checked,
    report_enable: $('#cfRepEnable').checked,
    report_ai: $('#cfRepAI').checked,
    report_hour: Number($('#cfRepHour').value) || 0,
    report_devices: combos.repScope ? combos.repScope.values().filter(Boolean) : [],
    clear_ai_api_key: state.clearAIKey === true,
  });
  try {
    const r = await api('config', c);
    state.cfg = c;
    state.clearWebPass = false;
    state.clearSMTPPass = false;
    state.clearAIKey = false;
    const bad = Object.entries(r.status || {}).filter(([, v]) => v !== '监听中');
    toast(bad.length ? '已保存，但部分通道未启动：' + bad.map(([k, v]) => k + ' ' + v).join('；') : '设置已保存并生效');
    // 直连账密变更后浏览器缓存的旧 Basic 凭据会失效，刷新页面重新走认证（网关访问则无影响）
    const userNow = ($('#cfUser').value || '').trim() || 'admin';
    const credsChanged = !!$('#cfPass').value.trim() || state.clearWebPass === true || userNow !== ((state.cfg && state.cfg.web_user) || 'admin');
    if (credsChanged) { setTimeout(() => location.reload(), 800); return; }
    loadConfig();
  } catch (e) { toast('保存失败：' + e.message, true); }
}

/* ---------------- 页面内弹窗 ----------------
 * 飞牛桌面/App 用 iframe 承载应用，沙箱下 window.prompt/confirm 会被直接拦掉
 * （返回 null/false，界面上毫无反应），所以这里用自绘弹窗，不依赖浏览器原生对话框。
 */
function uiDialog(opt) {
  return new Promise(resolve => {
    const wrap = document.createElement('div');
    wrap.className = 'mask show';
    const fields = opt.fields || [];
    const inputs = fields.map(f => {
      if (f.options) {
        const opts = f.options.map(o =>
          `<option value="${esc(o.value)}"${String(o.value) === String(f.value) ? ' selected' : ''}>${esc(o.label)}</option>`).join('');
        return `<label class="fld"><span>${esc(f.label)}</span>
          <select data-fid="${esc(f.id)}">${opts}</select></label>`;
      }
      return `<label class="fld"><span>${esc(f.label)}</span>
        <input type="${f.type === 'password' ? 'password' : 'text'}" data-fid="${esc(f.id)}" value="${esc(f.value || '')}"
               placeholder="${esc(f.placeholder || '')}" ${f.type === 'password' ? 'autocomplete="new-password"' : ''}></label>`;
    }).join('');
    wrap.innerHTML = `
      <div class="modal">
        <h3>${esc(opt.title || '')}</h3>
        ${opt.sub ? `<div class="sub">${esc(opt.sub)}</div>` : ''}
        ${opt.body ? `<div class="sub" style="white-space:pre-wrap">${esc(opt.body)}</div>` : ''}
        <div class="form-rows">${inputs}</div>
        <div class="actions">
          <button class="btn ghost" data-act="cancel">取消</button>
          <button class="btn ${opt.danger ? 'danger' : ''}" data-act="ok">${esc(opt.okText || '确定')}</button>
        </div>
      </div>`;
    document.body.appendChild(wrap);

    const close = v => { wrap.remove(); document.removeEventListener('keydown', onKey); resolve(v); };
    const onKey = e => {
      if (e.key === 'Escape') close(null);
      if (e.key === 'Enter' && fields.length) {
        e.preventDefault();
        close(collect());
      }
    };
    const collect = () => {
      const out = { ok: true };
      fields.forEach(f => { out[f.id] = (wrap.querySelector(`[data-fid="${f.id}"]`) || {}).value || ''; });
      return out;
    };

    wrap.addEventListener('click', e => {
      if (e.target === wrap) close(null);
      const act = e.target.closest('button[data-act]');
      if (!act) return;
      close(act.dataset.act === 'ok' ? collect() : null);
    });
    document.addEventListener('keydown', onKey);
    const first = wrap.querySelector('input, select');
    if (first) {
      first.focus();
      // <select> 没有 select() 方法，之前直接调用会抛异常，
      // 把 openDownload 里的 await 打断 → 表现就是"点了没反应"
      if (typeof first.select === 'function') first.select();
    }
    else wrap.querySelector('button[data-act="ok"]').focus();
  });
}

// 确认框：返回 true / false
async function uiConfirm(body, okText = '确定', danger = true) {
  const r = await uiDialog({ title: '请确认', body, okText, danger });
  return !!r;
}

/* ---------------- 下载 ---------------- */

// 触发下载：飞牛桌面/App 用 iframe 承载应用，iframe 内 location.href 到
// attachment 响应会被沙箱拦掉（无 allow-downloads），表现就是"点了没反应"。
// 用 window.open 在新窗口打开，下载发生在顶层窗口，不受 iframe 沙箱限制。
function startDownload(url) {
  const w = window.open(url, '_blank');
  if (!w) {
    // 弹窗被拦（极少见）：退回当前窗口
    window.location.href = url;
  }
}

// 下载：opt.splitDefault 决定默认是否按设备拆包
//   opt.base     额外的筛选参数（搜索页带过来的 host/sev/q 等）
//   opt.devKey   只下这一台
async function openDownload(opt) {
  opt = opt || {};
  const r = await uiDialog({
    title: opt.title || '下载日志',
    sub: opt.sub || '',
    fields: [
      {
        id: 'range', label: '时间范围', value: opt.range || '7d',
        options: [
          { value: '24h', label: '最近 24 小时' },
          { value: '7d', label: '最近 7 天' },
          { value: '30d', label: '最近 30 天' },
          { value: '', label: '全部时间' },
        ],
      },
      {
        id: 'format', label: '文件格式', value: 'csv',
        options: [
          { value: 'csv', label: 'CSV（Excel 打开，建议 ≤ 100 万行）' },
          { value: 'txt', label: 'TXT（纯文本，超大日志用这个）' },
          { value: 'json', label: 'JSON' },
        ],
      },
      {
        id: 'pack', label: '打包方式', value: opt.splitDefault ? '1' : '0',
        options: [
          { value: '0', label: '单个文件（所选设备合在一起）' },
          { value: '1', label: '按设备拆分，打包成 ZIP（内含 _清单.csv）' },
        ],
      },
    ],
    okText: '下载',
    danger: false,
  });
  if (!r) return;
  const p = new URLSearchParams(opt.base || '');
  if (r.range) { p.set('range', r.range); } else { p.delete('range'); }
  p.set('format', r.format);
  // 显式传 0/1：不传的话服务端对「全部设备」会默认拆包
  p.set('split', r.pack === '1' ? '1' : '0');
  if (opt.devKey) p.set('dev', opt.devKey);
  startDownload('api/logs/export?' + p.toString());
}

/* ---------------- 事件绑定 ---------------- */

function bindEvents() {
  $('#nav').onclick = ev => {
    const b = ev.target.closest('button[data-view]');
    if (b) showView(b.dataset.view);
  };
  $('#themeBtn').onclick = () =>
    applyTheme(document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark');
  $('#refreshBtn').onclick = () => showView(state.view);

  $('#rangeSeg').onclick = ev => {
    const b = ev.target.closest('button[data-range]');
    if (!b) return;
    $$('#rangeSeg button').forEach(x => x.classList.toggle('on', x === b));
    state.range = b.dataset.range;
    doSearch(true);
  };
  $('#sGo').onclick = () => doSearch(true);
  $('#sQ').addEventListener('keydown', e => { if (e.key === 'Enter') doSearch(true); });
  $('#sHost').onchange = () => doSearch(true);
  $('#sSev').onchange = () => doSearch(true);
  $('#sRegex').onchange = () => doSearch(true);
  $('#sMore').onclick = () => doSearch(false);
  $('#sExport').onclick = () => {
    const p = new URLSearchParams(searchQS());
    p.delete('range'); // 范围在弹窗里选
    openDownload({
      title: '下载当前筛选结果',
      sub: '按现在的设备/级别/关键词筛选导出',
      base: p.toString(),
      splitDefault: false,
      range: state.range,
    });
  };

  $('#liveApply').onclick = startLive;
  $('#liveQ').addEventListener('keydown', e => { if (e.key === 'Enter') startLive(); });
  $('#liveHost').onchange = startLive;
  $('#liveSev').onchange = startLive;
  $('#livePause').onclick = e => {
    state.livePaused = !state.livePaused;
    e.currentTarget.textContent = state.livePaused ? '继续' : '暂停';
    e.currentTarget.classList.toggle('danger', state.livePaused);
  };
  $('#liveClear').onclick = () => { $('#liveList').innerHTML = ''; state.liveCount = 0; };

  // 小屏侧栏改抽屉：汉堡打开、点遮罩或切页收起
  const sideEl = $('.side');
  const maskEl = $('#sideMask');
  function setDrawer(open) {
    if (!sideEl) return;
    sideEl.classList.toggle('open', open);
    if (maskEl) maskEl.classList.toggle('show', open);
  }
  const navToggle = $('#navToggle');
  if (navToggle) navToggle.onclick = () => setDrawer(!sideEl.classList.contains('open'));
  if (maskEl) maskEl.onclick = () => setDrawer(false);
  $$('#nav button').forEach(b => b.addEventListener('click', () => setDrawer(false)));
  window.addEventListener('resize', () => {
    if (window.innerWidth > 720) setDrawer(false);
  });

  $('#devDownloadAll').onclick = () => openDownload({
    title: '下载全部日志',
    sub: '默认按设备拆分，打包成一个 ZIP；每台设备一个文件，文件名是「设备名_起_止」',
    splitDefault: true,
    range: '',
  });
  $('#devClearAll').onclick = async () => {
    if (!(await uiConfirm('清空全部日志与设备记录？该操作不可恢复。', '清空'))) return;
    maintenance('clear');
  };

  $('#ruleNew').onclick = () => openRuleModal(null);
  $('#alertsBtn').onclick = loadAlerts;
  $('#alertsAIAnalyze').onclick = () => analyzeRecentAlerts();
  $('#alertList').addEventListener('click', ev => {
    const b = ev.target.closest('[data-alert-ai]');
    if (b) analyzeAlert(b);
  });
  $('#aiTestBtn').onclick = aiTest;
  $('#aiModelsBtn').onclick = () => fetchAIModels(false);
  $('#cfAIProvider').onchange = () => applyAIProvider($('#cfAIProvider').value);
  $('#cfAIBase').addEventListener('input', () => { $('#cfAIProvider').value = inferAIProvider($('#cfAIBase').value); });
  $('#cfAIModelPick').onchange = () => {
    const v = $('#cfAIModelPick').value;
    if (v) $('#cfAIModel').value = v;
  };
  $('#cfAIKeyClear').onclick = async () => {
    if (!(await uiConfirm('清除已保存的 AI API Key？本地模型不需要 Key。', '清除'))) return;
    state.clearAIKey = true;
    saveConfig();
  };
  $('#auClear').onclick = async () => {
    if (!(await uiConfirm('清空 AI 用量统计？只清统计，不删除日志和报告。', '清空'))) return;
    try {
      await api('ai/usage', { action: 'clear' });
      toast('用量统计已清空');
      loadAIUsage();
    } catch (e) { toast('清空失败：' + e.message, true); }
  };
  const repCombo = initCombo('repDeviceCombo', updateRepDeviceBtn);
  if (repCombo) combos.repDevice = repCombo;
  const scopeCombo = initCombo('repScopeCombo');
  if (scopeCombo) combos.repScope = scopeCombo;
  $('#repDeviceBtn').onclick = async () => {
    const devs = combos.repDevice ? combos.repDevice.values() : [];
    if (!devs.length) { toast('请先从下拉框选择设备（可多选）', true); return; }
    const btn = $('#repDeviceBtn');
    btn.disabled = true;
    let ok = 0, last = null, failMsg = '';
    try {
      for (let i = 0; i < devs.length; i++) {
        btn.textContent = devs.length > 1 ? `生成中 ${i + 1}/${devs.length}…` : '生成中…';
        try {
          const r = await api('reports', { action: 'generate', kind: 'device', dev: devs[i] });
          ok++;
          last = r.report;
        } catch (e) { failMsg = e.message; }
      }
      if (ok) {
        toast(devs.length > 1 ? `已生成 ${ok}/${devs.length} 份设备报告` : '已生成：' + last.title, !!failMsg);
        loadReports();
        if (last && last.id) openReport(last.id);
      } else {
        toast('生成失败：' + (failMsg || '未知错误'), true);
      }
    } finally {
      btn.disabled = false;
      updateRepDeviceBtn();
    }
  };
  $('#repDaily').onclick = () => generateReport('daily');
  $('#repWeekly').onclick = () => generateReport('weekly');
  $('#repAlerts').onclick = () => analyzeRecentAlerts();
  $('#repList').addEventListener('click', async ev => {
    const v = ev.target.closest('[data-rep-view]');
    if (v) { openReport(Number(v.dataset.repView)); return; }
    const d = ev.target.closest('[data-rep-del]');
    if (!d) return;
    if (!(await uiConfirm('删除这份报告？', '删除'))) return;
    try {
      await api('reports', { action: 'delete', id: Number(d.dataset.repDel) });
      toast('已删除');
      loadReports();
    } catch (e) { toast('删除失败：' + e.message, true); }
  });
  $('#alertsClear').onclick = async () => {
    await api('alerts', undefined, 'DELETE');
    loadAlerts();
  };

  $('#cfSave').onclick = saveConfig;
  $('#cfReload').onclick = loadConfig;
  // 服务端重新生成 Token，明文只在这次响应里给一次
  $('#cfTokenNew').onclick = async () => {
    if (!(await uiConfirm('重置后旧 Token 立即失效，需要把新的填回各设备。继续？', '重置'))) return;
    try {
      const r = await api('config/token', {});
      const inp = $('#cfToken');
      inp.readOnly = false;
      inp.value = r.token || '';
      inp.focus();
      inp.select();
      state.cfg = Object.assign({}, state.cfg, { ingest_token: r.token });
      renderIngestCode();
      toast('已生成新 Token，请立即复制（离开页面后只显示掩码）');
    } catch (e) { toast('重置失败：' + e.message, true); }
  };
  $('#cfToken').addEventListener('input', renderIngestCode);

  $('#cfPassClear').onclick = async () => {
    if (!(await uiConfirm('随机重置直连访问密码？旧密码立即失效，重置后的随机密码不会显示；如需继续使用直连地址，请随后在密码框填写新密码并保存。', '随机重置'))) return;
    state.clearWebPass = true;
    saveConfig();
  };
  $('#ingTabs').onclick = ev => {
    const b = ev.target.closest('button[data-tab]');
    if (!b) return;
    state.ingTab = b.dataset.tab;
    $$('#ingTabs button').forEach(x => x.classList.toggle('on', x === b));
    renderIngestCode();
  };

  $('#fnSysSyncBtn').onclick = async () => {
    const btn = $('#fnSysSyncBtn'), label = btn.textContent;
    btn.disabled = true; btn.textContent = '同步中…';
    try {
      const r = await api('fnos-syslog', { action: 'sync' });
      if (r.ok) {
        toast(r.imported > 0 ? `已同步 ${fmtInt(r.imported)} 条系统日志` : '没有新的系统日志');
        $('#fnSysMsg').textContent = r.imported > 0 ? `本次新增 ${fmtInt(r.imported)} 条` : '没有新记录';
      } else {
        toast('同步失败：' + (r.error || '未知错误'), true);
        $('#fnSysMsg').textContent = '同步失败：' + (r.error || '');
      }
      loadFnSysStatus();
    } catch (e) { toast('同步失败：' + e.message, true); $('#fnSysMsg').textContent = '同步失败：' + e.message; }
    finally { btn.disabled = false; btn.textContent = label; }
  };
  $('#archReload').onclick = loadArchive;
  $('#archRun').onclick = async () => {
    try {
      const r = await api('archive', { action: 'run' });
      const res = r.result || {};
      if (!res.ran) toast(res.reason || '没有满足条件的日志，未生成归档');
      else toast(`已归档 ${fmtInt(res.rows)} 条（${res.file}，${fmtSize(res.freed_mb)}）`);
      loadArchive();
      loadDbInfo();
    } catch (e) { toast('归档失败：' + e.message, true); }
  };
  $('#archList').addEventListener('click', async ev => {
    const open = ev.target.closest('[data-arch-open]');
    if (open) { openArchive(open.dataset.archOpen); return; }
    const btn = ev.target.closest('[data-arch-del]');
    if (!btn) return;
    const name = btn.dataset.archDel;
    if (!(await uiConfirm('删除归档文件 ' + name + '？删除后无法恢复。', '删除'))) return;
    try {
      await api('archive', { action: 'delete', name });
      toast('已删除');
      loadArchive();
    } catch (e) { toast('删除失败：' + e.message, true); }
  });

  $('#mntPrune').onclick = () => maintenance('prune');
  $('#mntVacuum').onclick = () => maintenance('vacuum');
  $('#mntClear').onclick = async () => {
    if (!(await uiConfirm('确定清空全部日志与设备记录？该操作不可恢复。', '清空'))) return;
    maintenance('clear');
  };

  $('#mask').addEventListener('click', e => { if (e.target.id === 'mask') closeModal(); });
  document.addEventListener('keydown', e => { if (e.key === 'Escape') closeModal(); });
  // 外部链接：飞牛桌面 iframe 里 target=_blank 可能被沙箱拦截，统一用 window.open，失败再退回当前窗口
  document.addEventListener('click', e => {
    const a = e.target.closest('a[data-ext]');
    if (!a) return;
    e.preventDefault();
    const w = window.open(a.href, '_blank');
    if (!w) window.location.href = a.href;
  });
}

async function maintenance(action) {
  try {
    const r = await api('maintenance', { action });
    toast(r.message || '完成');
    showView(state.view);
    loadDbInfo();
  } catch (e) { toast('操作失败：' + e.message, true); }
}

(async function init() {
  initTheme();
  bindEvents();
  const hash = (location.hash || '').replace('#', '');
  if (TITLES[hash]) state.view = hash;
  try {
    const st = await api('status');
    const p = $('#healthPill');
    const bad = Object.entries(st.status || {}).filter(([, v]) => v !== '监听中');
    if (bad.length) {
      p.classList.add('warn');
      p.querySelector('span').textContent = '部分通道未启动';
      p.title = bad.map(([k, v]) => k + ' ' + v).join('；');
    } else {
      p.querySelector('span').textContent = `运行中 · v${st.version}`;
    }
    $('#sideRate').textContent = (st.stats && st.stats.rate ? st.stats.rate.toFixed(1) : '0');
  } catch (e) {
    $('#healthPill').classList.add('bad');
    $('#healthPill span').textContent = '无法连接服务';
  }
  showView(state.view || 'overview');
  refreshDeviceOptions();
  setInterval(async () => {
    if (document.hidden) return;
    try {
      const st = await api('status');
      $('#sideRate').textContent = (st.stats && st.stats.rate ? st.stats.rate.toFixed(1) : '0');
    } catch (e) { /* ignore */ }
  }, 8000);
})();
