/* fnlogs 前端：原生 JS，无构建步骤，单文件（Aurora 界面） */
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
  clearWebPass: false,
  clearSMTPPass: false,
  aiReady: false,
  aiModel: '',
  aiChat: null,
  alerts: [],
  openedLogId: null,
  archFiles: [],
  archShowAll: false,
  ctxWindow: 30,
  savedQueries: [],
  settingsSec: 'collect',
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
  rules: ['告警与规则', '命中关键词即推送 · 合并窗口 · 冷却'],
  reports: ['AI 报告', '按设备逐台分析，结论先行的结构化报告'],
  settings: ['设置', '采集通道、告警与维护、归档与备份、AI 分析与报告、访问与通知、设备接入'],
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
  el.innerHTML = `<span class="tick">${bad ? '!' : '✓'}</span><span>${esc(msg)}</span>`;
  $('#toasts').appendChild(el);
  setTimeout(() => { el.style.opacity = '0'; el.style.transform = 'translateY(5px)'; el.style.transition = '.25s'; }, 2400);
  setTimeout(() => el.remove(), 2800);
}

// 弹窗开关：关闭时先播放淡出动画再隐藏，避免「突然消失」
function showMaskEl(mask) {
  if (!mask) return;
  if (mask._hideTimer) { clearTimeout(mask._hideTimer); mask._hideTimer = null; }
  mask.classList.remove('closing');
  mask.classList.add('show');
}
function hideMaskEl(mask) {
  if (!mask || !mask.classList.contains('show') || mask.classList.contains('closing')) return;
  mask.classList.add('closing');
  mask._hideTimer = setTimeout(() => {
    mask._hideTimer = null;
    mask.classList.remove('show', 'closing');
  }, 190);
}

const fmtInt = n => Number(n || 0).toLocaleString('zh-CN');
const pad = n => String(n).padStart(2, '0');
function fmtSize(mb) {
  if (!mb && mb !== 0) return '—';
  if (mb < 1) return (mb * 1024).toFixed(0) + ' KB';
  if (mb < 1024) return mb.toFixed(mb < 10 ? 1 : 0) + ' MB';
  return (mb / 1024).toFixed(2) + ' GB';
}
function fmtCompact(n) {
  n = Number(n || 0);
  if (n >= 1e6) return (n / 1e6).toFixed(2) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'K';
  return String(n);
}
function fmtTime(ms, withDate = true) {
  const d = new Date(ms);
  const hms = `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  if (!withDate) return hms;
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${hms}`;
}
function fmtRel(ms) {
  if (!ms) return '—';
  const d = Date.now() - ms;
  if (d < 0) return '刚刚';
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

const THEME_MOON = '<path d="M20 14.5A8.5 8.5 0 0 1 9.5 4a8.5 8.5 0 1 0 10.5 10.5Z" stroke-linejoin="round"/>';
const THEME_SUN = '<circle cx="12" cy="12" r="4"/><path d="M12 3v2M12 19v2M3 12h2M19 12h2M5.6 5.6l1.4 1.4M17 17l1.4 1.4M18.4 5.6 17 7M7 17l-1.4 1.4" stroke-linecap="round"/>';
function applyTheme(t) {
  document.documentElement.dataset.theme = t;
  $('#themeLabel').textContent = t === 'light' ? '浅色' : '深色';
  $('#themeIcon').innerHTML = t === 'light' ? THEME_SUN : THEME_MOON;
  try { localStorage.setItem('fnlogs-theme', t); } catch (e) { /* ignore */ }
}
function initTheme() {
  let saved = null;
  try { saved = localStorage.getItem('fnlogs-theme'); } catch (e) { /* ignore */ }
  const sysDark = !window.matchMedia || !window.matchMedia('(prefers-color-scheme: light)').matches;
  applyTheme(saved || (sysDark ? 'dark' : 'light'));
}

/* ---------------- 侧栏折叠（桌面端收成图标栏） ---------------- */
function applySideCollapsed(v) {
  const app = document.querySelector('.app');
  if (!app) return;
  app.classList.toggle('collapsed', !!v);
  const btn = $('#sideCollapseBtn');
  if (btn) btn.title = v ? '展开菜单栏' : '折叠菜单栏';
  try { localStorage.setItem('fnlogs-side-collapsed', v ? '1' : '0'); } catch (e) { /* ignore */ }
}

/* ---------------- 设置页顶部分区导航（一个功能一个页面） ---------------- */
function showSettingsSection(sec, keepScroll) {
  const cards = $$('#view-settings .card[data-sec]');
  if (!cards.length) return;
  if (!cards.some(c => c.dataset.sec === sec)) sec = cards[0].dataset.sec;
  state.settingsSec = sec;
  $$('#settingsNav .settings-tab').forEach(b => b.classList.toggle('on', b.dataset.sec === sec));
  cards.forEach(c => {
    const on = c.dataset.sec === sec;
    if (on) c.classList.add('sec-active');
    else c.classList.remove('sec-active');
  });
  if (!keepScroll && $('#viewWrap')) $('#viewWrap').scrollTop = 0;
  const inner = $('#settingsNav .settings-nav-inner');
  const tab = $('#settingsNav .settings-tab.on');
  if (inner && tab) {
    const left = tab.offsetLeft - inner.clientWidth / 2 + tab.offsetWidth / 2;
    try { inner.scrollTo({ left: Math.max(0, left), behavior: 'smooth' }); } catch (e) { inner.scrollLeft = Math.max(0, left); }
  }
}

/* ---------------- 视图切换 ---------------- */

function openSide() { $('#side').classList.add('open'); $('#sideMask').classList.add('show'); }
function closeSide() { $('#side').classList.remove('open'); $('#sideMask').classList.remove('show'); }

function showView(v) {
  if (!TITLES[v]) v = 'overview';
  state.view = v;
  $$('#nav .nav-btn').forEach(b => b.classList.toggle('active', b.dataset.view === v));
  $$('.view').forEach(s => s.classList.toggle('active', s.dataset.view === v));
  const [t, sub] = TITLES[v] || ['', ''];
  const titleEl = $('#pageTitle');
  titleEl.textContent = t;
  $('#pageSub').textContent = sub;
  titleEl.classList.remove('title-swap');
  void titleEl.offsetWidth;
  titleEl.classList.add('title-swap');
  if ($('#viewWrap')) $('#viewWrap').scrollTop = 0;
  closeSide();

  clearInterval(state.overviewTimer);
  stopLive();

  if (v === 'overview') loadOverview(true);
  if (v === 'live') startLive();
  if (v === 'search' && !$('#searchList').children.length) doSearch(true);
  if (v === 'devices') loadDevices();
  if (v === 'rules') { loadRules(); loadAlerts(); }
  if (v === 'reports') loadReports();
  if (v === 'settings') { showSettingsSection(state.settingsSec || 'collect', true); loadConfig(); }
  if (location.hash !== '#' + v) history.replaceState(null, '', '#' + v);
}

/* ---------------- 概览 ---------------- */

function greeting() {
  const h = new Date().getHours();
  if (h < 5) return '夜深了';
  if (h < 11) return '上午好';
  if (h < 13) return '中午好';
  if (h < 18) return '下午好';
  return '晚上好';
}

let trendGeom = null;
function renderTrend(buckets) {
  const svg = $('#trendSvg');
  if (!svg) return;
  const tip = $('#trendTip');
  if (tip) tip.classList.remove('on');
  const W = 720, H = 230, padL = 42, padR = 16, padT = 16, padB = 28;
  const n = (buckets || []).length;
  if (!n) { svg.innerHTML = ''; trendGeom = null; return; }
  const vals = buckets.map(b => Number(b.n) || 0);
  const evals = buckets.map(b => Number(b.err) || 0);
  const alive = (a) => a.map((v, i) => ({ x: padL + (n > 1 ? i / (n - 1) : 0) * (W - padL - padR), y: padT + (1 - v / maxV) * (H - padT - padB) }));
  const maxV = Math.max(1, ...vals, ...evals) * 1.18;
  const pts = alive(vals);
  const epts = alive(evals);
  const smooth = (ps) => {
    let d = `M${ps[0].x.toFixed(1)} ${ps[0].y.toFixed(1)}`;
    for (let i = 1; i < ps.length; i++) {
      const p = ps[i - 1], c = ps[i], midX = (p.x + c.x) / 2;
      d += ` C${midX.toFixed(1)} ${p.y.toFixed(1)}, ${midX.toFixed(1)} ${c.y.toFixed(1)}, ${c.x.toFixed(1)} ${c.y.toFixed(1)}`;
    }
    return d;
  };
  const d = smooth(pts);
  const de = smooth(epts);
  let grid = '', axis = '';
  const rows = 4;
  for (let i = 0; i <= rows; i++) {
    const y = padT + (i / rows) * (H - padT - padB);
    grid += `<line x1="${padL}" x2="${W - padR}" y1="${y}" y2="${y}"/>`;
    const v = Math.round(maxV * (1 - i / rows));
    axis += `<text x="${padL - 8}" y="${y + 3}" text-anchor="end">${v >= 10000 ? (v / 1000).toFixed(0) + 'k' : fmtInt(v)}</text>`;
  }
  const ticks = Array.from(new Set([0, Math.round((n - 1) / 3), Math.round(2 * (n - 1) / 3), n - 1]));
  ticks.forEach(i => {
    if (!buckets[i]) return;
    const x = pts[i].x;
    const lab = i === n - 1 ? '现在' : `${pad(new Date(buckets[i].t).getHours())}:00`;
    const anchor = i === 0 ? 'start' : i === n - 1 ? 'end' : 'middle';
    axis += `<text x="${x.toFixed(1)}" y="${H - 8}" text-anchor="${anchor}">${lab}</text>`;
  });
  const base = (H - padB).toFixed(1), right = (W - padR).toFixed(1), left = padL.toFixed(1);
  const area = `${d} L${right} ${base} L${left} ${base} Z`;
  const areaErr = `${de} L${right} ${base} L${left} ${base} Z`;
  const dots = pts.map(p => `<circle cx="${p.x.toFixed(1)}" cy="${p.y.toFixed(1)}" r="3"/>`).join('');
  const errTotal = evals.reduce((a, b) => a + b, 0);
  trendGeom = { buckets, pts, epts, W, H, padT, padB, hasErr: errTotal > 0 };
  svg.innerHTML = `
    <defs>
      <linearGradient id="trendFill" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0" stop-color="rgba(91,157,255,.32)"/><stop offset="1" stop-color="rgba(91,157,255,0)"/>
      </linearGradient>
      <linearGradient id="errFill" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0" stop-color="rgba(45,212,191,.22)"/><stop offset="1" stop-color="rgba(45,212,191,0)"/>
      </linearGradient>
      <linearGradient id="trendStroke" x1="0" y1="0" x2="1" y2="0">
        <stop offset="0" stop-color="#5b9dff"/><stop offset="1" stop-color="#2dd4bf"/>
      </linearGradient>
    </defs>
    <g class="trend-grid">${grid}</g>
    <g class="trend-axis">${axis}</g>
    ${errTotal > 0 ? `<path class="trend-area" d="${areaErr}" fill="url(#errFill)"/>
    <path class="trend-line trend-line-err" d="${de}"/>` : ''}
    <path class="trend-area" d="${area}" fill="url(#trendFill)"/>
    <path class="trend-line" d="${d}"/>
    <g class="trend-dots">${dots}</g>
    <g class="trend-hover" id="trendHover">
      <line id="trendHoverLine" x1="0" x2="0" y1="${padT}" y2="${H - padB}"/>
      <circle id="trendHoverErr" cx="0" cy="0" r="3.6"/>
      <circle id="trendHoverDot" cx="0" cy="0" r="4.5"/>
    </g>`;
}

// 概览趋势卡片：鼠标悬停在卡片上时按 x 坐标显示对应小时的 y 值（入库量 + 异常日志）
function onTrendHover(ev) {
  const g = trendGeom;
  const svg = $('#trendSvg'), tip = $('#trendTip');
  if (!g || !svg || !g.pts.length || !tip) return;
  const r = svg.getBoundingClientRect();
  if (!r.width) return;
  const vx = ((ev.clientX - r.left) / r.width) * g.W;
  let idx = 0, best = Infinity;
  for (let i = 0; i < g.pts.length; i++) {
    const d = Math.abs(g.pts[i].x - vx);
    if (d < best) { best = d; idx = i; }
  }
  const p = g.pts[idx];
  const pe = g.epts[idx];
  const b = g.buckets[idx];
  const wrap = tip.parentElement;
  const wr = wrap.getBoundingClientRect();
  const px = r.left - wr.left + (p.x / g.W) * r.width;
  const py = r.top - wr.top + (p.y / g.H) * r.height;
  const hg = $('#trendHover');
  if (hg) {
    const ln = $('#trendHoverLine'), dot = $('#trendHoverDot'), edot = $('#trendHoverErr');
    if (ln) { ln.setAttribute('x1', p.x.toFixed(1)); ln.setAttribute('x2', p.x.toFixed(1)); }
    if (dot) { dot.setAttribute('cx', p.x.toFixed(1)); dot.setAttribute('cy', p.y.toFixed(1)); }
    if (edot) {
      if (g.hasErr) { edot.setAttribute('cx', pe.x.toFixed(1)); edot.setAttribute('cy', pe.y.toFixed(1)); edot.style.display = ''; }
      else edot.style.display = 'none';
    }
    hg.classList.add('on');
  }
  const dt = new Date(b.t);
  const isLast = idx === g.pts.length - 1;
  const timeLabel = `${pad(dt.getMonth() + 1)}-${pad(dt.getDate())} ${pad(dt.getHours())}:00`;
  tip.innerHTML = `<span class="tip-row"><i style="background:var(--accent)"></i><b>${fmtInt(b.n)}</b><span>条</span></span>` +
    `<span class="tip-row err"><i style="background:var(--accent-2)"></i><b>${fmtInt(b.err || 0)}</b><span>异常</span></span>` +
    `<em>${timeLabel}${isLast ? ' · 当前小时' : ''}</em>`;
  tip.classList.add('on');
  const tw = tip.offsetWidth, th = tip.offsetHeight;
  const left = Math.min(Math.max(px, tw / 2 + 4), wr.width - tw / 2 - 4);
  let top = Math.min(py, pe.y) - 12;
  if (top - th < 2) top = Math.max(py, pe.y) + th + 18;
  tip.style.left = left.toFixed(1) + 'px';
  tip.style.top = top.toFixed(1) + 'px';
}
function hideTrendHover() {
  const tip = $('#trendTip');
  if (tip) tip.classList.remove('on');
  const hg = $('#trendHover');
  if (hg) hg.classList.remove('on');
}
function renderDonut(severity, animate) {
  const svg = $('#donutSvg');
  if (!svg) return;
  const s = severity || {};
  const errN = [0, 1, 2, 3].reduce((a, k) => a + (Number(s[k]) || 0), 0);
  const items = [
    { label: '错误', color: 'var(--danger)', n: errN },
    { label: '警告', color: 'var(--warn)', n: Number(s[4]) || 0 },
    { label: '通知', color: 'var(--accent-3)', n: Number(s[5]) || 0 },
    { label: '信息', color: 'var(--info)', n: Number(s[6]) || 0 },
    { label: '调试', color: 'var(--dim-2)', n: Number(s[7]) || 0 },
  ];
  const total = items.reduce((a, b) => a + b.n, 0);
  const C = 2 * Math.PI * 58;
  let off = 0;
  let arcs = '';
  const targets = {};
  if (total > 0) {
    let k = 0;
    for (const it of items) {
      if (!it.n) continue;
      const frac = it.n / total;
      const len = Math.max(0.5, frac * C - (frac >= 0.999 ? 0 : 3));
      const idx = k++;
      targets[idx] = len;
      const dash = animate ? `0 ${C.toFixed(1)}` : `${len.toFixed(1)} ${C.toFixed(1)}`;
      arcs += `<circle class="donut-seg" data-seg="${idx}" cx="74" cy="74" r="58" stroke="${it.color}" stroke-dasharray="${dash}" stroke-dashoffset="${(-off).toFixed(1)}"${animate ? ` style="transition-delay:${idx * 90}ms"` : ''}/>`;
      off += frac * C;
    }
  }
  svg.innerHTML = `<circle cx="74" cy="74" r="58" fill="none" stroke="var(--line)" stroke-width="15" opacity=".55"/>` + arcs;
  const legend = $('#sevLegend');
  legend.innerHTML = items.map(it => `
    <div class="legend-row"><i class="dot" style="background:${it.color}"></i>${it.label}
      <b>${fmtInt(it.n)}</b><small>${total ? (it.n / total * 100).toFixed(1) + '%' : '0%'}</small></div>`).join('');
  const box = svg.closest('.donut-box');
  const centerEl = $('#donutTotal');
  if (animate) {
    // 仪表进入动画：容器弹入 + 扇段依次画出 + 图例滑入 + 中心总数从 0 滚动到实际值
    if (box) { box.classList.remove('anim'); void box.offsetWidth; box.classList.add('anim'); }
    legend.classList.remove('anim'); void legend.offsetWidth; legend.classList.add('anim');
    const segs = svg.querySelectorAll('.donut-seg');
    const apply = () => segs.forEach(el => {
      const idx = el.dataset.seg;
      if (targets[idx] != null) el.setAttribute('stroke-dasharray', `${targets[idx].toFixed(1)} ${C.toFixed(1)}`);
    });
    requestAnimationFrame(() => requestAnimationFrame(apply));
    if (total > 0) {
      const t0 = performance.now(), dur = 900;
      const step = now => {
        const p = Math.max(0, Math.min(1, (now - t0) / dur));
        const e = 1 - Math.pow(1 - p, 3);
        centerEl.textContent = fmtCompact(Math.max(0, Math.round(total * e)));
        if (p < 1) requestAnimationFrame(step); else centerEl.textContent = fmtCompact(total);
      };
      centerEl.textContent = fmtCompact(0);
      requestAnimationFrame(step);
    } else centerEl.textContent = '—';
  } else {
    if (box) box.classList.remove('anim');
    legend.classList.remove('anim');
    centerEl.textContent = total ? fmtCompact(total) : '—';
  }
}

function shortHost(h) {
  const d = state.devices.find(x => (x.key || x.host) === h || x.host === h);
  return d && d.alias ? d.alias : (h || '—');
}

function renderDeviceRank(top) {
  const box = $('#deviceRank');
  if (!box) return;
  const list = (top || []).slice(0, 8);
  if (!list.length) { box.innerHTML = '<div class="empty"><b>还没有设备上报</b>设备发送日志后这里会显示排行</div>'; return; }
  const max = Math.max(1, list[0].n);
  box.innerHTML = list.map((h, i) => `
    <div class="rank-row">
      <span class="rank-ico">${i + 1}</span>
      <div class="rank-main">
        <div class="rank-name"><span style="color:var(--txt);font-family:var(--sans);font-size:12px">${esc(shortHost(h.host))}<span style="font-family:var(--mono);margin-left:6px;color:var(--dim-2);font-size:10px">${esc(h.ip || '')}</span></span><span>${(h.n / max * 100).toFixed(0)}%</span></div>
        <div class="rank-bar"><i style="width:${Math.max(6, h.n / max * 100).toFixed(1)}%"></i></div>
      </div>
      <span class="rank-val">${fmtInt(h.n)}</span>
    </div>`).join('');
}

function renderSourceRank(list) {
  const box = $('#sourceRank');
  if (!box) return;
  const arr = (list || []).filter(x => (x.n || 0) > 0 || (x.dropped || 0) > 0).slice(0, 8);
  if (!arr.length) { box.innerHTML = '<div class="empty">最近 5 分钟没有日志入库</div>'; return; }
  const max = Math.max(1, ...arr.map(x => (x.n || 0) + (x.dropped || 0)));
  box.innerHTML = arr.map((h, i) => {
    const total = (h.n || 0) + (h.dropped || 0);
    return `<div class="rank-row">
      <span class="rank-ico">${i + 1}</span>
      <div class="rank-main">
        <div class="rank-name"><span style="color:var(--txt);font-family:var(--sans);font-size:12px">${esc(shortHost(h.host || h.ip))}<span style="font-family:var(--mono);margin-left:6px;color:var(--dim-2);font-size:10px">${esc(h.ip || '')}</span></span><span>${(total / max * 100).toFixed(0)}%</span></div>
        <div class="rank-bar"><i style="width:${Math.max(6, total / max * 100).toFixed(1)}%"></i></div>
      </div>
      <span class="rank-val">${fmtInt(h.n || 0)}${h.dropped ? `<span class="drop-tag">丢 ${fmtInt(h.dropped)}</span>` : ''}</span>
    </div>`;
  }).join('');
}

function renderAlertMini(recent) {
  const box = $('#alertMini');
  if (!box) return;
  const list = (recent || []).slice(0, 5);
  if (!list.length) { box.innerHTML = '<div class="empty">没有异常记录</div>'; return; }
  box.innerHTML = list.map(e => {
    const tone = e.severity <= 3 ? 'err' : e.severity === 4 ? 'warn' : 'info';
    return `<div class="alert-mini-row"><i class="dot ${tone}"></i>
      <div><b>${esc(shortHost(e.host || e.ip))}${e.app ? ' · ' + esc(e.app) : ''}</b><p title="${esc(e.msg)}">${esc(e.msg)}</p></div>
      <span class="t">${fmtRel(e.ts)}</span>
    </div>`;
  }).join('');
}

async function loadOverview(first) {
  clearInterval(state.overviewTimer);
  try {
    const o = await api('overview');
    $('#heroGreet').textContent = greeting();
    $('#heroLast24').textContent = fmtInt(o.last24);
    $('#heroTime').textContent = '刚刚';
    $('#ovRate').textContent = o.rate.toFixed(1) + ' /s';
    $('#ovTotal').textContent = fmtInt(o.total);

    $('#stToday').textContent = fmtInt(o.today);
    $('#stTodayDelta').textContent = '累计';
    $('#stTodayTip').textContent = o.total ? fmtInt(o.total) + ' 条' : '还没有日志';
    $('#stHosts').textContent = fmtInt(o.hosts);
    $('#stHostsTip').textContent = o.hosts ? '自动发现' : '等待上报';
    $('#stLast24').textContent = fmtInt(o.last24);
    $('#stRate').textContent = o.rate.toFixed(1);
    $('#stSize').textContent = fmtSize(o.db_size_mb);
    const pct = o.max_db_mb > 0 ? Math.min(100, o.db_size_mb / o.max_db_mb * 100) : 0;
    $('#stPct').textContent = pct.toFixed(pct < 10 ? 1 : 0) + '%';
    $('#stRetention').textContent = `保留 ${o.retention_days} 天 · 上限 ${fmtSize(o.max_db_mb)}`;

    $('#sideLiveRate').textContent = o.rate.toFixed(o.rate < 10 ? 1 : 0) + '/s';
    $('#sideStorageText').textContent = `${fmtSize(o.db_size_mb)} / ${fmtSize(o.max_db_mb)}`;
    $('#sideStorageBar').style.width = Math.max(0, Math.min(100, pct)).toFixed(1) + '%';
    $('#sideStorageKeep').textContent = `保留 ${o.retention_days} 天`;

    $('#trendSub').textContent = '按小时聚合 · 近 24 小时';
    renderTrend(o.buckets || []);
    renderDonut(o.severity || {}, !!first);
    renderDeviceRank(o.top_hosts || []);
    renderAlertMini(o.recent || []);
    renderSourceRank(o.top_sources || []);
    const dw = $('#diskWarn');
    if (dw) {
      if (o.disk_low) {
        dw.style.display = 'flex';
        $('#diskWarnText').textContent = `数据盘可用空间仅 ${fmtSize(o.disk_free_mb)}，低于告警线 ${o.disk_warn_mb} MB；系统会自动清理最旧日志并记录「磁盘空间不足」告警，请尽快检查 NAS 存储空间或调整保留策略。`;
      } else dw.style.display = 'none';
    }
  } catch (e) {
    toast('加载概览失败：' + e.message, true);
  }
  state.overviewTimer = setInterval(() => { if (state.view === 'overview' && !document.hidden) loadOverview(false); }, 15000);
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
      const host = wrap.closest('.card');
      if (host) host.classList.add('combo-open-host');
    },
    close() {
      wrap.classList.remove('open');
      const host = wrap.closest('.card');
      if (host) host.classList.remove('combo-open-host');
    },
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
  if ($('#sideDevCount')) $('#sideDevCount').textContent = state.devices.length;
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
  const s1 = $('#liveHost'), s2 = $('#sHost');
  if (s1) { const v1 = s1.value; s1.innerHTML = opts; s1.value = v1; }
  if (s2) { const v2 = s2.value; s2.innerHTML = opts; s2.value = v2; }
  if (combos.repScope) combos.repScope.setItems([{ value: '', label: '全部设备（不限制）' }].concat(all), combos.repScope.values());
}

