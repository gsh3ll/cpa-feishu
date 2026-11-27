package main

const resourcePageHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>飞书通知 · CLIProxyAPI</title>
<style>
  :root {
    color-scheme: light;
    --bg: #f5f7fb;
    --panel: #ffffff;
    --text: #1f2329;
    --muted: #646a73;
    --line: #e4e7ed;
    --blue: #3370ff;
    --green: #2ea121;
    --red: #d83931;
    --orange: #de7802;
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    background: var(--bg);
    color: var(--text);
    font: 14px/1.6 -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif;
  }
  header {
    padding: 22px 28px;
    background: linear-gradient(120deg, #1f3a8a, #3370ff);
    color: #fff;
  }
  header h1 { margin: 0 0 6px; font-size: 20px; font-weight: 600; }
  header p { margin: 0; opacity: .82; font-size: 13px; }
  main { max-width: 1080px; margin: 0 auto; padding: 20px 20px 60px; }
  .toolbar {
    display: flex; flex-wrap: wrap; gap: 8px; align-items: center;
    background: var(--panel); border: 1px solid var(--line); border-radius: 12px;
    padding: 12px; margin-bottom: 16px;
  }
  .toolbar input {
    flex: 1 1 260px; min-width: 200px; padding: 8px 10px;
    border: 1px solid var(--line); border-radius: 8px; font: inherit;
  }
  button {
    padding: 8px 14px; border-radius: 8px; border: 1px solid var(--line);
    background: #fff; color: var(--text); font: inherit; cursor: pointer;
  }
  button.primary { background: var(--blue); border-color: var(--blue); color: #fff; }
  button:disabled { opacity: .55; cursor: default; }
  .status-line { display: flex; gap: 8px; flex-wrap: wrap; margin-bottom: 16px; }
  .badge { padding: 3px 10px; border-radius: 20px; background: #eef1f7; color: var(--muted); font-size: 12px; }
  .badge.on { background: #e8f7e7; color: var(--green); }
  .badge.off { background: #fdeceb; color: var(--red); }
  .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 12px; margin-bottom: 16px; }
  .card { background: var(--panel); border: 1px solid var(--line); border-radius: 12px; padding: 14px 16px; }
  .card .label { color: var(--muted); font-size: 12px; }
  .card .value { font-size: 24px; font-weight: 600; margin-top: 2px; }
  .card .sub { color: var(--muted); font-size: 12px; margin-top: 2px; }
  .panel { background: var(--panel); border: 1px solid var(--line); border-radius: 12px; padding: 16px; margin-bottom: 16px; }
  .panel h2 { margin: 0 0 12px; font-size: 15px; font-weight: 600; }
  table { width: 100%; border-collapse: collapse; }
  th, td { text-align: left; padding: 9px 8px; border-bottom: 1px solid var(--line); font-size: 13px; }
  th { color: var(--muted); font-weight: 500; }
  tr:last-child td { border-bottom: 0; }
  .tag { display: inline-block; padding: 1px 8px; border-radius: 10px; font-size: 12px; }
  .tag.ok { background: #e8f7e7; color: var(--green); }
  .tag.bad { background: #fdeceb; color: var(--red); }
  .tag.warn { background: #fef4e6; color: var(--orange); }
  .muted { color: var(--muted); }
  .error { background: #fdeceb; color: var(--red); border: 1px solid #f7c6c4; padding: 10px 12px; border-radius: 8px; margin-bottom: 16px; }
  .hidden { display: none; }
  .actions { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
  .actions label { color: var(--muted); font-size: 13px; }
  .actions input[type=date] { padding: 6px 8px; border: 1px solid var(--line); border-radius: 6px; font: inherit; }
  .empty { color: var(--muted); padding: 8px 0; }
  footer { color: var(--muted); font-size: 12px; text-align: center; margin-top: 24px; }
</style>
</head>
<body>
<header>
  <h1>飞书通知</h1>
  <p>CLIProxyAPI 每日用量日报 · 账号与请求异常推送</p>
</header>
<main>
  <section class="toolbar">
    <input id="key" type="password" autocomplete="off" placeholder="管理密钥（与 CLIProxyAPI 管理端一致）">
    <button id="save-key" class="primary">保存密钥</button>
    <button id="refresh">刷新</button>
  </section>

  <div id="error" class="error hidden"></div>
  <div id="status-line" class="status-line"></div>

  <section id="cards" class="grid"></section>

  <section class="panel">
    <h2>今日用量（<span id="today-date">-</span>）</h2>
    <div id="today-summary" class="empty">加载中…</div>
  </section>

  <section class="panel">
    <h2>账号状态</h2>
    <div id="auths"><div class="empty">加载中…</div></div>
  </section>

  <section class="panel">
    <h2>连续失败</h2>
    <div id="streaks"><div class="empty">暂无</div></div>
  </section>

  <section class="panel">
    <h2>操作</h2>
    <div class="actions">
      <button data-act="test">发送测试消息</button>
      <button data-act="check-auth">立即检查账号</button>
      <label>日报日期 <input id="report-date" type="date"></label>
      <button data-act="report">发送日报</button>
      <button data-act="report-dry">预览日报</button>
    </div>
    <p class="muted" style="margin:10px 0 0">日报日期留空时默认发送昨天的数据。预览不会发送到飞书，只在下方显示卡片 JSON。</p>
    <pre id="preview" class="hidden" style="background:#f5f7fb;padding:12px;border-radius:8px;overflow:auto;max-height:360px;font-size:12px"></pre>
  </section>

  <footer>cpa-feishu <span id="version">-</span> · 数据保存在插件状态文件中</footer>
</main>
<script>
(function () {
  var BASE = '/v0/management/plugins/cpa-feishu';
  var STORAGE_KEY = 'cpa.feishu.ui.store';
  var KNOWN_KEYS = ['cli-proxy-api-management-key', 'cpa-management-key', 'management_key', 'managementKey', 'management-key', 'management-api-key', 'managementApiKey'];

  function discoverKey() {
    try {
      var saved = localStorage.getItem(STORAGE_KEY);
      if (saved) return saved;
      for (var i = 0; i < KNOWN_KEYS.length; i++) {
        var value = localStorage.getItem(KNOWN_KEYS[i]);
        if (value) return value;
      }
    } catch (err) {}
    return '';
  }

  var key = discoverKey();
  var keyInput = document.getElementById('key');
  keyInput.value = key;
  var errorBox = document.getElementById('error');
  var preview = document.getElementById('preview');

  function showError(message) {
    if (!message) { errorBox.classList.add('hidden'); errorBox.textContent = ''; return; }
    errorBox.textContent = message;
    errorBox.classList.remove('hidden');
  }

  function headers() {
    var result = { 'Accept': 'application/json' };
    if (key) result['Authorization'] = 'Bearer ' + key;
    return result;
  }

  async function api(path, options) {
    options = options || {};
    options.headers = Object.assign({}, headers(), options.headers || {});
    var response = await fetch(BASE + path, options);
    var text = await response.text();
    var data = {};
    try { data = text ? JSON.parse(text) : {}; } catch (err) { data = { raw: text }; }
    if (!response.ok) {
      var message = (data && (data.error || data.message)) || ('HTTP ' + response.status);
      throw new Error(message);
    }
    return data;
  }

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }

  function human(n) {
    n = Number(n) || 0;
    if (Math.abs(n) >= 1000000000) return (n / 1000000000).toFixed(2).replace(/\.?0+$/, '') + 'B';
    if (Math.abs(n) >= 1000000) return (n / 1000000).toFixed(1).replace(/\.0$/, '') + 'M';
    if (Math.abs(n) >= 1000) return (n / 1000).toFixed(1).replace(/\.0$/, '') + 'K';
    return String(n);
  }

  function comma(n) {
    return String(Number(n) || 0).replace(/\B(?=(\d{3})+(?!\d))/g, ',');
  }

  function pct(value) {
    return ((Number(value) || 0) * 100).toFixed(1) + '%';
  }

  function latency(ms) {
    ms = Number(ms) || 0;
    if (ms <= 0) return '-';
    if (ms >= 1000) return (ms / 1000).toFixed(2).replace(/\.?0+$/, '') + 's';
    return Math.round(ms) + 'ms';
  }

  function badge(text, state) {
    return el('span', 'badge ' + (state || ''), text);
  }

  function addCard(label, value, sub) {
    var card = el('div', 'card');
    card.appendChild(el('div', 'label', label));
    card.appendChild(el('div', 'value', value));
    if (sub) card.appendChild(el('div', 'sub', sub));
    document.getElementById('cards').appendChild(card);
  }

  function renderSummary(summary) {
    var grid = document.getElementById('cards');
    grid.innerHTML = '';
    addCard('今日请求', comma(summary.requests), '成功 ' + comma(summary.success) + ' · 失败 ' + comma(summary.failed));
    addCard('成功率', summary.requests > 0 ? pct(summary.success_rate) : '-', '今日累计');
    addCard('Token 合计', human(summary.total_tokens), '输入 ' + human(summary.input_tokens) + ' · 输出 ' + human(summary.output_tokens));
    addCard('缓存 Token', human(summary.cached_tokens), '命中缓存的部分');
    addCard('平均延迟', latency(summary.avg_latency_ms), '按成功请求统计');

    var box = document.getElementById('today-summary');
    box.className = '';
    box.innerHTML = '';
    box.appendChild(el('div', 'muted',
      '请求 ' + comma(summary.requests) +
      ' · 成功 ' + comma(summary.success) +
      ' · 失败 ' + comma(summary.failed) +
      ' · 输入 ' + human(summary.input_tokens) +
      ' · 输出 ' + human(summary.output_tokens) +
      ' · 缓存 ' + human(summary.cached_tokens) +
      ' · 合计 ' + human(summary.total_tokens)));
  }

  function renderAuths(auths) {
    var box = document.getElementById('auths');
    box.innerHTML = '';
    if (!auths || !auths.length) {
      box.appendChild(el('div', 'empty', '尚未获取到账号快照。插件会定时巡检，也可在下方手动检查。'));
      return;
    }
    var table = el('table');
    var head = el('tr');
    ['账号', '提供商', '状态', '说明'].forEach(function (label) { head.appendChild(el('th', '', label)); });
    table.appendChild(head);
    auths.forEach(function (auth) {
      var tr = el('tr');
      tr.appendChild(el('td', '', auth.name));
      tr.appendChild(el('td', 'muted', auth.provider));
      var stateCell = el('td');
      var state = 'ok';
      var label = auth.status || 'unknown';
      if (auth.disabled) { state = 'bad'; label = '已禁用'; }
      else if (auth.problem) { state = 'bad'; label = '鉴权异常'; }
      else if (auth.cooling) { state = 'warn'; label = '冷却中'; }
      else if (auth.unavailable) { state = 'bad'; label = '不可用'; }
      else if (label !== 'active' && label !== 'unknown') { state = 'warn'; }
      stateCell.appendChild(el('span', 'tag ' + state, label));
      tr.appendChild(stateCell);
      var detail = auth.problem_text || auth.status_message || '';
      if (auth.next_retry_after) detail = (detail ? detail + ' · ' : '') + '下次重试 ' + auth.next_retry_after;
      tr.appendChild(el('td', 'muted', detail || '-'));
      table.appendChild(tr);
    });
    box.appendChild(table);
  }

  function renderStreaks(streaks) {
    var box = document.getElementById('streaks');
    box.innerHTML = '';
    if (!streaks || !streaks.length) {
      box.appendChild(el('div', 'empty', '暂无连续失败记录。'));
      return;
    }
    var table = el('table');
    var head = el('tr');
    ['账号', '提供商', '模型', '连续失败', '状态码', '最近时间'].forEach(function (label) { head.appendChild(el('th', '', label)); });
    table.appendChild(head);
    streaks.forEach(function (item) {
      var tr = el('tr');
      tr.appendChild(el('td', '', item.account));
      tr.appendChild(el('td', 'muted', item.provider));
      tr.appendChild(el('td', '', item.model));
      tr.appendChild(el('td', '', item.count));
      tr.appendChild(el('td', '', item.status_code));
      tr.appendChild(el('td', 'muted', item.last_at));
      table.appendChild(tr);
    });
    box.appendChild(table);
  }

  function renderStatus(data) {
    document.getElementById('version').textContent = data.version;
    document.getElementById('today-date').textContent = data.today_date;
    document.getElementById('status-line').innerHTML = '';
    var line = document.getElementById('status-line');
    line.appendChild(badge('调度器 ' + (data.scheduler_running ? '运行中' : '已停止'), data.scheduler_running ? 'on' : 'off'));
    line.appendChild(badge('Webhook ' + (data.webhook_configured ? '已配置' : '未配置'), data.webhook_configured ? 'on' : 'off'));
    line.appendChild(badge('日报 ' + (data.daily_report.enabled ? '开启' : '关闭'), data.daily_report.enabled ? 'on' : ''));
    line.appendChild(badge('告警 ' + (data.alerts.enabled ? '开启' : '关闭'), data.alerts.enabled ? 'on' : ''));
    if (data.daily_report.enabled) {
      line.appendChild(badge('下次日报 ' + data.daily_report.next_run, ''));
    }
    if (data.last_auth_check) {
      line.appendChild(badge('上次巡检 ' + data.last_auth_check, ''));
    }
    if (data.webhook) {
      line.appendChild(badge(data.webhook, ''));
    }
    renderSummary(data.today);
    renderAuths(data.auths);
    renderStreaks(data.failure_streaks);
  }

  async function refresh() {
    try {
      showError('');
      var data = await api('/status');
      renderStatus(data);
    } catch (err) {
      showError('加载失败：' + err.message + '。请确认管理密钥是否正确。');
    }
  }

  async function runAction(action, button) {
    button.disabled = true;
    showError('');
    try {
      if (action === 'test') {
        await api('/test', { method: 'POST' });
        alert('测试消息已发送。');
      } else if (action === 'check-auth') {
        var result = await api('/check-auth', { method: 'POST' });
        alert('检查完成，发送告警 ' + result.alerts + ' 条。');
        await refresh();
      } else if (action === 'report' || action === 'report-dry') {
        var dateInput = document.getElementById('report-date').value;
        var query = '';
        if (dateInput) query += (query ? '&' : '?') + 'date=' + encodeURIComponent(dateInput);
        if (action === 'report-dry') query += (query ? '&' : '?') + 'dry_run=1';
        var report = await api('/report' + query, { method: 'POST' });
        if (action === 'report-dry') {
          preview.textContent = JSON.stringify(report.card, null, 2);
          preview.classList.remove('hidden');
        } else {
          alert('日报已发送，共 ' + report.requests + ' 次请求。');
          preview.classList.add('hidden');
        }
      }
    } catch (err) {
      showError('操作失败：' + err.message);
    } finally {
      button.disabled = false;
    }
  }

  document.getElementById('save-key').addEventListener('click', function () {
    key = keyInput.value.trim();
    try {
      if (key) localStorage.setItem(STORAGE_KEY, key);
      else localStorage.removeItem(STORAGE_KEY);
    } catch (err) {}
    refresh();
  });

  document.getElementById('refresh').addEventListener('click', refresh);

  document.querySelectorAll('button[data-act]').forEach(function (button) {
    button.addEventListener('click', function () { runAction(button.getAttribute('data-act'), button); });
  });

  keyInput.addEventListener('keydown', function (event) {
    if (event.key === 'Enter') document.getElementById('save-key').click();
  });

  refresh();
  setInterval(refresh, 60000);
})();
</script>
</body>
</html>
`