function devByKey(key) {
  return state.devices.find(d => (d.key || d.host) === key || d.host === key);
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

function liveRowHtml(e) {
  const s = Math.max(0, Math.min(7, e.severity | 0));
  return `<div class="live-row s${s}">
    <span class="t">${fmtTime(e.ts, false)}</span>
    <span class="host" title="${esc(e.ip || '')}">${esc(e.host || e.ip || '—')}</span>
    <span class="sev s${s}" title="${SEV[s]}">${SEV_SHORT[s]}</span>
    <span class="tag" title="${esc(e.app || '')}">${esc(e.app || '—')}</span>
    <span class="msg">${esc(e.msg || '')}</span>
  </div>`;
}

function updateLiveCount() {
  const el = $('#liveCount');
  if (el) el.textContent = `已接收 ${state.liveCount} 条`;
}

async function startLive() {
  stopLive();
  const feed = $('#liveFeed');
  feed.innerHTML = '';
  state.liveCount = 0;
  updateLiveCount();
  const qs = liveQS();
  // 先铺一层最近的日志，避免白屏
  try {
    const r = await api('logs?range=1h&limit=80&' + qs);
    const rows = r.logs || [];
    feed.innerHTML = rows.map(liveRowHtml).join('');
    state.liveCount = rows.length;
    if (rows.length) {
      const maxId = rows.reduce((m, x) => Math.max(m, Number(x.id) || 0), 0);
      state.lastLiveId = Math.max(state.lastLiveId, maxId);
    }
    updateLiveCount();
  } catch (e) { /* 忽略 */ }
  if (state.livePaused) return;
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
    if (!got && !state.livePaused) startPolling(qs);
  };
}

function startPolling(qs) {
  stopPolling();
  state.pollTimer = setInterval(async () => {
    if (state.livePaused) return;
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
  const feed = $('#liveFeed');
  if (!feed) return;
  feed.insertAdjacentHTML('afterbegin', liveRowHtml(e));
  state.liveCount++;
  while (feed.children.length > 600) feed.lastElementChild.remove();
  updateLiveCount();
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

function logDevInfo(e) {
  const key = e.host || e.ip || '';
  const d = state.devices.find(x => (x.key || x.host) === key || x.host === e.host || (x.ip && x.ip === e.ip));
  const name = d ? (d.alias || d.host) : (e.host || e.ip || '—');
  return { name, key: d ? (d.key || d.host) : key, muted: !!(d && d.muted) };
}

function logDetailHtml(e) {
  const dv = logDevInfo(e);
  const rawText = `时间：${new Date(e.ts).toLocaleString('zh-CN')}\n主机：${e.host || '—'}    IP：${e.ip || '—'}\n程序：${e.app || '—'}\n级别：${SEV[e.severity] || e.severity}    设施：${FAC[e.facility] || e.facility}    通道：${e.proto || '—'}\n\n${e.msg || ''}${e.raw ? '\n\n原始报文：\n' + e.raw : ''}`;
  return `<div class="log-detail">
    <div class="log-detail-grid">
      <div class="log-kv">设备<b>${esc(dv.name)}（${esc(e.host || '—')}）</b></div>
      <div class="log-kv">来源 IP<b>${esc(e.ip || '—')}</b></div>
      <div class="log-kv">程序<b>${esc(e.app || '—')}</b></div>
      <div class="log-kv">级别 / 通道<b>${esc(SEV[e.severity] || e.severity || '—')} / ${esc(e.proto || '—')}</b></div>
    </div>
    <pre class="log-raw"></pre>
    <div class="log-detail-actions">
      <button class="btn ghost sm" data-act="copy-log" type="button">复制原文</button>
      <button class="btn ghost sm" data-act="ctx-log" type="button">上下文 ±${state.ctxWindow} 秒</button>
      <button class="btn sm" data-act="ask-log" type="button">✦ 问 AI 这条日志</button>
    </div>
  </div>`;
}

async function doSearch(reset) {
  if (reset) {
    state.searchOffset = 0;
    state.openedLogId = null;
    state.searchQS = searchQS();
    $('#searchList').innerHTML = '<div class="empty" style="padding:34px 12px">正在检索…</div>';
  }
  const qs = state.searchQS + '&limit=100&offset=' + state.searchOffset;
  try {
    const r = await api('logs?' + qs);
    const list = $('#searchList');
    if (reset) list.innerHTML = '';
    if (!r.logs || !r.logs.length) {
      if (reset) list.innerHTML = `<div class="empty"><b>没有匹配的日志</b>换个关键词、设备或放宽时间范围试试</div>`;
      $('#sMore').style.display = 'none';
      if (reset) $('#searchCount').textContent = '共 0 条结果';
      return;
    }
    const q = $('#sQ').value.trim();
    const frag = document.createDocumentFragment();
    for (const e of r.logs) {
      const dv = logDevInfo(e);
      const row = document.createElement('div');
      row.className = 'log-row';
      row.dataset.logId = String(e.id || '');
      row.innerHTML = `<div class="time">${fmtTime(e.ts, true)}</div>
        <div class="dev"><i class="dot ${dv.muted ? 'off' : 'ok'}"></i><span title="${esc(e.ip || '')}">${esc(dv.name)}</span></div>
        <div>${sevBadge(e.severity)}</div>
        <div class="msg">${highlight(e.msg, q)}</div>
        <div class="chev">›</div>`;
      row.addEventListener('click', ev => {
        if (ev.target.closest('.log-detail')) return;
        const wasOpen = row.classList.contains('open');
        $$('#searchList .log-row.open').forEach(x => {
          x.classList.remove('open');
          const d = x.querySelector('.log-detail');
          if (d) d.remove();
        });
        if (wasOpen) { state.openedLogId = null; return; }
        state.openedLogId = e.id;
        row.insertAdjacentHTML('beforeend', logDetailHtml(e));
        row.classList.add('open');
        const det = row.querySelector('.log-detail');
        if (det) {
          const pre = det.querySelector('.log-raw');
          if (pre) pre.textContent = `时间：${new Date(e.ts).toLocaleString('zh-CN')}\n主机：${e.host || '—'}    IP：${e.ip || '—'}\n程序：${e.app || '—'}\n级别：${SEV[e.severity] || e.severity}    设施：${FAC[e.facility] || e.facility}    通道：${e.proto || '—'}\n\n${e.msg || ''}${e.raw ? '\n\n原始报文：\n' + e.raw : ''}`;
          const cp = det.querySelector('[data-act="copy-log"]');
          if (cp) cp.onclick = ev2 => {
            ev2.stopPropagation();
            const txt = pre ? pre.textContent : '';
            if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(txt).then(() => toast('已复制原始日志')).catch(() => toast('复制失败，请手动选择文本复制', true));
            else toast('当前环境不支持自动复制，请手动选择复制', true);
          };
          const ask = det.querySelector('[data-act="ask-log"]');
          if (ask) ask.onclick = ev2 => {
            ev2.stopPropagation();
            openAIChat({ logs: [e], question: '请分析这条日志报错的原因，并给出排查与处理建议。' });
          };
          const ctxBtn = det.querySelector('[data-act="ctx-log"]');
          if (ctxBtn) ctxBtn.onclick = ev2 => { ev2.stopPropagation(); showLogContext(det, e); };
        }
      });
      frag.appendChild(row);
    }
    list.appendChild(frag);
    state.searchOffset += r.logs.length;
    const shown = state.searchOffset;
    const qLabel = q ? ` · 关键词「${q}」` : '';
    $('#searchCount').textContent = `已显示 ${fmtInt(shown)} 条${r.has_more ? '（还有更多）' : ''}${qLabel}`;
    $('#sMore').style.display = r.has_more ? '' : 'none';
  } catch (e) {
    toast('搜索失败：' + e.message, true);
    if (reset) $('#searchList').innerHTML = `<div class="empty">${esc(e.message)}</div>`;
  }
}

/* ---------------- 检索体验：上下文 / 分组统计 / 保存查询 ---------------- */

async function showLogContext(det, e) {
  const old = det.querySelector('.log-ctx');
  if (old) { old.remove(); return; }
  const box = document.createElement('div');
  box.className = 'log-ctx';
  box.innerHTML = '<div class="dim" style="font-size:11px;padding:4px 6px">加载上下文…</div>';
  det.appendChild(box);
  try {
    const r = await api(`logs/context?id=${encodeURIComponent(e.id)}&window=${state.ctxWindow}`);
    const logs = r.logs || [];
    box.innerHTML = `<div class="dim" style="font-size:11px;padding:2px 6px 6px">±${r.window} 秒内共 ${logs.length} 条（当前行高亮）</div>` +
      logs.map(l => `<div class="log-ctx-row${l.id === e.id ? ' cur' : ''}">
        <span>${fmtTime(l.ts, true)}</span>
        <span title="${esc(l.ip || '')}">${esc(shortHost(l.host || l.ip))}</span>
        <span>${sevBadge(l.severity)}</span>
        <span title="${esc(l.msg || '')}" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(l.msg || '')}</span>
      </div>`).join('');
  } catch (err) {
    box.innerHTML = `<div class="dim" style="font-size:11px;padding:4px 6px">加载上下文失败：${esc(err.message)}</div>`;
  }
}

async function openGroupsModal() {
  try {
    const r = await api('logs/groups?' + searchQS());
    const apps = r.apps || [], facs = r.facilities || [];
    const row = (name, n, max) => `<div class="grp-row"><span style="min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(name)}</span><b style="font-family:var(--mono)">${fmtInt(n)}</b></div>`;
    const maxA = Math.max(1, ...apps.map(x => x.n || 0));
    const maxF = Math.max(1, ...facs.map(x => x.n || 0));
    $('#modal').className = 'modal wide';
    $('#modal').innerHTML = `
      <div style="display:flex;align-items:flex-start;gap:10px">
        <div style="flex:1;min-width:0"><h3>分组统计</h3><div class="sub">当前筛选条件下按程序（app）与设施（facility）计数，Top 30</div></div>
        <button class="modal-close" id="grpClose" type="button" aria-label="关闭">×</button>
      </div>
      <div class="grp-grid" style="margin-top:12px">
        <div><div class="dim" style="font-size:11px;margin-bottom:4px">按程序（app）</div>${apps.length ? apps.map(x => row(x.name, x.n, maxA)).join('') : '<div class="empty">没有数据</div>'}</div>
        <div><div class="dim" style="font-size:11px;margin-bottom:4px">按设施（facility）</div>${facs.length ? facs.map(x => row(x.name, x.n, maxF)).join('') : '<div class="empty">没有数据</div>'}</div>
      </div>
      <div class="actions"><button class="btn ghost" id="grpClose2" type="button">关闭</button></div>`;
    showMaskEl($('#mask'));
    $('#grpClose').onclick = closeModal;
    $('#grpClose2').onclick = closeModal;
  } catch (e) { toast('分组统计失败：' + e.message, true); }
}

const SAVED_Q_KEY = 'fnlogs-saved-queries';

function loadSavedQueries() {
  try {
    const arr = JSON.parse(localStorage.getItem(SAVED_Q_KEY) || '[]');
    state.savedQueries = Array.isArray(arr) ? arr.filter(x => x && x.name) : [];
  } catch (e) { state.savedQueries = []; }
  renderSavedQueries();
}
function persistSavedQueries() {
  try { localStorage.setItem(SAVED_Q_KEY, JSON.stringify(state.savedQueries)); } catch (e) { /* ignore */ }
  renderSavedQueries();
}
function renderSavedQueries() {
  const sel = $('#savedSel');
  if (!sel) return;
  const cur = sel.value;
  sel.innerHTML = '<option value="">已保存查询…</option>' + state.savedQueries.map((q, i) =>
    `<option value="${i}">${esc(q.name)}</option>`).join('');
  if (cur && state.savedQueries[Number(cur)]) sel.value = cur;
}
function applySavedQuery(q) {
  if (!q) return;
  state.range = q.range || '24h';
  $$('#rangeSeg button').forEach(b => b.classList.toggle('on', b.dataset.range === state.range));
  if ($('#sHost')) $('#sHost').value = q.host || '';
  if ($('#sSev')) $('#sSev').value = q.sev || '';
  if ($('#sQ')) $('#sQ').value = q.q || '';
  if ($('#sRegex')) $('#sRegex').checked = !!q.regex;
  doSearch(true);
}

/* ---------------- 设备 ---------------- */

const DEV_ICON_DEFS = [
  { id: 'router', name: '路由器', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect x="3" y="10" width="18" height="7" rx="2"/><path d="M7 10V7M17 10V7M7 17v3M17 17v3" stroke-linecap="round"/><circle cx="7.5" cy="13.5" r=".8" fill="currentColor"/><circle cx="11" cy="13.5" r=".8" fill="currentColor"/></svg>' },
  { id: 'wifi', name: '无线 AP', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M3.5 9a12 12 0 0 1 17 0M6.5 12.2a7.5 7.5 0 0 1 11 0M9.5 15.3a3.4 3.4 0 0 1 5 0" stroke-linecap="round"/><circle cx="12" cy="18.4" r="1.1" fill="currentColor"/></svg>' },
  { id: 'switch', name: '交换机', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect x="2.5" y="7" width="19" height="10" rx="2"/><path d="M7 10v4M11 10v4M15 10v4M19 10v4" stroke-linecap="round"/></svg>' },
  { id: 'nas', name: 'NAS', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect x="4" y="3" width="16" height="18" rx="2"/><path d="M8 7h8M8 11h8M8 15h4" stroke-linecap="round"/><circle cx="16.5" cy="15.5" r="1" fill="currentColor"/></svg>' },
  { id: 'nvr', name: 'NVR', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect x="3" y="4" width="18" height="11" rx="2"/><path d="M8 20h8M12 15v5M7 9l2.2 2.4L11.5 8l2.3 3 2.2-2" stroke-linecap="round" stroke-linejoin="round"/></svg>' },
  { id: 'camera', name: '摄像头', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M4 8h11a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H4z" stroke-linejoin="round"/><path d="m17 11 4-2v6l-4-2M7 16v3" stroke-linecap="round" stroke-linejoin="round"/><circle cx="9" cy="12" r="1.8"/></svg>' },
  { id: 'server', name: '服务器', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect x="3" y="3.5" width="18" height="7" rx="2"/><rect x="3" y="13.5" width="18" height="7" rx="2"/><circle cx="7" cy="7" r=".9" fill="currentColor"/><circle cx="7" cy="17" r=".9" fill="currentColor"/><path d="M11 7h6M11 17h6" stroke-linecap="round"/></svg>' },
  { id: 'printer', name: '打印机', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M6 9V3.5h12V9" stroke-linejoin="round"/><rect x="3" y="9" width="18" height="8.5" rx="2"/><path d="M7 14h10v6H7z" stroke-linejoin="round"/><circle cx="17.4" cy="11.8" r=".8" fill="currentColor"/></svg>' },
  { id: 'pc', name: '电脑', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4" stroke-linecap="round"/></svg>' },
  { id: 'phone', name: '手机', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><rect x="7" y="2.5" width="10" height="19" rx="2.5"/><path d="M10.5 18.3h3" stroke-linecap="round"/></svg>' },
  { id: 'iot', name: '智能家居', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M3.5 10.5 12 3.5l8.5 7" stroke-linecap="round" stroke-linejoin="round"/><path d="M5.5 9.5V20h13V9.5" stroke-linejoin="round"/><path d="M10 20v-5.5h4V20" stroke-linejoin="round"/></svg>' },
  { id: 'shield', name: '安全设备', svg: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M12 3 4.5 6v5.5c0 4.4 3.1 7.7 7.5 9.5 4.4-1.8 7.5-5.1 7.5-9.5V6L12 3Z" stroke-linejoin="round"/><path d="m9 12 2.2 2.2L15.2 10" stroke-linecap="round" stroke-linejoin="round"/></svg>' },
];
const DEV_ICON_SVG = Object.fromEntries(DEV_ICON_DEFS.map(d => [d.id, d.svg]));
const DEV_ICONS = DEV_ICON_DEFS.map(d => d.svg); // 未指定图标时按顺序轮换
function guessDeviceIcon(d) {
  const t = `${(d && d.alias) || ''} ${(d && d.host) || ''}`.toLowerCase();
  if (/print|打印机|打印/.test(t)) return 'printer';
  if (/cam|摄像|监控头|门铃|doorbell/.test(t)) return 'camera';
  if (/nvr|录像|硬盘录像/.test(t)) return 'nvr';
  if (/nas|fnos|存储|群晖|威联通/.test(t)) return 'nas';
  if (/\bap\b|\bap-|wifi|wi-fi|wlan|无线|路由.*(ap|wifi)|mesh|repeater|中继/.test(t)) return 'wifi';
  if (/switch|\bsw\b|\bsw-|交换/.test(t)) return 'switch';
  if (/router|\brt\b|\brt-|网关|gateway|\bgw\b|光猫|modem/.test(t)) return 'router';
  if (/phone|手机|ipad|平板/.test(t)) return 'phone';
  if (/server|服务器|主机|ubuntu|debian|linux|esxi|pve/.test(t)) return 'server';
  if (/iot|智能|传感器|插座|温湿度|homeassistant|ha\b/.test(t)) return 'iot';
  return '';
}
function deviceIconHtml(d, idx) {
  const ic = String((d && d.icon) || '');
  if (ic.startsWith('data:image/')) return `<img src="${esc(ic)}" alt="">`;
  if (ic.startsWith('builtin:')) {
    const svg = DEV_ICON_SVG[ic.slice(8)];
    if (svg) return svg;
  }
  const guess = guessDeviceIcon(d);
  if (guess && DEV_ICON_SVG[guess]) return DEV_ICON_SVG[guess];
  return DEV_ICONS[idx % DEV_ICONS.length];
}
function resizeIconFile(file) {
  return new Promise((resolve, reject) => {
    if (!file || !/^image\//.test(file.type || '')) { reject(new Error('请选择图片文件（PNG / JPG / WebP）')); return; }
    if (file.size > 8 * 1024 * 1024) { reject(new Error('图片过大，请选择 8MB 以内的图片')); return; }
    const img = new Image();
    const url = URL.createObjectURL(file);
    img.onload = () => {
      try {
        const S = 96;
        const cv = document.createElement('canvas');
        cv.width = S; cv.height = S;
        const ctx = cv.getContext('2d');
        const w = img.naturalWidth || img.width, h = img.naturalHeight || img.height;
        const side = Math.min(w, h);
        ctx.imageSmoothingEnabled = true;
        ctx.imageSmoothingQuality = 'high';
        ctx.drawImage(img, (w - side) / 2, (h - side) / 2, side, side, 0, 0, S, S);
        let out = cv.toDataURL('image/png');
        if (out.length > 150000) out = cv.toDataURL('image/jpeg', 0.86);
        URL.revokeObjectURL(url);
        if (out.length > 260000) reject(new Error('图片压缩后仍然过大，请换一张更小的图片'));
        else resolve(out);
      } catch (e) {
        URL.revokeObjectURL(url);
        reject(e);
      }
    };
    img.onerror = () => { URL.revokeObjectURL(url); reject(new Error('无法解析这张图片')); };
    img.src = url;
  });
}
const DEV_PALETTE = [
  ['var(--accent)', 'var(--accent-soft)', 'rgba(91,157,255,.17)'],
  ['var(--accent-2)', 'var(--teal-soft)', 'rgba(45,212,191,.16)'],
  ['var(--accent-3)', 'rgba(167,139,250,.13)', 'rgba(167,139,250,.16)'],
  ['var(--good)', 'rgba(52,211,153,.11)', 'rgba(52,211,153,.14)'],
  ['var(--warn)', 'rgba(245,184,74,.12)', 'rgba(245,184,74,.16)'],
  ['var(--dim)', 'rgba(126,143,168,.12)', 'rgba(126,143,168,.12)'],
];
const DEV_SPARKS = [
  'M2 22 12 18 20 21 30 12 40 15 52 8 62 11 80 4',
  'M2 20 12 17 22 19 32 13 44 16 54 9 66 12 80 7',
  'M2 24 12 21 24 23 34 16 44 18 54 9 66 14 78 10',
  'M2 18 14 20 24 15 34 17 44 10 56 12 68 8 80 9',
  'M2 14 12 18 24 12 34 20 44 15 56 21 68 17 80 22',
  'M2 8 14 10 24 13 34 12 44 16 54 18 66 20 78 22',
];

function renderDevices() {
  const grid = $('#deviceGrid');
  if (!grid) return;
  const list = state.devices || [];
  const now = Date.now();
  const active = list.filter(d => d.last_ts && now - d.last_ts < 5 * 60 * 1000).length;
  const muted = list.filter(d => d.muted).length;
  const totalN = list.reduce((a, d) => a + (Number(d.n) || 0), 0);
  $('#devSummary').innerHTML = `
    <span class="summary-chip"><i class="dot ok"></i><b>${active}</b> 台最近 5 分钟有上报</span>
    <span class="summary-chip"><i class="dot warn"></i><b>${muted}</b> 台已静音</span>
    <span class="summary-chip"><i class="dot"></i>共 <b>${list.length}</b> 台设备 · 累计 <b>${fmtInt(totalN)}</b> 条日志</span>`;
  if (!list.length) {
    grid.innerHTML = `<div class="card" style="grid-column:1/-1"><div class="empty"><b>还没有设备</b>按「设置 → 设备接入」把设备指向这台 NAS 即可自动发现</div></div>`;
    return;
  }
  grid.innerHTML = list.map((d, i) => {
    const pal = DEV_PALETTE[i % DEV_PALETTE.length];
    const ico = deviceIconHtml(d, i);
    const spark = DEV_SPARKS[i % DEV_SPARKS.length];
    const recent = d.last_ts && now - d.last_ts < 5 * 60 * 1000;
    const tone = d.muted ? 'off' : recent ? 'ok' : 'warn';
    const statusText = d.muted ? '已静音' : recent ? '活跃' : '安静';
    const key = d.key || d.host || '';
    return `<div class="card hover device-card" style="--dev-c:${pal[0]};--dev-soft:${pal[1]};--dev-glow:${pal[2]}">
      <i class="glow"></i>
      <div class="device-top">
        <button type="button" class="device-icon" data-act="alias" data-key="${esc(key)}" title="点击更换图标 / 编辑设备">${ico}</button>
        <div class="device-name"><b>${esc(d.alias || d.host || d.ip)}${d.muted ? '<span class="muted-tag">静音</span>' : ''}</b><span>${esc(d.host || '')}${d.ip ? ' · ' + esc(d.ip) : ''}</span></div>
        <span class="device-status"><i class="dot ${tone}"></i>${statusText}</span>
      </div>
      <div class="device-stats">
        <div class="cell">累计日志<b>${fmtInt(d.n)}</b></div>
        <div class="cell">最近上报<b>${d.last_ts ? fmtRel(d.last_ts) : '—'}</b></div>
        <svg class="device-spark" viewBox="0 0 84 30"><path d="${spark}"/></svg>
      </div>
      <div class="device-foot">
        <span class="last" title="${d.note ? esc(d.note) : ''}">${d.first_ts ? '首次 ' + fmtTime(d.first_ts, true) : '尚未上报'}${d.note ? ' · ' + esc(d.note) : ''}</span>
        <button class="btn ghost sm" data-act="logs" data-key="${esc(key)}" type="button">查看</button>
        <button class="btn sm" data-act="ai" data-key="${esc(key)}" type="button">✦ 问 AI</button>
      </div>
      <div class="device-actions">
        <button class="btn" data-act="alias" data-key="${esc(key)}" type="button">编辑</button>
        <button class="btn" data-act="download" data-key="${esc(key)}" type="button">下载</button>
        <button class="btn" data-act="mute" data-key="${esc(key)}" type="button">${d.muted ? '取消静音' : '静音'}</button>
        <button class="btn del" data-act="del" data-key="${esc(key)}" type="button">删除</button>
      </div>
    </div>`;
  }).join('');
}

async function loadDevices() {
  try {
    const d = await api('devices');
    state.devices = d.devices || [];
    if ($('#sideDevCount')) $('#sideDevCount').textContent = state.devices.length;
    renderDevices();
    refreshDeviceOptions();
  } catch (e) { toast('加载设备失败：' + e.message, true); }
}

function openDeviceEdit(dev) {
  let selected = String(dev.icon || '');
  const key = dev.key || dev.host;
  $('#modal').className = 'modal';
  $('#modal').innerHTML = `
    <h3>编辑设备</h3>
    <div class="sub">${esc(dev.host || '')}${dev.ip ? ' · ' + esc(dev.ip) : ''} · 修改别名、备注与设备图标</div>
    <div class="form-rows">
      <div class="row2">
        <label class="fld"><span>别名（留空则显示主机名）</span><input type="text" id="dvAlias" value="${esc(dev.alias || '')}" placeholder="例如：路由器 / 车库摄像头" autocomplete="off"></label>
        <label class="fld"><span>备注</span><input type="text" id="dvNote" value="${esc(dev.note || '')}" placeholder="可选" autocomplete="off"></label>
      </div>
      <label class="fld"><span>设备沉默告警阈值（分钟：0=用全局设置，-1=该设备不告警，>0=自定义）</span>
        <input type="number" id="dvSilence" min="-1" max="10080" value="${Number(dev.silence_min) || 0}" style="max-width:180px">
      </label>
      <div class="fld"><span>设备图标（内置图标，或上传一张自己的图片；仅保存在本机数据库）</span>
        <div class="icon-picker" id="dvIcons">
          <button type="button" class="icon-opt icon-auto" data-ic="" title="自动：按设备顺序轮换默认图标"><span class="icon-prev">A</span><small>自动</small></button>
          ${DEV_ICON_DEFS.map(it => `<button type="button" class="icon-opt" data-ic="builtin:${it.id}" title="${esc(it.name)}"><span class="icon-prev">${it.svg}</span><small>${esc(it.name)}</small></button>`).join('')}
          <label class="icon-opt icon-upload" title="上传图片作为图标（自动裁成正方形并压缩）">
            <input type="file" id="dvIconFile" accept="image/png,image/jpeg,image/webp,image/gif" style="display:none">
            <span class="icon-prev" id="dvIconUpPrev">＋</span><small>上传图片</small>
          </label>
        </div>
        <div class="icon-pick-hint" id="dvIconHint"></div>
      </div>
    </div>
    <div class="actions">
      <button class="btn ghost" id="dvCancel" type="button">取消</button>
      <button class="btn" id="dvSave" type="button">保存</button>
    </div>`;
  showMaskEl($('#mask'));
  const iconsBox = $('#dvIcons');
  const up = iconsBox.querySelector('.icon-upload');
  const syncSel = () => {
    const isUpload = selected.startsWith('data:image/');
    iconsBox.querySelectorAll('.icon-opt[data-ic]').forEach(el => el.classList.toggle('on', !isUpload && el.dataset.ic === selected));
    up.classList.toggle('on', isUpload);
    const prev = $('#dvIconUpPrev');
    if (isUpload) prev.innerHTML = `<img src="${esc(selected)}" alt="">`; else prev.textContent = '＋';
    const hint = $('#dvIconHint');
    if (isUpload) hint.textContent = '已选择上传的图片作为图标（保存后生效）';
    else if (selected.startsWith('builtin:')) {
      const d = DEV_ICON_DEFS.find(x => 'builtin:' + x.id === selected);
      hint.textContent = '已选择内置图标：' + (d ? d.name : selected.slice(8));
    } else hint.textContent = '自动：未指定图标时按设备顺序轮换默认图标';
  };
  syncSel();
  iconsBox.addEventListener('click', ev => {
    const b = ev.target.closest('.icon-opt[data-ic]');
    if (!b) return;
    selected = b.dataset.ic || '';
    syncSel();
  });
  $('#dvIconFile').onchange = async ev => {
    const f = ev.target.files && ev.target.files[0];
    if (!f) return;
    try {
      selected = await resizeIconFile(f);
      syncSel();
      toast('图片已处理为 96×96 图标，保存后生效');
    } catch (err) {
      toast(err.message || '图片处理失败', true);
    }
    ev.target.value = '';
  };
  $('#dvCancel').onclick = closeModal;
  $('#dvSave').onclick = async () => {
    const btn = $('#dvSave');
    btn.disabled = true; btn.textContent = '保存中…';
    try {
      await api('devices', {
        key: key,
        alias: $('#dvAlias').value.trim(),
        note: $('#dvNote').value.trim(),
        muted: !!dev.muted,
        icon: selected,
        silence_min: Number($('#dvSilence').value) || 0,
      });
      closeModal();
      toast('设备已保存');
      loadDevices();
      refreshDeviceOptions();
    } catch (e) {
      toast('保存失败：' + e.message, true);
      btn.disabled = false; btn.textContent = '保存';
    }
  };
}

async function onDeviceAction(ev) {
  const btn = ev.target.closest('button[data-act]');
  if (!btn) return;
  const key = btn.dataset.key;
  const dev = devByKey(key);
  if (!dev) return;
  const act = btn.dataset.act;
  const realKey = dev.key || dev.host;
  if (act === 'logs') {
    showView('search');
    $('#sHost').value = realKey;
    if ($('#sHost').value !== realKey) $('#sHost').value = '';
    $('#sQ').value = '';
    state.range = '24h';
    $$('#rangeSeg button').forEach(b => b.classList.toggle('on', b.dataset.range === '24h'));
    doSearch(true);
  } else if (act === 'ai') {
    openAIChat({ device: realKey });
  } else if (act === 'download') {
    openDownload({
      title: '下载日志',
      sub: (dev.alias || dev.host) + (dev.ip ? ' · ' + dev.ip : ''),
      devKey: realKey,
      splitDefault: false,
    });
  } else if (act === 'alias') {
    openDeviceEdit(dev);
  } else if (act === 'mute') {
    try {
      await api('devices', { key: dev.key, alias: dev.alias || '', note: dev.note || '', muted: !dev.muted });
      toast(dev.muted ? '已取消静音' : '已静音（不再触发告警与推送）');
      loadDevices();
    } catch (e) { toast('操作失败：' + e.message, true); }
  } else if (act === 'del') {
    const ok = await uiConfirm(`删除设备「${dev.alias || dev.host}」${dev.ip ? '（' + dev.ip + '）' : ''}及其 ${fmtInt(dev.n)} 条日志？\n此操作不可恢复。`, '删除');
    if (!ok) return;
    try {
      const r = await api('devices?key=' + encodeURIComponent(dev.key), undefined, 'DELETE');
      toast(`已删除「${dev.alias || dev.host}」，清理 ${fmtInt(r.deleted)} 条日志`);
      loadDevices();
    } catch (e) { toast('删除失败：' + e.message, true); }
  }
}

/* ---------------- 规则 ---------------- */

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

function rulePayload(r) {
  return {
    id: r.id || 0, name: r.name, enabled: r.enabled, host: r.host || '',
    sev_max: Number(r.sev_max == null ? 7 : r.sev_max),
    facility: Number(r.facility == null ? -1 : r.facility),
    regex: !!r.regex,
    keyword: r.keyword || '',
    exclude: r.exclude || '',
    window_sec: Number(r.window_sec) || 60,
    threshold: Number(r.threshold) || 1,
    merge_sec: Number(r.merge_sec) || 60,
    cooldown: Number(r.cooldown) || 300, channel: r.channel || 'webhook', target: r.target || '',
  };
}

function renderRules(rules) {
  const box = $('#ruleList');
  if (!box) return;
  if ($('#sideRuleCount')) $('#sideRuleCount').textContent = rules.length;
  if (!rules.length) {
    box.innerHTML = `<div class="card"><div class="empty"><b>还没有告警规则</b>点击右上角「＋ 新建规则」，例如：某台设备出现 SSH 失败就推送</div></div>`;
    return;
  }
  box.innerHTML = rules.map(x => {
    const kw = (x.keyword || '').trim().split(/\s+/).filter(Boolean);
    const ex = (x.exclude || '').trim().split(/\s+/).filter(Boolean);
    return `<div class="card hover rule-card" data-rule-id="${x.id}">
      <div class="rule-head">
        <b>${esc(x.name)}</b>
        <span class="chip ${x.enabled ? 'teal' : ''}" style="margin-left:2px">${x.enabled ? '启用' : '停用'}</span>
        <label class="switch" title="${x.enabled ? '点击停用' : '点击启用'}"><input type="checkbox" data-rule-on="${x.id}"${x.enabled ? ' checked' : ''}><span></span></label>
      </div>
      <div class="rule-kw">
        ${x.regex ? '<span class="chip teal">正则</span>' : ''}
        ${(x.threshold || 1) > 1 ? `<span class="chip teal">阈值 ≥ ${x.threshold} 条 / ${x.window_sec || 60}s</span>` : ''}
        ${kw.length ? kw.map(k => `<span class="kw-tag">${esc(k)}</span>`).join('') : '<span class="chip">关键词留空 · 全部推送</span>'}
        ${ex.length ? `<span style="color:var(--dim-2);font-size:10.5px;align-self:center;margin-left:3px">排除</span>` + ex.map(k => `<span class="kw-tag ex">${esc(k)}</span>`).join('') : ''}
      </div>
      <div class="rule-desc">设备 <code>${esc(x.host || '全部设备')}</code> · 级别 ≤ <code>${SEV[x.sev_max] || x.sev_max}</code>
        ${Number(x.facility) >= 0 ? ` · 设施 <code>${esc(FAC[x.facility] || x.facility)}</code>` : ''}
        ${x.last_fire ? ` · 上次触发 ${fmtRel(x.last_fire)}（命中 ${x.last_count} 条）` : ''}</div>
      <div class="rule-meta">
        ${(x.threshold || 1) > 1 ? `<span class="chip">${x.window_sec || 60}s 内 ≥ ${x.threshold} 条</span>` : ''}
        <span class="chip">合并 ${x.merge_sec || 60}s</span>
        <span class="chip">冷却 ${Math.max(1, Math.round((x.cooldown || 300) / 60))}min</span>
        <span class="chip teal">${esc(RULE_CH_LABEL[x.channel] || x.channel)}</span>
        <span class="spacer"></span>
        <button class="btn ghost sm" data-act="edit" data-id="${x.id}" type="button">编辑</button>
        <button class="btn ghost sm" data-act="test" data-id="${x.id}" type="button">测试</button>
        <button class="btn ghost sm ai" data-act="ai" data-id="${x.id}" type="button">✦ AI</button>
        <button class="btn danger-soft sm" data-act="del" data-id="${x.id}" type="button">删除</button>
      </div>
    </div>`;
  }).join('');
}

async function loadRules() {
  try {
    const r = await api('rules');
    state.rules = r.rules || [];
    renderRules(state.rules);
  } catch (e) { toast('加载规则失败：' + e.message, true); }
}

function openRuleModal(rule) {
  const r = rule || { name: '', enabled: true, host: '', sev_max: 7, facility: -1, regex: false, keyword: '', exclude: '', window_sec: 60, threshold: 1, merge_sec: 60, cooldown: 300, channel: 'webhook', target: '' };
  const facOpts = ['<option value="-1">不限设施</option>'].concat(FAC.map((n, i) => `<option value="${i}">${i} · ${n}</option>`)).join('');
  const hostOpts = ['<option value="">全部设备</option>']
    .concat(state.devices.map(d => `<option value="${esc(d.host)}">${esc(d.alias || d.host)}</option>`)).join('');
  $('#modal').className = 'modal';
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
      <div class="row2">
        <label class="fld"><span>设施 facility（过滤用，可限定 kern / daemon / auth 等）</span>
          <select id="rmFacility">${facOpts}</select>
        </label>
        <label class="fld"><span>阈值窗口（秒；阈值 &gt; 1 时生效，同一设备窗口内命中达到条数才推送）</span>
          <input type="number" id="rmWin" value="${r.window_sec || 60}" min="1" max="3600">
        </label>
      </div>
      <div class="row2">
        <label class="fld"><span>阈值条数（1 = 命中即推送；&gt;1 = 滑动窗口内累计达到条数才推送）</span>
          <input type="number" id="rmThresh" value="${Math.max(1, Number(r.threshold) || 1)}" min="1" max="10000">
        </label>
        <label class="fld"><span>匹配模式</span>
          <label class="check" style="height:34px;border:1px solid var(--line);border-radius:10px;padding:0 10px;background:var(--card-2);display:flex"><input type="checkbox" class="ui-sw" id="rmRegex"${r.regex ? ' checked' : ''}><span>关键词 / 排除词按正则匹配（Go RE2，默认忽略大小写）</span></label>
        </label>
      </div>
      <label class="fld"><span>关键词（空格分隔 = 且，一条日志需同时包含所有词；留空 = 不过滤，可用于推送全部日志；开启正则后为一整个正则表达式）</span>
        <input type="text" id="rmKw" value="${esc(r.keyword)}" placeholder="例如：ssh 失败，或 (?i)failed password for .* from">
      </label>
      <label class="fld"><span>排除词（空格分隔，含任意一个词就不推送；开启正则后为一整个正则，匹配则排除）</span>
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
      <button class="btn ghost" id="rmCancel" type="button">取消</button>
      <button class="btn" id="rmSave" type="button">保存</button>
    </div>`;
  showMaskEl($('#mask'));
  if ($('#rmFacility')) $('#rmFacility').value = String(Number(r.facility == null ? -1 : r.facility));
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
      facility: Number($('#rmFacility').value),
      regex: $('#rmRegex').checked,
      keyword: $('#rmKw').value.trim(),
      exclude: $('#rmEx').value.trim(),
      window_sec: Number($('#rmWin').value) || 60,
      threshold: Math.max(1, Number($('#rmThresh').value) || 1),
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

function closeModal() {
  const mask = $('#mask');
  if (!mask.classList.contains('show')) return;
  hideMaskEl(mask);
  const modal = $('#modal');
  setTimeout(() => {
    if (mask.classList.contains('show')) return; // 期间又重新打开了
    modal.className = 'modal';
    modal.innerHTML = '';
  }, 200);
}

async function onRuleListEvent(ev) {
  const list = state.rules || [];
  const sw = ev.target.closest('input[data-rule-on]');
  if (sw) {
    const rule = list.find(r => String(r.id) === sw.dataset.ruleOn);
    if (!rule) return;
    try {
      await api('rules', rulePayload({ ...rule, enabled: sw.checked }));
      toast(`规则「${rule.name}」已${sw.checked ? '启用' : '停用'}`);
      loadRules();
    } catch (e) {
      sw.checked = !sw.checked;
      toast('操作失败：' + e.message, true);
    }
    return;
  }
  const btn = ev.target.closest('button[data-act]');
  if (!btn) return;
  const rule = list.find(r => String(r.id) === btn.dataset.id);
  if (!rule) return;
  const act = btn.dataset.act;
  if (act === 'del') {
    if (!(await uiConfirm('删除规则「' + rule.name + '」？', '删除'))) return;
    try {
      await api('rules?id=' + rule.id, undefined, 'DELETE');
      toast('规则已删除');
      loadRules();
    } catch (e) { toast('删除失败：' + e.message, true); }
  } else if (act === 'edit') {
    openRuleModal(rule);
  } else if (act === 'test') {
    btn.disabled = true;
    const old = btn.textContent;
    btn.textContent = '发送中…';
    try {
      const res = await api('rules/test', rule);
      toast(res.ok ? `已发送测试通知（命中 ${res.count} 条）` : '通知失败：' + (res.error || '未知错误'), !res.ok);
    } catch (e) { toast('测试失败：' + e.message, true); }
    btn.disabled = false;
    btn.textContent = old;
  } else if (act === 'ai') {
    openAIChat({ question: `请帮我分析告警规则「${rule.name}」是否合理，并给出优化建议。` });
  }
}

/* ---------------- 告警记录（含 AI 建议） ---------------- */

async function loadAlerts() {
  try {
    const r = await api('alerts?limit=80');
    state.alerts = r.alerts || [];
    const list = state.alerts;
    const box = $('#alertList');
    if (!box) return;
    box.innerHTML = list.length ? list.map(a => `
      <div class="tl-row" data-alert="${a.id}">
        <i class="dot ${a.ok ? 'warn' : 'err'} tl-ico"></i>
        <div class="tl-body">
          <div class="tl-title"><b>${esc(a.name)}</b><time>${fmtTime(a.ts, true)} · ${fmtRel(a.ts)}</time></div>
          <p title="${esc(a.message)}">${a.ok ? '' : '⚠ '}${esc(a.message)}</p>
        </div>
        <div class="tl-acts"><button class="btn ghost sm" data-alert-ai="${a.id}" type="button">${a.advice ? '查看建议' : 'AI 分析'}</button></div>
        ${a.advice ? `<div class="alert-advice md" style="display:none">${mdToHtml(a.advice)}</div>` : ''}
      </div>`).join('') : `<div class="empty"><b>还没有触发过告警</b>规则命中新日志后会在这里留下记录</div>`;
  } catch (e) { toast('加载告警失败：' + e.message, true); }
}

async function analyzeAlert(btn) {
  if ($('#cfAIEnable') && state.cfg && !$('#cfAIEnable').checked) { toast('AI 总开关已关闭，请到设置里开启', true); return; }
  const row = btn.closest('.tl-row');
  if (!row) return;
  const box = row.querySelector('.alert-advice');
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
    d.className = 'alert-advice md';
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
  if (state.cfg && $('#cfAIEnable') && !$('#cfAIEnable').checked) { toast('AI 总开关已关闭，请到设置里开启', true); return; }
  const btns = [$('#repAlerts'), $('#alertsAIAnalyze')].filter(Boolean);
  btns.forEach(b => b.disabled = true);
  toast('AI 正在分析最近告警，请稍候…');
  try {
    const r = await api('ai/analyze', { limit: 15 });
    if (r.warning) toast('AI 调用失败：' + r.warning, true);
    else toast('分析完成，已保存到报告');
    if (state.view === 'reports') loadReports();
    else loadAlerts();
    if (r.report && r.report.id) openReport(r.report.id);
  } catch (e) { toast('分析失败：' + e.message, true); }
  finally { btns.forEach(b => b.disabled = false); }
}

/* ---------------- 报告 ---------------- */

const KIND_LABEL = { daily: '日报', weekly: '周报', alert: '告警分析', device: '设备报告', manual: '报告', custom: '自定义报告' };
const repKind = kind => KIND_LABEL[kind] || kind || '报告';
const KIND_CLASS = { daily: 'daily', weekly: 'weekly', alert: 'alert', device: 'device', custom: 'custom' };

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
  return html || '<p class="dim">（无内容）</p>';
}

function mdExcerpt(md, n = 120) {
  const t = String(md || '')
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, ' ')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^#{1,6}\s+/gm, '')
    .replace(/^\s*[-*]\s+/gm, '')
    .replace(/^\s*\d+[.)]\s+/gm, '')
    .replace(/^\s*>\s?/gm, '')
    .replace(/[*_`|]/g, '')
    .replace(/\s+/g, ' ')
    .trim();
  return t.length > n ? t.slice(0, n) + '…' : t;
}

async function loadAIUsage() {
  try {
    const r = await api('ai/usage');
    const u = r.usage || {};
    if ($('#auCalls')) $('#auCalls').textContent = fmtInt(u.calls || 0);
    if ($('#auCallsTip')) $('#auCallsTip').textContent = `成功 ${fmtInt(u.ok_calls || 0)} · 失败 ${fmtInt(u.failed_calls || 0)}`;
    if ($('#auIn')) $('#auIn').textContent = fmtInt(u.prompt_tokens || 0);
    if ($('#auCache')) $('#auCache').textContent = '缓存命中 ' + fmtInt(u.cached_tokens || 0);
    if ($('#auOut')) $('#auOut').textContent = fmtInt(u.completion_tokens || 0);
    const cost = Number(u.cost_cny || 0);
    if ($('#auCost')) $('#auCost').textContent = '¥' + (cost > 0 && cost < 0.01 ? cost.toFixed(4) : cost.toFixed(2));
    if ($('#auCostTip')) $('#auCostTip').textContent = u.unpriced_calls
      ? `${u.unpriced_calls} 次调用无内置价格（未计入）`
      : '按调用时段的峰谷价估算';
    if ($('#auHint')) $('#auHint').textContent = 'DeepSeek 官方峰谷计价 · 估算' + (u.unpriced_calls ? '（部分模型无价格）' : '');
    const list = u.by_model || [];
    if ($('#auModels')) $('#auModels').innerHTML = list.length ? list.map(m => `
      <div class="au-model-row">
        <div class="nm" title="${esc(m.model)}">${esc(m.model)}</div>
        <div class="tk">${fmtInt(m.calls)} 次 · 入 ${fmtInt(m.prompt_tokens)} / 出 ${fmtInt(m.completion_tokens)}</div>
        <div class="cost">¥${(Number(m.cost_cny || 0) < 0.01 && m.cost_cny > 0 ? Number(m.cost_cny).toFixed(4) : Number(m.cost_cny || 0).toFixed(2))}</div>
      </div>`).join('') : '<div class="dim" style="font-size:11px;padding:6px 2px">还没有调用记录；点「测试连接」或生成一次报告后这里会有数据</div>';
  } catch (e) { /* 用量区静默失败，不影响报告列表 */ }
}

function renderReports(list, hintText) {
  const box = $('#repList');
  if (!box) return;
  if ($('#repHint')) $('#repHint').textContent = hintText || '';
  if (!list.length) {
    box.innerHTML = '<div class="card" style="grid-column:1/-1"><div class="empty"><b>还没有报告</b>点上方「生成日报 / 生成周报」试试；开启自动报告后会定时生成</div></div>';
    return;
  }
  box.innerHTML = list.map(x => `
    <div class="card hover report-card">
      <div class="report-top"><span class="kind-badge ${KIND_CLASS[x.kind] || 'daily'}">${esc(repKind(x.kind))}</span>${x.ai_ok ? '<span class="badge-ai">AI 分析</span>' : ''}<span style="margin-left:auto;font-size:10px;color:var(--dim-2)" title="${fmtTime(x.created, true)}">${fmtRel(x.created)}</span></div>
      <h4>${esc(x.title)}</h4>
      <p class="report-excerpt">${esc(mdExcerpt(x.content || '', 130) || (x.ai_ok ? 'AI 已分析并生成报告，点击查看详情。' : '本地统计报告，点击查看详情。'))}</p>
      <div class="report-foot"><span class="chip mono">${esc(x.model || '本地统计')}</span><span style="margin-left:auto"></span>
        <button class="btn ghost sm" data-rep-view="${x.id}" type="button">查看报告</button>
        <button class="btn ghost sm" data-rep-del="${x.id}" type="button">删除</button>
      </div>
    </div>`).join('');
}

async function loadReports() {
  refreshDeviceOptions();
  loadAIUsage();
  try {
    const r = await api('reports?limit=60');
    const sched = r.schedule || {};
    const aiTip = r.ai_ready
      ? `AI 模型：${r.model || '已配置'}${sched.enable ? ` · 自动报告：每天 ${sched.hour}:00${sched.with_ai ? '（含 AI 分析）' : ''}` : ' · 自动报告已关闭'}`
      : '未配置 AI 模型：报告只含本地统计；到「设置 → AI 分析与报告」配置后才会附带建议';
    renderReports(r.reports || [], aiTip + (sched.device_name ? ` · 日报/周报仅分析：${sched.device_name}` : ''));
  } catch (e) {
    renderReports([], '');
    $('#repList').innerHTML = `<div class="card" style="grid-column:1/-1"><div class="empty">读取报告失败：${esc(e.message)}</div></div>`;
  }
}

function closeReport() { hideMaskEl($('#reportMask')); }

async function openReport(id) {
  const box = $('#reportModal');
  box.innerHTML = '<div class="empty">加载中…</div>';
  showMaskEl($('#reportMask'));
  try {
    const r = await api('reports?id=' + Number(id));
    const rep = r.report;
    const hasDisclaimer = (rep.content || '').includes('内容由AI审查');
    box.innerHTML = `
      <div style="display:flex;align-items:flex-start;gap:10px">
        <div style="flex:1;min-width:0"><h3>${esc(rep.title)}</h3>
          <div class="meta">${esc(repKind(rep.kind))} · 生成于 ${fmtTime(rep.created, true)}${rep.model ? ' · 模型 ' + esc(rep.model) : ' · 仅本地统计'}${rep.ai_ok ? ' · 内容由AI审查，仅供参考' : ''}</div>
        </div>
        <button class="modal-close" id="reportClose" type="button" aria-label="关闭">×</button>
      </div>
      <div class="content">${mdToHtml(rep.content || '')}${rep.ai_ok && !hasDisclaimer ? '<blockquote>内容由AI审查，仅供参考。</blockquote>' : ''}</div>`;
    $('#reportClose').onclick = closeReport;
  } catch (e) {
    box.innerHTML = `<div class="empty">加载失败：${esc(e.message)}</div><div class="actions"><button class="btn ghost" id="reportClose" type="button">关闭</button></div>`;
    $('#reportClose').onclick = closeReport;
  }
}

function ymd(d) {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}
function parseYmdMs(str, endExclusive) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(str || '').trim());
  if (!m) return 0;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  if (isNaN(d.getTime())) return 0;
  if (endExclusive) d.setDate(d.getDate() + 1);
  return d.getTime();
}

// 生成报告弹窗：选择报告类型、时间范围与要包含的详细内容模块
function openReportDialog(preset) {
  const kinds = ['daily', 'weekly', 'custom', 'device', 'alert'];
  const kind0 = kinds.includes(preset) ? preset : 'daily';
  const now = new Date();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const yest = new Date(today); yest.setDate(yest.getDate() - 1);
  const weekFrom = new Date(today); weekFrom.setDate(weekFrom.getDate() - 7);
  const devOpts = (state.devices || []).length
    ? state.devices.map(d => `<option value="${esc(d.key || d.host)}">${esc((d.alias || d.host) + (d.ip ? ' · ' + d.ip : ''))}</option>`).join('')
    : '<option value="">暂无设备</option>';
  const aiDefault = state.cfg ? state.cfg.report_ai !== false : true;
  const scopeHint = () => {
    const sc = combos.repScope ? combos.repScope.values().filter(Boolean) : [];
    const items = combos.repScope ? (combos.repScope.items || []) : [];
    const names = sc.map(v => { const it = items.find(x => x.value === v); return it ? it.label : v; });
    return names.length ? `仅统计设置里选定的设备：${names.join('、')}。` : '统计全部设备（可在设置里限定只分析哪些设备）。';
  };
  $('#modal').className = 'modal';
  $('#modal').innerHTML = `
    <h3>生成报告</h3>
    <div class="sub">选择报告类型、统计时间与要包含的详细内容；生成后会直接打开查看</div>
    <div class="form-rows">
      <div class="row2">
        <label class="fld"><span>报告类型</span>
          <select id="rgKind">
            <option value="daily">日报（按日汇总，可改日期）</option>
            <option value="weekly">周报（近 7 天，可改日期）</option>
            <option value="custom">自定义时间段</option>
            <option value="device">设备报告（单台设备）</option>
            <option value="alert">告警分析（最近告警 + AI 解读）</option>
          </select>
        </label>
        <label class="fld" id="rgDaysFld" style="display:none"><span>统计天数</span>
          <select id="rgDays"><option value="7">近 7 天</option><option value="14">近 14 天</option><option value="30">近 30 天</option></select>
        </label>
        <div class="fld" id="rgAIWrap"><span>AI 分析</span>
          <label class="check" style="height:34px;border:1px solid var(--line);border-radius:10px;padding:0 10px;background:var(--card-2);display:flex"><input type="checkbox" class="ui-sw" id="rgAI"${aiDefault ? ' checked' : ''}><span>在报告正文后附带 AI 分析</span></label>
        </div>
      </div>
      <label class="fld" id="rgDevFld" style="display:none"><span>设备（只能选择已有设备）</span>
        <select id="rgDevice">${devOpts}</select>
      </label>
      <div class="row2" id="rgDateRow">
        <label class="fld"><span>开始日期（含当天 00:00）</span><input type="date" id="rgFrom"></label>
        <label class="fld"><span>结束日期（含当天全天）</span><input type="date" id="rgTo"></label>
      </div>
      <div id="rgSections">
        <div class="rg-sec-title">详细内容（至少选一项；AI 分析由上方开关控制）</div>
        <div class="rg-sec-grid">
          <label class="check"><input type="checkbox" class="ui-sw" id="rgSecSummary" checked>统计区间与新增日志</label>
          <label class="check"><input type="checkbox" class="ui-sw" id="rgSecSeverity" checked>级别分布</label>
          <label class="check"><input type="checkbox" class="ui-sw" id="rgSecDevices" checked>按设备分析（逐台统计）</label>
          <label class="check"><input type="checkbox" class="ui-sw" id="rgSecRepeats" checked>重复最多的日志</label>
          <label class="check"><input type="checkbox" class="ui-sw" id="rgSecAlerts" checked>触发的告警</label>
        </div>
      </div>
      <p class="hint-tip" id="rgHint"></p>
    </div>
    <div class="actions">
      <button class="btn ghost" id="rgCancel" type="button">取消</button>
      <button class="btn" id="rgSubmit" type="button">开始生成</button>
    </div>`;
  showMaskEl($('#mask'));
  const kindEl = $('#rgKind');
  kindEl.value = kind0;
  const syncKind = () => {
    const k = kindEl.value;
    const isAlert = k === 'alert', isDev = k === 'device';
    $('#rgDevFld').style.display = isDev ? '' : 'none';
    $('#rgDaysFld').style.display = isDev ? '' : 'none';
    $('#rgDateRow').style.display = (isAlert || isDev) ? 'none' : '';
    $('#rgSections').style.display = (isAlert || isDev) ? 'none' : '';
    $('#rgAIWrap').style.display = isAlert ? 'none' : '';
    if (!isAlert && !isDev) {
      if (k === 'daily') { $('#rgFrom').value = ymd(yest); $('#rgTo').value = ymd(yest); }
      else if (k === 'weekly') { $('#rgFrom').value = ymd(weekFrom); $('#rgTo').value = ymd(yest); }
      else if (!$('#rgFrom').value) { $('#rgFrom').value = ymd(yest); $('#rgTo').value = ymd(yest); }
    }
    let hint = '';
    if (k === 'daily') hint = '日报：按所选日期（默认昨天）汇总统计；' + scopeHint();
    else if (k === 'weekly') hint = `周报：默认近 7 天（${ymd(weekFrom)} ~ ${ymd(yest)}），可修改起止日期；` + scopeHint();
    else if (k === 'custom') hint = '自定义时间段：按所选起止日期汇总统计；' + scopeHint();
    else if (k === 'device') hint = '设备报告：汇总该设备近 N 天的统计，并由 AI 给出设备概况、异常与风险、建议动作。';
    else hint = '告警分析：读取最近 15 条告警记录并结合近 24 小时日志，由 AI 解读原因与处理建议' + (state.aiReady ? '。' : '（当前 AI 尚未就绪：需先在设置里配置并启用模型）。');
    $('#rgHint').textContent = hint;
  };
  syncKind();
  kindEl.onchange = syncKind;
  $('#rgCancel').onclick = closeModal;
  $('#rgSubmit').onclick = async () => {
    const k = kindEl.value;
    const btn = $('#rgSubmit');
    const payload = { action: 'generate', kind: k };
    if (k === 'device') {
      const dev = $('#rgDevice').value;
      if (!dev) { toast('请先选择设备（没有设备时先让设备上报日志）', true); return; }
      payload.dev = dev;
      payload.days = Number($('#rgDays').value) || 7;
    } else if (k === 'alert') {
      if (!state.aiReady) { toast('告警分析需要 AI 模型：请先在「设置 → AI 分析与报告」配置并启用', true); return; }
    } else {
      const from = parseYmdMs($('#rgFrom').value, false);
      const to = parseYmdMs($('#rgTo').value, true);
      if (!from || !to) { toast('请选择开始日期与结束日期', true); return; }
      if (from >= to) { toast('开始日期不能晚于结束日期', true); return; }
      if (to - from > 366 * 86400000) { toast('时间范围过大（最多 366 天）', true); return; }
      payload.from = from;
      payload.to = to;
      payload.with_ai = $('#rgAI').checked;
      const inc = [];
      if ($('#rgSecSummary').checked) inc.push('summary');
      if ($('#rgSecSeverity').checked) inc.push('severity');
      if ($('#rgSecDevices').checked) inc.push('devices');
      if ($('#rgSecRepeats').checked) inc.push('repeats');
      if ($('#rgSecAlerts').checked) inc.push('alerts');
      if (!inc.length && !payload.with_ai) { toast('请至少选择一项详细内容，或开启 AI 分析', true); return; }
      if (!inc.length) inc.push('summary');
      payload.include = inc;
    }
    const old = btn.textContent;
    btn.disabled = true;
    btn.textContent = '生成中…';
    try {
      const r = await api('reports', payload);
      closeModal();
      if (r.warning) toast('已生成报告，但 AI 调用失败：' + r.warning, true);
      else toast('已生成：' + (r.report && r.report.title ? r.report.title : '报告'));
      if (state.view === 'reports') loadReports();
      if (r.report && r.report.id) setTimeout(() => openReport(r.report.id), 230);
    } catch (e) {
      toast('生成失败：' + e.message, true);
      btn.disabled = false;
      btn.textContent = old;
    }
  };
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

async function loadConfig(light) {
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
    if ($('#cfWebDirect')) $('#cfWebDirect').checked = c.web_direct_enable !== false;
    state.aiReady = c.ai_enable !== false && !!((c.ai_base_url || '').trim() && (c.ai_model || '').trim());
    state.aiModel = c.ai_model || '';
    const sec = r.secrets || {};
    $('#cfToken').value = sec.ingest_token_masked || '';
    $('#cfToken').readOnly = true;
    $('#cfToken').title = '出于安全考虑只显示掩码；需要新值请点「重置」';
    $('#cfTail').value = (c.tail_paths || []).join('\n');
    $('#cfTailFmt').checked = !!c.tail_syslog_format;
    $('#cfDNS').checked = !!c.reverse_dns;
    if ($('#cfAllowIPs')) $('#cfAllowIPs').value = (c.ingest_allow_ips || []).join('\n');
    if ($('#cfRateLimit')) $('#cfRateLimit').value = c.source_rate_limit || 0;
    if ($('#cfRedact')) $('#cfRedact').value = (c.redact_rules || []).join('\n');
    if ($('#cfDiskWarn')) $('#cfDiskWarn').value = c.disk_warn_mb ?? 500;
    if ($('#cfVacuumEnable')) $('#cfVacuumEnable').checked = !!c.vacuum_enable;
    if ($('#cfVacuumHour')) $('#cfVacuumHour').value = c.vacuum_hour ?? 4;
    if ($('#cfZombieDays')) $('#cfZombieDays').value = c.zombie_keep_days || 0;
    if ($('#cfAlertKeep')) $('#cfAlertKeep').value = c.alert_keep_days ?? 90;
    if ($('#cfReportKeep')) $('#cfReportKeep').value = c.report_keep_days ?? 180;
    if ($('#cfAIKeep')) $('#cfAIKeep').value = c.ai_usage_keep_days ?? 365;
    if ($('#cfSilenceMin')) $('#cfSilenceMin').value = c.silence_minutes || 0;
    if ($('#cfSilenceCh')) $('#cfSilenceCh').value = c.silence_channel || 'webhook';
    if ($('#cfSilenceTarget')) $('#cfSilenceTarget').value = c.silence_target || '';
    if ($('#cfMaintEnable')) $('#cfMaintEnable').checked = !!c.maint_enable;
    if ($('#cfMaintStart')) $('#cfMaintStart').value = c.maint_start || '00:00';
    if ($('#cfMaintEnd')) $('#cfMaintEnd').value = c.maint_end || '06:00';
    renderMuteState(c.alert_mute_until || 0);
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
    if (savedBase && !light) fetchAIModels(true);
    $('#cfAIKey').value = '';
    $('#cfAIKey').placeholder = sec.ai_api_key_set
      ? `已设置（${sec.ai_api_key_masked || ''}）留空=不修改`
      : ((prov && prov.local) ? '本地模型一般不用填 Key' : 'sk-...（本地模型通常不用填）');
    $('#cfAITimeout').value = c.ai_timeout_sec || 90;
    $('#cfAIAutoAlert').checked = !!c.ai_auto_alert;
    $('#cfRepEnable').checked = !!c.report_enable;
    $('#cfRepAI').checked = !!c.report_ai;
    $('#cfRepHour').value = c.report_hour ?? 8;
    if (!light) await refreshDeviceOptions();
    if (combos.repScope) combos.repScope.setValue(c.report_devices || [], true);
    $('#aiStatusHint').textContent = c.ai_enable === false
      ? '总开关已关闭'
      : (c.ai_base_url && c.ai_model ? `模型：${c.ai_model}` : '未配置（不联网）');
    $('#aiTestMsg').textContent = '';
    state.clearAIKey = false;
    $('#cfFnSys').checked = !!c.fn_syslog_sync;
    $('#cfFnSysPath').value = c.fn_syslog_path || '';
    if (!light) loadFnSysStatus();
    $('#cfArchEnable').checked = !!c.archive_enable;
    $('#cfArchMB').value = c.archive_after_mb || '';
    $('#cfArchDays').value = c.archive_after_days || '';
    $('#cfArchDir').value = c.archive_dir || '';
    if (!light) loadArchive();
    $('#cfBkEnable').checked = c.backup_enable !== false;
    $('#cfBkHour').value = c.backup_hour ?? 3;
    $('#cfBkKeep').value = c.backup_keep ?? 3;
    $('#cfBkDir').value = c.backup_dir || '';
    if (!light) loadBackup();

    const roots = r.authorized_paths || [];
    $('#cfAuthPaths').textContent = roots.length
      ? '已授权目录：' + roots.join('、')
      : '尚未授权任何目录。需要读取共享目录里的日志文件时，先到「应用设置 → 授权目录」里添加，否则路径会被跳过。';
    renderIngestCode();
    if (!light) loadDbInfo();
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

const ARCH_SHOW_LIMIT = 3;

function archiveRowHtml(f) {
  return `<div class="arch-row">
      <div class="arch-name">${esc(f.name)}<span class="fmt">· ${esc(f.format || '')}</span></div>
      <div class="arch-acts">
        <button class="btn ghost sm" data-arch-open="${esc(f.name)}" type="button">查看</button>
        <a class="btn ghost sm" href="api/archive/file?name=${encodeURIComponent(f.name)}" download>下载</a>
        <button class="btn danger sm" data-arch-del="${esc(f.name)}" type="button">删除</button>
      </div>
      <div class="arch-meta">${fmtTime(f.from_ts, true)} → ${fmtTime(f.to_ts, true)} · ${fmtInt(f.rows)} 条 · ${fmtSize(f.size_mb)}</div>
    </div>`;
}

function renderArchiveList() {
  const box = $('#archList');
  if (!box) return;
  const all = state.archFiles || [];
  if (!all.length) {
    box.innerHTML = '<div class="empty" style="padding:14px 0"><b>还没有归档文件</b>满足条件后会自动生成，也可以点「立即归档」</div>';
    return;
  }
  // 设置页只显示最新的几个，其余在弹窗里查看全部
  const shown = all.slice(0, ARCH_SHOW_LIMIT);
  box.innerHTML = shown.map(archiveRowHtml).join('')
    + (all.length > ARCH_SHOW_LIMIT ? `<div class="arch-foot">
        <span class="hint-tip">共 ${all.length} 个归档，仅显示最新 ${ARCH_SHOW_LIMIT} 个</span>
        <button class="btn ghost sm" id="archMore" type="button">查看全部归档（${all.length}）</button>
      </div>` : '');
  const more = $('#archMore');
  if (more) more.onclick = openArchiveModal;
}

function renderAllArchiveModal() {
  const all = state.archFiles || [];
  const box = $('#allArchList');
  if (!box) return;
  box.innerHTML = all.length ? all.map(archiveRowHtml).join('') : '<div class="empty">还没有归档文件</div>';
  const cnt = $('#allArchCount');
  if (cnt) cnt.textContent = `共 ${all.length} 个 · 按时间倒序 · 仅列出本机归档目录中的文件`;
}

function openArchiveModal() {
  $('#modal').className = 'modal wide';
  $('#modal').innerHTML = `
    <div style="display:flex;align-items:flex-start;gap:10px">
      <div style="flex:1;min-width:0"><h3>全部归档</h3><div class="sub" id="allArchCount"></div></div>
      <button class="modal-close" id="allArchClose" type="button" aria-label="关闭">×</button>
    </div>
    <div id="allArchList" class="list arch-modal-list"></div>
    <div class="actions"><button class="btn ghost" id="allArchClose2" type="button">关闭</button></div>`;
  showMaskEl($('#mask'));
  renderAllArchiveModal();
  $('#allArchClose').onclick = closeModal;
  $('#allArchClose2').onclick = closeModal;
  $('#allArchList').addEventListener('click', onArchiveListClick);
}

async function onArchiveListClick(ev) {
  const open = ev.target.closest('[data-arch-open]');
  if (open) { openArchive(open.dataset.archOpen); return; }
  const btn = ev.target.closest('[data-arch-del]');
  if (!btn) return;
  const name = btn.dataset.archDel;
  if (!(await uiConfirm('删除归档文件 ' + name + '？删除后无法恢复。', '删除'))) return;
  try {
    await api('archive', { action: 'delete', name });
    toast('已删除');
    await loadArchive();
    if ($('#allArchList')) renderAllArchiveModal();
  } catch (e) { toast('删除失败：' + e.message, true); }
}

async function loadArchive() {
  try {
    const r = await api('archive');
    $('#archHint').textContent = `${r.dir} · 主库 ${fmtSize(r.used_mb)}`;
    state.archFiles = r.files || [];
    renderArchiveList();
  } catch (e) { $('#archHint').textContent = '读取归档失败：' + e.message; }
}

async function openArchive(name) {
  const box = $('#modal');
  box.className = 'modal wide';
  box.innerHTML = `
    <h3>归档内容</h3>
    <div class="sub mono" style="font-size:11px">${esc(name)}</div>
    <div style="display:flex;gap:8px;margin:10px 0 12px">
      <input type="text" id="arQ" placeholder="在归档里搜关键词（留空看最近）" style="flex:1">
      <button class="btn" id="arGo" type="button">查询</button>
    </div>
    <div id="arList" class="list" style="max-height:52vh;overflow:auto"></div>
    <div class="actions"><button class="btn ghost" id="arClose" type="button">关闭</button></div>`;
  showMaskEl($('#mask'));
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
      list.innerHTML = `<div class="dim" style="font-size:11px;padding:4px 6px">共 ${fmtInt(r.total)} 条，显示最近 ${r.logs.length} 条</div>` +
        r.logs.map(e => `
          <div class="log-row" style="grid-template-columns:118px 110px 54px minmax(0,1fr);cursor:default">
            <div class="time">${fmtTime(e.ts, true)}</div>
            <div class="dev"><span>${esc(e.host || e.ip || '—')}</span></div>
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

/* ---------------- 告警临时静音 ---------------- */
function renderMuteState(until) {
  const el = $('#muteState'), hint = $('#muteHint');
  const left = (until || 0) - Date.now();
  if (left > 0) {
    const txt = `临时静音至 ${fmtTime(until, true)}（剩余约 ${Math.ceil(left / 60000)} 分钟）`;
    if (el) el.textContent = txt;
    if (hint) hint.textContent = '维护期间规则命中不会发送通知，也不写告警记录；到期自动恢复。';
  } else {
    if (el) el.textContent = '未静音';
    if (hint) hint.textContent = '临时静音立即生效，期间规则命中不发送通知。';
  }
}
async function saveAlertMute(until, label) {
  try {
    const c = Object.assign({}, state.cfg || {}, { alert_mute_until: until });
    await api('config', c);
    toast(label);
    loadConfig();
  } catch (e) { toast('保存失败：' + e.message, true); }
}

/* ---------------- 整库备份 ---------------- */
function backupRowHtml(f) {
  return `<div class="arch-row">
      <div class="arch-name">${esc(f.name)}<span class="fmt">· 整库快照</span></div>
      <div class="arch-acts">
        <a class="btn ghost sm" href="api/backup/file?name=${encodeURIComponent(f.name)}" download>下载</a>
        <button class="btn danger sm" data-bk-del="${esc(f.name)}" type="button">删除</button>
      </div>
      <div class="arch-meta">${esc(f.mod_time || fmtTime(f.mod_ts, true))} · ${fmtSize(f.size_mb)}</div>
    </div>`;
}

function renderBackupList() {
  const box = $('#bkList');
  if (!box) return;
  const files = (state.backup && state.backup.files) || [];
  box.innerHTML = files.length
    ? files.map(backupRowHtml).join('')
    : '<div class="empty" style="padding:14px 0"><b>还没有整库备份</b>到点会自动生成，也可以点「立即备份」从当前数据库生成一份完整快照</div>';
}

async function loadBackup() {
  try {
    const r = await api('backup');
    state.backup = r;
    const parts = [];
    parts.push(r.enabled ? `每日 ${pad(r.hour)}:00 自动备份` : '自动备份已关闭');
    parts.push(`保留 ${r.keep} 份`);
    if (r.disk_free_mb >= 0) parts.push(`磁盘剩余 ${fmtSize(r.disk_free_mb)}`);
    if (r.last_ts) parts.push(`上次备份 ${fmtTime(r.last_ts, true)}`);
    if (r.last_error) parts.push('上次错误：' + r.last_error);
    const integ = r.integrity || {};
    if (integ.ts) parts.push(`主库 quick_check：${integ.result === 'ok' ? '正常' : (integ.result || '未知')}`);
    if ($('#bkHint')) $('#bkHint').textContent = parts.join(' · ');
    renderBackupList();
  } catch (e) {
    if ($('#bkHint')) $('#bkHint').textContent = '读取备份失败：' + e.message;
  }
}

async function loadDbInfo() {
  try {
    const s = await api('status');
    const st = s.stats || {};
    $('#stDbInfo').textContent = `${fmtSize(st.db_size_mb)} · ${fmtInt(st.rows)} 条 · 丢弃 ${fmtInt(st.dropped)}`;
  } catch (e) { /* ignore */ }
}

// 侧栏底部的存储 / 速率：走轻量的 /api/status（不再重复请求 /api/overview）
async function refreshSideStatus() {
  try {
    const s = await api('status');
    const st = s.stats || {};
    const size = Number(st.db_size_mb || 0), rate = Number(st.rate || 0);
    const maxMB = Number(s.max_db_mb || (state.cfg && state.cfg.max_db_mb) || 0);
    const pct = maxMB > 0 ? Math.min(100, size / maxMB * 100) : 0;
    const rateEl = $('#sideLiveRate');
    if (rateEl) rateEl.textContent = rate.toFixed(rate < 10 ? 1 : 0) + '/s';
    const el = $('#sideStorageText');
    if (el) el.textContent = `${fmtSize(size)} / ${fmtSize(maxMB)}`;
    const bar = $('#sideStorageBar');
    if (bar) bar.style.width = pct.toFixed(1) + '%';
    const keep = $('#sideStorageKeep');
    if (keep) keep.textContent = `保留 ${s.retention_days || (state.cfg && state.cfg.retention_days) || 30} 天`;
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
  cp.type = 'button';
  cp.onclick = () => { navigator.clipboard.writeText(code).then(() => toast('已复制'), () => toast('复制失败，请手动选择复制', true)); };
  const t = document.createElement('span');
  t.textContent = code;
  pre.appendChild(cp);
  pre.appendChild(t);
}

async function saveConfig() {
  const prev = state.cfg || {};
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
    ingest_allow_ips: $('#cfAllowIPs').value.split('\n').map(s => s.trim()).filter(Boolean),
    source_rate_limit: Number($('#cfRateLimit').value) || 0,
    redact_rules: $('#cfRedact').value.split('\n').map(s => s.trim()).filter(Boolean),
    disk_warn_mb: Number($('#cfDiskWarn').value) || 0,
    zombie_keep_days: Number($('#cfZombieDays').value) || 0,
    alert_keep_days: Number($('#cfAlertKeep').value) || 0,
    report_keep_days: Number($('#cfReportKeep').value) || 0,
    ai_usage_keep_days: Number($('#cfAIKeep').value) || 0,
    silence_minutes: Number($('#cfSilenceMin').value) || 0,
    silence_channel: $('#cfSilenceCh').value || 'webhook',
    silence_target: $('#cfSilenceTarget').value.trim(),
    maint_enable: $('#cfMaintEnable').checked,
    maint_start: $('#cfMaintStart').value.trim(),
    maint_end: $('#cfMaintEnd').value.trim(),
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
    web_direct_enable: $('#cfWebDirect') ? $('#cfWebDirect').checked : true,
    archive_enable: $('#cfArchEnable').checked,
    archive_after_mb: Number($('#cfArchMB').value) || 0,
    archive_after_days: Number($('#cfArchDays').value) || 0,
    archive_dir: $('#cfArchDir').value.trim(),
    backup_enable: $('#cfBkEnable').checked,
    backup_hour: Number($('#cfBkHour').value) || 0,
    backup_keep: Number($('#cfBkKeep').value) || 3,
    backup_dir: $('#cfBkDir').value.trim(),
    vacuum_enable: $('#cfVacuumEnable') ? $('#cfVacuumEnable').checked : false,
    vacuum_hour: Number($('#cfVacuumHour') ? $('#cfVacuumHour').value : 4) || 0,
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
    state.clearWebPass = false;
    state.clearSMTPPass = false;
    state.clearAIKey = false;
    const bad = Object.entries(r.status || {}).filter(([, v]) => v !== '监听中');
    toast(bad.length ? '已保存，但部分通道未启动：' + bad.map(([k, v]) => k + ' ' + v).join('；') : '设置已保存并生效', bad.length > 0);
    // 直连账密变更后浏览器缓存的旧 Basic 凭据会失效，刷新页面重新走认证（网关访问则无影响）
    const userNow = ($('#cfUser').value || '').trim() || 'admin';
    const directNow = $('#cfWebDirect') ? $('#cfWebDirect').checked : true;
    const directWas = prev.web_direct_enable !== false;
    const credsChanged = !!$('#cfPass').value.trim() || state.clearWebPass === true || userNow !== ((prev && prev.web_user) || 'admin');
    state.cfg = c;
    if (directNow !== directWas && !directNow) {
      setTimeout(() => location.reload(), 900);
      return;
    }
    if (credsChanged || directNow !== directWas) { setTimeout(() => location.reload(), 800); return; }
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
          <button class="btn ghost" data-act="cancel" type="button">取消</button>
          <button class="btn ${opt.danger ? 'danger' : ''}" data-act="ok" type="button">${esc(opt.okText || '确定')}</button>
        </div>
      </div>`;
    document.body.appendChild(wrap);

    let closed = false;
    const close = v => {
      if (closed) return;
      closed = true;
      document.removeEventListener('keydown', onKey);
      wrap.classList.add('closing');
      setTimeout(() => wrap.remove(), 190);
      resolve(v);
    };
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
      if (typeof first.select === 'function') first.select();
    } else wrap.querySelector('button[data-act="ok"]').focus();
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
      {
        id: 'redact', label: '脱敏方式（只影响导出的文件，不修改库内日志）', value: '0',
        options: [
          { value: '0', label: '不脱敏（导出原始日志）' },
          { value: '1', label: '轻度脱敏（仅密码 / Token / Authorization / JWT / URL 账密）' },
          { value: '2', label: '标准脱敏（轻度 + 邮箱 / 手机号 / 证件卡号）' },
          { value: '3', label: '强脱敏（标准 + IP/MAC/IPv6 / SSID / 序列号 / 分享ID / 文件路径 / 主机名别名）' },
          { value: '4', label: '严格脱敏（强脱敏 + 哈希 / UUID / 长十六进制 / URL / 域名）' },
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
  p.set('redact', r.redact || '0');
  if (opt.devKey) p.set('dev', opt.devKey);
  startDownload('api/logs/export?' + p.toString());
}

function openRewardModal() {
  closeSide();
  $('#modal').className = 'modal reward-modal';
  $('#modal').innerHTML = `
    <div style="display:flex;align-items:flex-start;gap:10px">
      <div style="flex:1;min-width:0"><h3>赞赏作者</h3><div class="sub">如果日志中心帮到了你，欢迎扫码请作者喝杯咖啡</div></div>
      <button class="modal-close" id="rewardClose" type="button" aria-label="关闭">×</button>
    </div>
    <div class="reward-box">
      <img class="reward-img" src="reward.png" alt="赞赏码">
      <div class="reward-tip">微信扫码赞赏 · 感谢支持</div>
    </div>`;
  showMaskEl($('#mask'));
  $('#rewardClose').onclick = closeModal;
}

async function maintenance(action) {
  try {
    const r = await api('maintenance', { action });
    toast(r.message || '完成');
    showView(state.view);
    loadDbInfo();
  } catch (e) { toast('操作失败：' + e.message, true); }
}

/* ---------------- 问 AI：日志排错对话 ---------------- */
const AI_CHAT_MAX_LOGS = 10;
const AI_CHAT_WELCOME = '我是**日志排错助手**。可以问我某台设备为什么报错；在左侧**勾选对应日志**加入对话后，我会结合日志内容分析原因并给出排查建议。';
const AI_HIST_KEY = 'fnlogs-ai-history';
const AI_HIST_MAX = 30;
let aiHistOpen = false;

function chatNormLog(l) {
  return {
    id: Number(l.id),
    ts: Number(l.ts || 0),
    host: l.host || '',
    ip: l.ip || '',
    app: l.app || '',
    severity: Number(l.severity == null ? 6 : l.severity),
    msg: l.msg || '',
  };
}

function chatLogChipLabel(l) {
  const dev = l.host || l.ip || '未知设备';
  return `${fmtTime(l.ts, true)} ${dev}${l.app ? ' · ' + l.app : ''}`;
}

function chatDeviceOptions(selected) {
  const opts = ['<option value="">全部设备</option>'];
  for (const d of (state.devices || [])) {
    const key = d.key || d.host;
    const base = d.alias ? `${d.alias} (${d.host || d.ip})` : (d.host || d.ip);
    const label = d.ip && d.host !== d.ip ? `${base} · ${d.ip}` : base;
    opts.push(`<option value="${esc(key)}"${key === selected ? ' selected' : ''}>${esc(label)}</option>`);
  }
  return opts.join('');
}

async function openAIChat(opts = {}) {
  if (state.aiChat && state.aiChat.loading) { toast('AI 正在回复中，请稍候…', true); return; }
  if (!state.devices.length) { try { await refreshDeviceOptions(); } catch (e) { /* ignore */ } }
  const attached = [];
  for (const raw of (opts.logs || [])) {
    const l = chatNormLog(raw);
    if (l.id && !attached.some(x => x.id === l.id)) attached.push(l);
  }
  state.aiChat = {
    attached: attached.slice(0, AI_CHAT_MAX_LOGS),
    history: [],
    loading: false,
    picker: [],
    device: opts.device || '',
    sev: '0,1,2,3',
    q: '',
    range: '24h',
    prefill: opts.question || '',
    pickerLoading: true,
    pickerError: '',
    convId: null,
  };
  const c = state.aiChat;
  $('#aiSub').textContent = state.aiReady
    ? `模型：${state.aiModel || '已配置'} · 可勾选日志一起分析`
    : '尚未配置 AI 模型 · 请到「设置 → AI 分析与报告」配置';
  $('#aiDev').innerHTML = chatDeviceOptions(c.device);
  $('#aiDev').value = c.device;
  if ($('#aiDev').value !== c.device) { c.device = ''; $('#aiDev').value = ''; }
  $('#aiSev').value = c.sev;
  if ($('#aiSev').value !== c.sev) { c.sev = $('#aiSev').value; }
  $('#aiQ').value = '';
  $('#aiInput').value = c.prefill;
  closeAIHistory();
  showMaskEl($('#aiMask'));
  renderChatAll();
  loadChatLogs();
  setTimeout(() => {
    const inp = $('#aiInput');
    if (inp) { inp.focus(); if (c.prefill) inp.setSelectionRange(inp.value.length, inp.value.length); autoGrowChatInput(); }
  }, 60);
}

function closeAIChat() {
  if (state.aiChat && state.aiChat.loading) { toast('AI 正在回复中，请稍候…', true); return; }
  closeAIHistory();
  hideMaskEl($('#aiMask'));
}

function autoGrowChatInput() {
  const el = $('#aiInput');
  if (!el) return;
  el.style.height = 'auto';
  el.style.height = Math.min(el.scrollHeight, 120) + 'px';
}

function updateChatSending() {
  const c = state.aiChat;
  const btn = $('#aiSend');
  if (!btn || !c) return;
  btn.disabled = !!c.loading;
  btn.textContent = c.loading ? '思考中…' : '发送';
}

async function loadChatLogs() {
  const c = state.aiChat;
  if (!c) return;
  c.pickerLoading = true;
  c.pickerError = '';
  renderChatLogs();
  const p = new URLSearchParams();
  p.set('range', c.range || '24h');
  p.set('limit', '80');
  if (c.device) p.set('dev', c.device);
  if (c.sev) p.set('sev', c.sev);
  const q = (c.q || '').trim();
  if (q) p.set('q', q);
  try {
    const r = await api('logs?' + p.toString());
    if (state.aiChat !== c) return;
    c.picker = (r.logs || []).map(chatNormLog).filter(x => x.id);
  } catch (e) {
    if (state.aiChat !== c) return;
    c.pickerError = e.message;
    c.picker = [];
  }
  c.pickerLoading = false;
  renderChatLogs();
}

function toggleChatLog(log, on) {
  const c = state.aiChat;
  if (!c) return;
  if (on) {
    if (c.attached.some(x => x.id === log.id)) return;
    if (c.attached.length >= AI_CHAT_MAX_LOGS) {
      toast(`最多加入 ${AI_CHAT_MAX_LOGS} 条日志，请先移除部分已选日志`, true);
      renderChatLogs();
      return;
    }
    c.attached.push(log);
  } else {
    c.attached = c.attached.filter(x => x.id !== log.id);
  }
  renderChatAttached();
  renderChatLogs();
  updateChatSending();
}

function removeChatLog(id) {
  const c = state.aiChat;
  if (!c) return;
  c.attached = c.attached.filter(x => x.id !== id);
  renderChatAttached();
  renderChatLogs();
  updateChatSending();
}

function renderChatAll() {
  renderChatAttached();
  renderChatLogs();
  renderChatMessages();
  updateChatSending();
}

function renderChatLogs() {
  const c = state.aiChat;
  const box = $('#aiLogList');
  if (!c || !box) return;
  if (c.pickerLoading) {
    box.innerHTML = '<div class="empty">正在读取日志…</div>';
    return;
  }
  if (c.pickerError) {
    box.innerHTML = `<div class="empty">读取日志失败：${esc(c.pickerError)}</div>`;
    return;
  }
  if (!c.picker.length) {
    box.innerHTML = '<div class="empty"><b>没有匹配的日志</b>可切换级别 / 设备或清空关键词</div>';
    return;
  }
  const aiOld = box.scrollTop;
  box.innerHTML = c.picker.map(l => {
    const on = c.attached.some(x => x.id === l.id);
    const dev = l.host || l.ip || '未知设备';
    return `<label class="ai-log-item${on ? ' on' : ''}">
      <input type="checkbox" data-ai-pick="${l.id}"${on ? ' checked' : ''}>
      <div class="ai-log-main">
        <div class="ai-log-top">${sevBadge(l.severity)}<span class="devn">${esc(dev)}</span><span class="tm">${fmtTime(l.ts, true)}</span></div>
        <div class="ai-log-msg" title="${esc(l.msg)}">${l.app ? `<b>[${esc(l.app)}]</b> ` : ''}${esc(l.msg)}</div>
      </div>
    </label>`;
  }).join('');
  box.scrollTop = aiOld;
}

function renderChatAttached() {
  const c = state.aiChat;
  const box = $('#aiAttached');
  if (!c || !box) return;
  if (!c.attached.length) {
    box.innerHTML = `<span class="ai-att-empty">尚未选择日志：可在左侧勾选对应日志加入对话（可选，最多 ${AI_CHAT_MAX_LOGS} 条）</span>`;
    return;
  }
  box.innerHTML = `<span class="ai-att-label">已加入对话 ${c.attached.length}/${AI_CHAT_MAX_LOGS}</span>` + c.attached.map(l =>
    `<span class="ai-chip" title="${esc(l.msg)}"><span>${esc(chatLogChipLabel(l))}</span><button type="button" data-ai-unattach="${l.id}" title="移出对话">×</button></span>`).join('');
}

function renderChatMessages() {
  const c = state.aiChat;
  const box = $('#aiMsgs');
  if (!c || !box) return;
  let html = `<div class="ai-msg assistant"><div class="ai-avatar">AI</div><div class="ai-bubble md">${mdToHtml(AI_CHAT_WELCOME)}${state.aiReady ? '' : '<div class="ai-warn">当前未配置或未启用 AI 模型，请先到设置里配置。<button class="btn ghost sm" id="aiGoSettings" type="button">去设置</button></div>'}
    <div class="ai-suggest">
      <button type="button" data-ai-suggest="这台设备为什么一直报错？">这台设备为什么一直报错？</button>
      <button type="button" data-ai-suggest="帮我按严重程度总结选中的日志">总结选中的日志</button>
      <button type="button" data-ai-suggest="给出可以立刻执行的排查步骤">给出排查步骤</button>
    </div></div></div>`;
  for (const m of c.history) {
    if (m.role === 'user') {
      const att = (m.attach || []).map(l =>
        `<span class="ai-mini-chip" title="${esc(l.msg)}">${esc(chatLogChipLabel(l))}</span>`).join('');
      html += `<div class="ai-msg user"><div class="ai-bubble">${esc(m.content)}${att ? `<div class="ai-mini-chips">${att}</div>` : ''}</div></div>`;
    } else if (m.role === 'assistant') {
      html += `<div class="ai-msg assistant${m.error ? ' err' : ''}"><div class="ai-avatar">AI</div><div class="ai-bubble md">${mdToHtml(m.content)}</div></div>`;
    }
  }
  if (c.loading) {
    html += `<div class="ai-msg assistant"><div class="ai-avatar">AI</div><div class="ai-bubble"><span class="ai-typing"><i></i><i></i><i></i></span> 正在结合日志分析…</div></div>`;
  }
  box.innerHTML = html;
  box.scrollTop = box.scrollHeight;
}

async function sendAIChat() {
  const c = state.aiChat;
  if (!c || c.loading) return;
  if (!state.aiReady) {
    toast('请先在「设置 → AI 分析与报告」配置并启用 AI 模型', true);
    return;
  }
  const inp = $('#aiInput');
  const text = ((inp && inp.value) || '').trim();
  if (!text && !c.attached.length) {
    toast('请输入问题，或先在左侧勾选对应日志', true);
    if (inp) inp.focus();
    return;
  }
  const question = text || '请分析我选中的这些日志，说明可能是什么原因并给出排查与处理建议。';
  const logIds = c.attached.map(x => x.id);
  c.history.push({ role: 'user', content: question, attach: c.attached.map(x => ({ ...x })) });
  if (inp) { inp.value = ''; autoGrowChatInput(); }
  c.loading = true;
  renderChatMessages();
  updateChatSending();
  const history = c.history.slice(0, -1).map(m => ({ role: m.role, content: m.content }));
  try {
    const r = await api('ai/chat', { message: question, log_ids: logIds, history });
    if (state.aiChat !== c) return;
    c.history.push({ role: 'assistant', content: r.reply || '（模型没有返回内容）' });
  } catch (e) {
    if (state.aiChat !== c) return;
    c.history.push({ role: 'assistant', content: '**请求失败：** ' + e.message, error: true });
  } finally {
    if (state.aiChat === c) {
      c.loading = false;
      persistAIHistory();
      updateChatSending();
      renderChatMessages();
      const box = $('#aiInput');
      if (box) box.focus();
    }
  }
}

/* ---------- AI 历史对话（保存在本机浏览器 localStorage） ---------- */

function loadAIHistory() {
  try {
    const v = JSON.parse(localStorage.getItem(AI_HIST_KEY) || '[]');
    return Array.isArray(v) ? v : [];
  } catch (e) { return []; }
}
function saveAIHistory(list) {
  try { localStorage.setItem(AI_HIST_KEY, JSON.stringify(list.slice(0, AI_HIST_MAX))); } catch (e) { /* 存满/隐身模式忽略 */ }
}
function histTime(ts) {
  const d = new Date(ts), n = new Date();
  const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  return d.toDateString() === n.toDateString() ? `今天 ${hm}` : `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${hm}`;
}
function slimLog(l) {
  return { id: l.id, ts: l.ts, host: l.host, ip: l.ip, app: l.app, severity: l.severity, msg: l.msg };
}
function persistAIHistory() {
  const c = state.aiChat;
  if (!c || !c.history.length) return;
  if (!c.convId) c.convId = Date.now();
  const list = loadAIHistory();
  const first = c.history.find(m => m.role === 'user');
  const rec = {
    id: c.convId, ts: Date.now(),
    title: ((first && first.content) || '新对话').replace(/\s+/g, ' ').slice(0, 46),
    history: c.history.map(m => ({ role: m.role, content: m.content, attach: (m.attach || []).map(slimLog) })),
    attached: c.attached.map(slimLog),
    device: c.device || '',
  };
  const i = list.findIndex(x => x.id === rec.id);
  if (i >= 0) list.splice(i, 1, rec); else list.unshift(rec);
  list.sort((a, b) => b.ts - a.ts);
  saveAIHistory(list);
  if (aiHistOpen) renderAIHistory();
}
function renderAIHistory() {
  const panel = $('#aiHistPanel');
  if (!panel) return;
  const c = state.aiChat;
  const list = loadAIHistory();
  panel.innerHTML = `<div class="ai-hist-head"><b>历史对话</b><span>共 ${list.length} 条 · 仅保存在本机浏览器</span>${list.length ? '<button type="button" class="ai-hist-clear" id="aiHistClear">清空</button>' : ''}</div>` +
    (list.length ? list.map(r => `
      <div class="ai-hist-item${c && c.convId === r.id ? ' on' : ''}" data-hist="${r.id}" role="option">
        <div class="ai-hist-main"><b>${esc(r.title || '新对话')}</b><small>${histTime(r.ts)} · ${(r.history || []).length} 条消息${r.attached && r.attached.length ? ' · 附 ' + r.attached.length + ' 条日志' : ''}</small></div>
        <button type="button" class="ai-hist-del" data-hist-del="${r.id}" title="删除这条记录">×</button>
      </div>`).join('')
      : '<div class="ai-hist-empty">还没有历史对话<br>发送一次对话后会自动保存在本机浏览器</div>');
  panel.querySelectorAll('.ai-hist-item').forEach(el => el.onclick = ev => {
    if (ev.target.closest('.ai-hist-del')) return;
    loadAIHistoryRecord(Number(el.dataset.hist));
  });
  panel.querySelectorAll('.ai-hist-del').forEach(b => b.onclick = ev => {
    ev.stopPropagation();
    saveAIHistory(loadAIHistory().filter(r => r.id !== Number(b.dataset.histDel)));
    renderAIHistory();
    toast('已删除这条历史对话');
  });
  const clr = $('#aiHistClear');
  if (clr) clr.onclick = () => {
    if (!loadAIHistory().length) return;
    saveAIHistory([]);
    renderAIHistory();
    toast('已清空历史对话');
  };
}
function loadAIHistoryRecord(id) {
  const c = state.aiChat;
  if (!c) return;
  if (c.loading) { toast('AI 正在回复中，请稍候…', true); return; }
  const rec = loadAIHistory().find(r => r.id === id);
  if (!rec) return;
  c.history = (rec.history || []).map(m => ({
    role: m.role, content: m.content,
    attach: (m.attach || []).map(chatNormLog).filter(x => x.id),
  }));
  c.attached = (rec.attached || []).map(chatNormLog).filter(x => x.id).slice(0, AI_CHAT_MAX_LOGS);
  c.device = rec.device || '';
  const devSel = $('#aiDev');
  if (devSel) {
    if (!Array.from(devSel.options).some(o => o.value === c.device)) c.device = '';
    devSel.value = c.device;
  }
  c.convId = rec.id;
  closeAIHistory();
  renderChatAll();
  toast('已载入历史对话，可继续追问');
}
function closeAIHistory() {
  aiHistOpen = false;
  const p = $('#aiHistPanel');
  if (p) p.classList.remove('show');
  const b = $('#aiHistBtn');
  if (b) b.classList.remove('soft');
}

/* ---------------- 事件绑定 ---------------- */

function bindEvents() {
  $('#themeBtn').onclick = () => applyTheme(document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark');
  $('#refreshBtn').onclick = () => { showView(state.view); toast('已刷新'); };
  $('#menuBtn').onclick = openSide;
  $('#sideMask').onclick = closeSide;
  if ($('#sideCollapseBtn')) $('#sideCollapseBtn').onclick = () => applySideCollapsed(!document.querySelector('.app').classList.contains('collapsed'));

  $('#nav').onclick = ev => {
    const b = ev.target.closest('button[data-view]');
    if (b) showView(b.dataset.view);
  };
  $('#quickSearch').onclick = () => { showView('search'); setTimeout(() => $('#sQ').focus(), 180); };

  // 概览
  $$('[data-ai-open]').forEach(b => b.onclick = () => openAIChat({}));
  if ($('#ovGoRules')) $('#ovGoRules').onclick = () => showView('rules');

  // 概览趋势卡片悬停
  const trendCardEl = document.querySelector('.trend-card');
  if (trendCardEl) {
    trendCardEl.addEventListener('pointermove', onTrendHover);
    trendCardEl.addEventListener('pointerleave', hideTrendHover);
  }

  // 实时
  $('#liveApply') && ($('#liveApply').onclick = startLive);
  $('#liveHost').onchange = () => { if (state.view === 'live') startLive(); };
  $('#liveSev').onchange = () => { if (state.view === 'live') startLive(); };
  $('#liveQ').addEventListener('keydown', e => { if (e.key === 'Enter') startLive(); });
  $('#livePause').onclick = e => {
    state.livePaused = !state.livePaused;
    e.currentTarget.textContent = state.livePaused ? '继续' : '暂停';
    if (state.livePaused) {
      stopLive();
      $('#liveRate').textContent = '已暂停 · 新日志暂不拉取';
      toast('已暂停实时日志');
    } else {
      $('#liveRate').textContent = 'SSE 事件流';
      startLive();
      toast('已继续接收实时日志');
    }
  };
  $('#liveClear').onclick = () => { $('#liveFeed').innerHTML = ''; state.liveCount = 0; updateLiveCount(); };
  window.addEventListener('resize', () => { if (window.innerWidth > 820) closeSide(); });

  // 搜索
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
  $('#sCtxWin').onchange = () => {
    state.ctxWindow = Number($('#sCtxWin').value) || 30;
    toast(`上下文窗口已设为 ±${state.ctxWindow} 秒（展开日志后点「上下文」查看）`);
  };
  $('#sGroups').onclick = () => openGroupsModal();
  $('#savedSel').onchange = () => {
    const v = $('#savedSel').value;
    if (v === '') return;
    const q = state.savedQueries[Number(v)];
    if (q) applySavedQuery(q);
  };
  $('#sSaveQ').onclick = async () => {
    const r = await uiDialog({
      title: '保存当前查询',
      sub: '保存时间范围、设备、级别、关键词与正则开关；只保存在本机浏览器',
      fields: [{ id: 'name', label: '查询名称', value: '', placeholder: '例如：核心路由 WAN 报错' }],
      okText: '保存',
    });
    if (!r || !r.name.trim()) return;
    const item = {
      name: r.name.trim().slice(0, 60),
      range: state.range || '24h',
      host: $('#sHost').value || '',
      sev: $('#sSev').value || '',
      q: $('#sQ').value.trim(),
      regex: $('#sRegex').checked,
    };
    state.savedQueries = state.savedQueries.filter(x => x.name !== item.name);
    state.savedQueries.unshift(item);
    state.savedQueries = state.savedQueries.slice(0, 30);
    persistSavedQueries();
    toast('已保存查询：' + item.name);
  };
  $('#sDelQ').onclick = async () => {
    const v = $('#savedSel').value;
    if (v === '') { toast('先在左侧下拉里选择要删除的已保存查询'); return; }
    const q = state.savedQueries[Number(v)];
    if (!q) return;
    if (!(await uiConfirm('删除已保存查询「' + q.name + '」？', '删除'))) return;
    state.savedQueries.splice(Number(v), 1);
    persistSavedQueries();
    toast('已删除');
  };
  $('#sExport').onclick = () => {
    const p = new URLSearchParams(searchQS());
    p.delete('range'); // 范围在弹窗里选
    p.delete('regex'); // 正则不作为导出参数
    openDownload({
      title: '下载当前筛选结果',
      sub: '按现在的设备/级别/关键词筛选导出',
      base: p.toString(),
      splitDefault: false,
      range: state.range,
    });
  };

  // 设备
  $('#deviceGrid').addEventListener('click', onDeviceAction);
  $('#devRefresh').onclick = () => { loadDevices(); toast('已刷新'); };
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

  // 规则 & 告警
  $('#ruleNew').onclick = () => openRuleModal(null);
  $('#ruleList').addEventListener('click', ev => {
    if (ev.target.closest('input[data-rule-on]')) return; // click on switch handled by change
    onRuleListEvent(ev);
  });
  $('#ruleList').addEventListener('change', ev => { if (ev.target.closest('input[data-rule-on]')) onRuleListEvent(ev); });
  $('#alertsBtn').onclick = () => { loadAlerts(); toast('已刷新告警记录'); };
  $('#alertsAIAnalyze').onclick = () => analyzeRecentAlerts();
  $('#ruleAIAll').onclick = () => openAIChat({ question: '请帮我分析最近触发过的告警，说明可能原因与处理建议。' });
  $('#alertsClear').onclick = async () => {
    if (!(await uiConfirm('清空全部告警记录？规则与日志不受影响。', '清空'))) return;
    try {
      await api('alerts', undefined, 'DELETE');
      toast('告警记录已清空');
      loadAlerts();
    } catch (e) { toast('清空失败：' + e.message, true); }
  };
  $('#alertList').addEventListener('click', ev => {
    const b = ev.target.closest('[data-alert-ai]');
    if (b) analyzeAlert(b);
  });

  // 报告
  const scopeCombo = initCombo('repScopeCombo');
  if (scopeCombo) combos.repScope = scopeCombo;
  $('#repDaily').onclick = () => openReportDialog('daily');
  $('#repWeekly').onclick = () => openReportDialog('weekly');
  $('#repAlerts').onclick = () => openReportDialog('alert');
  $('#repAskAI').onclick = () => openAIChat({});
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
  $('#auClear').onclick = async () => {
    if (!(await uiConfirm('清空 AI 用量统计？只清统计，不删除日志和报告。', '清空'))) return;
    try {
      await api('ai/usage', { action: 'clear' });
      toast('用量统计已清空');
      loadAIUsage();
    } catch (e) { toast('清空失败：' + e.message, true); }
  };
  $('#reportMask').addEventListener('click', ev => { if (ev.target === $('#reportMask')) closeReport(); });

  // 设置
  $('#cfSave').onclick = saveConfig;
  $('#cfReload').onclick = () => { loadConfig(); toast('已重新读取设置'); };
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
  $('#archList').addEventListener('click', onArchiveListClick);
  $('#bkReload').onclick = loadBackup;
  $('#bkRun').onclick = async () => {
    const btn = $('#bkRun');
    btn.disabled = true; btn.textContent = '备份中…';
    try {
      const r = await api('backup', { action: 'run' });
      const res = r.result || {};
      if (r.ok) toast(`备份完成：${res.file}（${fmtSize(res.size_mb)}，quick_check=${res.integrity}${res.pruned ? '，清理旧备份 ' + res.pruned + ' 份' : ''}）`);
      else toast('备份校验异常：' + (res.error || res.integrity || '未知错误'), true);
      loadBackup();
    } catch (e) { toast('备份失败：' + e.message, true); }
    finally { btn.disabled = false; btn.textContent = '立即备份'; }
  };
  $('#bkList').addEventListener('click', async ev => {
    const btn = ev.target.closest('[data-bk-del]');
    if (!btn) return;
    const name = btn.dataset.bkDel;
    if (!(await uiConfirm('删除备份文件 ' + name + '？删除后无法恢复。', '删除'))) return;
    try {
      await api('backup', { action: 'delete', name });
      toast('已删除');
      loadBackup();
    } catch (e) { toast('删除失败：' + e.message, true); }
  });
  if ($('#settingsNav')) {
    $('#settingsNav').addEventListener('click', ev => {
      const b = ev.target.closest('.settings-tab[data-sec]');
      if (!b) return;
      showSettingsSection(b.dataset.sec);
    });
  }
  if ($('#rewardLink')) $('#rewardLink').onclick = openRewardModal;
  $('#mute1h').onclick = () => saveAlertMute(Date.now() + 3600000, '已临时静音 1 小时');
  $('#mute4h').onclick = () => saveAlertMute(Date.now() + 4 * 3600000, '已临时静音 4 小时');
  $('#mute24h').onclick = () => saveAlertMute(Date.now() + 24 * 3600000, '已临时静音 24 小时');
  $('#muteOff').onclick = () => saveAlertMute(0, '已取消临时静音');
  $('#mntPrune').onclick = () => maintenance('prune');
  $('#mntVacuum').onclick = () => maintenance('vacuum');
  $('#mntClear').onclick = async () => {
    if (!(await uiConfirm('确定清空全部日志与设备记录？该操作不可恢复。', '清空'))) return;
    maintenance('clear');
  };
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

  // 通用弹窗
  $('#mask').addEventListener('click', e => { if (e.target.id === 'mask') closeModal(); });
  document.addEventListener('keydown', e => {
    if (e.key === 'Escape') {
      closeAIHistory();
      if ($('#aiMask').classList.contains('show')) closeAIChat();
      if ($('#reportMask').classList.contains('show')) closeReport();
      if ($('#mask').classList.contains('show')) closeModal();
      closeSide();
    }
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      showView('search');
      setTimeout(() => $('#sQ').focus(), 180);
    }
  });
  // 外部链接：飞牛桌面 iframe 里 target=_blank 可能被沙箱拦截，统一用 window.open，失败再退回当前窗口
  document.addEventListener('click', e => {
    const a = e.target.closest('a[data-ext]');
    if (!a) return;
    e.preventDefault();
    const w = window.open(a.href, '_blank');
    if (!w) window.location.href = a.href;
  });

  // AI 弹窗（静态 DOM 绑定一次）
  $('#aiAskBtn').onclick = () => openAIChat({});
  $('#aiClose').onclick = closeAIChat;
  $('#aiMask').addEventListener('click', ev => { if (ev.target === $('#aiMask')) closeAIChat(); });
  $('#aiNew').onclick = () => {
    const c = state.aiChat;
    if (!c) return;
    if (c.loading) { toast('AI 正在回复中，请稍候…', true); return; }
    c.history = [];
    c.convId = null;
    closeAIHistory();
    renderChatMessages();
    toast('已开始新对话（已选日志保留）');
    if ($('#aiInput')) $('#aiInput').focus();
  };
  $('#aiHistBtn').onclick = ev => {
    ev.stopPropagation();
    aiHistOpen = !aiHistOpen;
    $('#aiHistPanel').classList.toggle('show', aiHistOpen);
    $('#aiHistBtn').classList.toggle('soft', aiHistOpen);
    if (aiHistOpen) renderAIHistory();
  };
  document.addEventListener('click', ev => {
    if (aiHistOpen && !ev.target.closest('#aiHistPanel') && !ev.target.closest('#aiHistBtn')) closeAIHistory();
  });
  $('#aiDev').onchange = ev => { if (state.aiChat) { state.aiChat.device = ev.target.value; loadChatLogs(); } };
  $('#aiSev').onchange = ev => { if (state.aiChat) { state.aiChat.sev = ev.target.value; loadChatLogs(); } };
  $('#aiPickRefresh').onclick = () => { if (state.aiChat) { state.aiChat.q = ($('#aiQ') || {}).value || ''; loadChatLogs(); } };
  $('#aiQ').addEventListener('keydown', ev => { if (ev.key === 'Enter') { ev.preventDefault(); if (state.aiChat) { state.aiChat.q = ev.target.value; loadChatLogs(); } } });
  $('#aiLogList').addEventListener('change', ev => {
    const c = state.aiChat;
    if (!c) return;
    const cb = ev.target.closest('input[data-ai-pick]');
    if (!cb) return;
    const id = Number(cb.dataset.aiPick);
    const log = c.picker.find(x => x.id === id);
    if (log) toggleChatLog(log, cb.checked);
  });
  $('#aiAttached').addEventListener('click', ev => {
    const b = ev.target.closest('[data-ai-unattach]');
    if (b) removeChatLog(Number(b.dataset.aiUnattach));
  });
  $('#aiMsgs').addEventListener('click', ev => {
    const sg = ev.target.closest('[data-ai-suggest]');
    if (sg) {
      const inp = $('#aiInput');
      if (inp) { inp.value = sg.dataset.aiSuggest; inp.focus(); autoGrowChatInput(); }
      return;
    }
    if (!ev.target.closest('#aiGoSettings')) return;
    closeAIChat();
    showView('settings');
    showSettingsSection('ai', true);
    setTimeout(() => {
      const card = document.querySelector('#view-settings .card[data-sec="ai"]');
      if (card) card.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }, 350);
  });
  $('#aiSend').onclick = sendAIChat;
  const aiInp = $('#aiInput');
  aiInp.addEventListener('input', () => { autoGrowChatInput(); });
  aiInp.addEventListener('keydown', ev => {
    if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) {
      ev.preventDefault();
      sendAIChat();
    }
  });
}

/* ---------------- 初始化 ---------------- */

(async function init() {
  initTheme();
  try { applySideCollapsed(localStorage.getItem('fnlogs-side-collapsed') === '1'); } catch (e) { /* ignore */ }
  bindEvents();
  const hash = (location.hash || '').replace('#', '');
  if (TITLES[hash]) state.view = hash;
  // 先渲染页面骨架（不等 /api/status），状态胶囊随后异步补齐
  loadSavedQueries();
  showView(state.view || 'overview');
  refreshDeviceOptions();
  if (state.view !== 'overview') refreshSideStatus();
  api('status').then(st => {
    const p = $('#healthPill');
    if (!p) return;
    const bad = Object.entries(st.status || {}).filter(([, v]) => v !== '监听中');
    if (bad.length) {
      p.classList.add('warn');
      p.querySelector('span').textContent = '部分通道未启动';
      p.title = bad.map(([k, v]) => k + ' ' + v).join('；');
    } else {
      p.querySelector('span').textContent = `运行中 · v${st.version}`;
    }
    state.aiReady = !!st.ai_ready;
    state.aiModel = st.ai_model || '';
    if ($('#aiAskBtn')) $('#aiAskBtn').title = state.aiReady ? `问 AI：分析设备报错原因（模型 ${state.aiModel || '已配置'}）` : '问 AI：需先在设置 → AI 分析与报告 配置模型';
  }).catch(() => {
    const p = $('#healthPill');
    if (p) { p.classList.add('warn'); p.querySelector('span').textContent = '无法连接服务'; }
  });
  api('rules').then(r => {
    if ($('#sideRuleCount')) $('#sideRuleCount').textContent = (r.rules || []).length;
  }).catch(() => {});
  setInterval(async () => {
    if (document.hidden) return;
    try {
      const st = await api('status');
      state.aiReady = !!st.ai_ready;
      state.aiModel = st.ai_model || '';
    } catch (e) { /* ignore */ }
  }, 15000);
})();
