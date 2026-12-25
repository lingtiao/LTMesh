'use strict';

const TOKEN_KEY = 'ltmesh-management-token';
const state = {
  token: sessionStorage.getItem(TOKEN_KEY) || '',
  status: null,
  config: null,
  configView: null,
  settings: { wintun_dll: '' },
  activeTab: 'overview',
  busy: false,
};

const $ = (id) => document.getElementById(id);

function setText(id, value) {
  const el = $(id);
  if (el) el.textContent = value === undefined || value === null || value === '' ? '-' : String(value);
}

function showLogin(message) {
  $('app').hidden = true;
  $('toast').hidden = true;
  $('token-input').value = '';
  $('invite-link-input').value = '';
  $('logs-output').textContent = '';
  $('config-json').value = '';
  state.config = null;
  state.configView = null;
  state.status = null;
  setMessage('invite-message', '');
  setMessage('status-message', '');
  $('login-panel').hidden = false;
  $('login-error').textContent = message || '';
  $('token-input').focus();
}

function showApp() {
  $('login-panel').hidden = true;
  $('app').hidden = false;
  switchTab('overview');
}

function toast(message, isError) {
  const el = $('toast');
  el.textContent = message;
  el.className = isError ? 'toast error' : 'toast';
  el.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => { el.hidden = true; }, 5200);
}

async function api(path, options) {
  options = options || {};
  const headers = Object.assign({}, options.headers || {});
  if (state.token) headers['Authorization'] = 'Bearer ' + state.token;
  if (options.body !== undefined) headers['Content-Type'] = 'application/json';
  if (options.method && options.method !== 'GET' && options.method !== 'HEAD') headers['X-LTmesh-CSRF'] = '1';
  if (options.confirm) headers['X-LTmesh-Confirm'] = 'true';
  const token = state.token;
  const response = await fetch(path, {
    method: options.method || 'GET',
    headers,
    body: options.body,
    cache: 'no-store',
    credentials: 'omit',
  });
  let data = null;
  const text = await response.text();
  if (text) {
    try { data = JSON.parse(text); } catch (err) { data = { error: text }; }
  }
  if (token !== state.token) throw new Error('unauthorized');
  if (response.status === 401) {
    state.token = '';
    sessionStorage.removeItem(TOKEN_KEY);
    showLogin('管理 token 缺失或错误。');
    throw new Error('unauthorized');
  }
  if (!response.ok) {
    const message = (data && (data.error || data.message)) || ('HTTP ' + response.status);
    throw new Error(message);
  }
  return data;
}

function setMessage(id, message, isError) {
  const el = $(id);
  if (!el) return;
  el.textContent = message || '';
  el.className = isError ? 'message error' : 'message ok';
}

function formatTime(value) {
  if (!value || String(value).startsWith('0001-')) return '-';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return date.toLocaleString();
}

function formatBytes(value) {
  value = Number(value || 0);
  if (value < 1024) return value + ' B';
  if (value < 1024 * 1024) return (value / 1024).toFixed(1) + ' KiB';
  if (value < 1024 * 1024 * 1024) return (value / (1024 * 1024)).toFixed(1) + ' MiB';
  return (value / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

function td(text, className) {
  const cell = document.createElement('td');
  if (className) cell.className = className;
  cell.textContent = text === undefined || text === null || text === '' ? '-' : String(text);
  return cell;
}

function monoCell(text) {
  const cell = document.createElement('td');
  const span = document.createElement('span');
  span.className = 'mono wrap';
  span.textContent = text || '-';
  cell.appendChild(span);
  return cell;
}

function emptyRow(columns, text) {
  const row = document.createElement('tr');
  const cell = document.createElement('td');
  cell.colSpan = columns;
  cell.className = 'muted';
  cell.textContent = text;
  row.appendChild(cell);
  return row;
}

function renderStatus(status) {
  state.status = status;
  $('app-version').textContent = status.version || '';
  const peers = status.peers || [];
  const connected = peers.filter(peer => peer.connected);
  const total = field => formatBytes(peers.reduce((n, peer) => n + (peer[field] || 0), 0));
  setText('updated', '更新于 ' + new Date().toLocaleTimeString());
  setText('node-heading', status.node.name || '本节点');
  setText('core-summary', status.core.running ? '运行中' : '已停止');
  $('core-summary').classList.toggle('online', status.core.running);
  setText('summary-ip', status.node.virtual_ip || status.control.lease?.virtual_ip || '未分配');
  setText('summary-network', status.control.network || (status.node.mode === 'static' ? '静态' : '未配置'));
  setText('summary-control', status.control.enabled ? (status.control.connected ? '已连接' : '未连接') : '未启用');
  setText('summary-peers', connected.length + ' / ' + peers.length);
  setText('summary-tx', total('tx_bytes'));
  setText('summary-rx', total('rx_bytes'));
  setText('direct-count', connected.filter(peer => peer.path === 'direct').length);
  setText('relay-count', connected.filter(peer => peer.path === 'relay').length);
  setText('offline-count', peers.length - connected.length);
  setText('peers-count', peers.length);
  setText('services-count', status.services?.length || 0);
  setText('routes-count', status.lan_routes?.length || 0);
  setText('status-name', status.node && status.node.name);
  setText('status-public-key', status.identity && status.identity.public_key);
  setText('status-virtual-ip', status.node && status.node.virtual_ip);
  setText('status-mode', modeLabel(status.node && status.node.mode));
  setText('status-config-path', status.node && status.node.config_path);
  setText('status-config-exists', status.node && status.node.config_exists ? '是' : '否');
  setText('status-config-error', status.node && status.node.config_error);
  setText('status-version', status.version);
  setText('status-core-state', status.core && status.core.running ? '运行中' : '已停止');
  setText('status-started', formatTime(status.core && status.core.started_at));
  setText('status-last-action', status.core && status.core.last_action ? actionLabel(status.core.last_action) + ' @ ' + formatTime(status.core.last_action_at) : '');
  setText('status-last-error', status.core && status.core.last_error);
  const control = status.control || {};
  setText('status-control-enabled', control.enabled ? '是' : '否');
  setText('status-control-connected', control.connected ? '是' : '否');
  setText('status-control-network', control.network);
  if (control.lease) {
    setText('status-lease', control.lease.virtual_ip + ' (' + control.lease.network + ')');
    setText('status-ttl', String(control.lease.remaining_seconds || 0) + ' 秒');
  } else {
    setText('status-lease', '');
    setText('status-ttl', '');
  }
  setText('status-unknown-drops', status.unknown_drops || 0);
  renderStatusPeers(status.peers || []);
  renderStatusServices(status.services || []);
  renderStatusRoutes(status.lan_routes || []);
  updateButtons();
}

function modeLabel(mode) {
  if (mode === 'control') return '控制面';
  if (mode === 'static') return '静态';
  return mode || '-';
}

function actionLabel(action) {
  return ({ start: '启动', stop: '停止', restart: '重启' }[action] || action || '-');
}

function updateButtons() {
  const running = state.status?.core.running;
  $('start-button').disabled = state.busy || running;
  $('stop-button').disabled = $('restart-button').disabled = state.busy || !running;
  $('join-button').disabled = state.busy;
}

function appendRow(body, row) {
  const headers = body.closest('table').tHead.rows[0].cells;
  Array.from(row.cells).forEach((cell, i) => {
    const label = headers[i].textContent;
    if (!label) return;
    cell.dataset.label = label;
    cell.querySelector('input,select')?.setAttribute('aria-label', label);
  });
  body.append(row);
}

function renderStatusPeers(peers) {
  const body = $('status-peers');
  body.replaceChildren();
  if (!peers.length) {
    body.appendChild(emptyRow(9, '尚未配置或同步对端。'));
    return;
  }
  peers.forEach((peer) => {
    const row = document.createElement('tr');
    row.appendChild(td(peer.name, 'wrap'));
    row.appendChild(td(peer.virtual_ip));
    row.appendChild(monoCell(peer.public_key));
    let path = '-';
    if (peer.connected) path = peer.path || '已连接';
    else if (peer.force_relay) path = '中继（离线）';
    else if (peer.relay_allowed) path = '直连/中继（离线）';
    row.appendChild(td(path));
    row.appendChild(td(peer.connected ? '是' : '否'));
    row.appendChild(td(peer.tx_packets + ' / ' + formatBytes(peer.tx_bytes)));
    row.appendChild(td(peer.rx_packets + ' / ' + formatBytes(peer.rx_bytes)));
    row.appendChild(td((peer.tx_drops || 0) + ' / ' + (peer.rx_drops || 0)));
    row.appendChild(td((peer.lan_routes || []).join(', '), 'wrap'));
    appendRow(body, row);
  });
}

function renderStatusServices(services) {
  const body = $('status-services');
  body.replaceChildren();
  if (!services.length) {
    body.appendChild(emptyRow(4, '暂无已发布服务。'));
    return;
  }
  services.forEach((service) => {
    const row = document.createElement('tr');
    row.appendChild(td(service.name));
    row.appendChild(td(service.protocol));
    row.appendChild(td(service.port));
    row.appendChild(td((service.allowed_peers || []).join(', '), 'wrap mono'));
    appendRow(body, row);
  });
}

function renderStatusRoutes(routes) {
  const body = $('status-routes');
  body.replaceChildren();
  if (!routes.length) {
    body.appendChild(emptyRow(4, '暂无已发布 LAN 网关路由。'));
    return;
  }
  routes.forEach((route) => {
    const row = document.createElement('tr');
    row.appendChild(td(route.name));
    row.appendChild(td(route.cidr));
    row.appendChild(td(route.masquerade ? '是' : '否'));
    row.appendChild(td((route.allowed_peers || []).join(', '), 'wrap mono'));
    appendRow(body, row);
  });
}

async function refreshStatus() {
  try {
    const status = await api('/api/status');
    renderStatus(status);
    if (!state.busy) $('status-message').textContent = '';
  } catch (err) {
    if (err.message !== 'unauthorized') setMessage('status-message', '状态不可用：' + err.message, true);
  }
}

function knownPeers() {
  const map = new Map();
  if (state.config && Array.isArray(state.config.peers)) {
    state.config.peers.forEach((peer) => {
      if (peer && peer.public_key) map.set(peer.public_key, peer.name || '对端');
    });
  }
  if (state.status && Array.isArray(state.status.peers)) {
    state.status.peers.forEach((peer) => {
      if (peer && peer.public_key && !map.has(peer.public_key)) map.set(peer.public_key, peer.name || '对端');
    });
  }
  return map;
}

function makeAllowedSelect(selected) {
  const select = document.createElement('select');
  select.multiple = true;
  select.className = 'allowed-peers';
  const keys = knownPeers();
  const values = Array.from(new Set((selected || []).concat(Array.from(keys.keys()))));
  values.forEach((key) => {
    if (!key) return;
    const option = document.createElement('option');
    option.value = key;
    const name = keys.get(key) || '';
    option.textContent = name ? (name + ' · ' + key.slice(0, 12) + '…') : key;
    option.title = key;
    option.selected = (selected || []).includes(key);
    select.appendChild(option);
  });
  return select;
}

function selectedValues(select) {
  return Array.from(select.options).filter((option) => option.selected).map((option) => option.value);
}

function configDefaults() {
  const status = state.status;
  return {
    name: (status && status.node && status.node.name) || '节点',
    tun: 'ltmesh0',
    mtu: 1200,
    udp_listen: '0.0.0.0:0',
    peers: [],
    services: [],
    lan_routes: [],
  };
}

function setInputValue(id, value) {
  const el = $(id);
  if (el) el.value = value === undefined || value === null ? '' : String(value);
}

// Keep the invite in memory for round-trips, never in the JSON editor.
function renderJSON() {
  const { invite, ...visible } = state.config;
  $('config-json').value = JSON.stringify(visible, null, 2);
  $('structured-config').inert = false;
}

function readJSON() {
  const cfg = JSON.parse($('config-json').value);
  if (!cfg || Array.isArray(cfg) || typeof cfg !== 'object') throw new Error('期望一个 JSON 对象。');
  if (cfg.control && cfg.invite === undefined && cfg.control === state.config?.control &&
      cfg.control_key === state.config.control_key && cfg.network === state.config.network && state.config.invite) {
    cfg.invite = state.config.invite;
  }
  return cfg;
}

function renderConfigForm(mode) {
  const cfg = state.config || {};
  setInputValue('cfg-name', cfg.name);
  setInputValue('cfg-virtual-ip', cfg.virtual_ip);
  setInputValue('cfg-control', cfg.control);
  setInputValue('cfg-control-key', cfg.control_key);
  setInputValue('cfg-network', cfg.network);
  setInputValue('cfg-preferred-vip', cfg.preferred_virtual_ip);
  setInputValue('cfg-rendezvous', cfg.rendezvous);
  setInputValue('cfg-server-key', cfg.server_key);
  setInputValue('cfg-relay', cfg.relay);
  setInputValue('cfg-relay-key', cfg.relay_key);
  setInputValue('cfg-tun', cfg.tun);
  setInputValue('cfg-mtu', cfg.mtu);
  setInputValue('cfg-udp-listen', cfg.udp_listen);
  setInputValue('cfg-rendezvous-wait', cfg.rendezvous_wait);
  setInputValue('cfg-punch-timeout', cfg.punch_timeout);
  setInputValue('cfg-relay-wait', cfg.relay_wait);
  $('cfg-force-relay').checked = Boolean(cfg.force_relay);
  setInputValue('cfg-lan-interface', cfg.lan_interface);
  const control = Boolean(cfg.control || cfg.control_key || cfg.network || cfg.preferred_virtual_ip);
  $('cfg-mode').value = mode || (control ? 'control' : 'static');
  const isControl = $('cfg-mode').value === 'control';
  document.querySelectorAll('.control').forEach(label => { label.hidden = !isControl; });
  $('peer-editor').hidden = isControl;
  renderConfigPeers();
  renderConfigServices();
  renderConfigRoutes();
  renderJSON();
}

function renderConfigPeers() {
  const body = $('config-peers');
  body.replaceChildren();
  const peers = (state.config && Array.isArray(state.config.peers)) ? state.config.peers : [];
  peers.forEach((peer, index) => {
    const row = document.createElement('tr');
    row.appendChild(inputCell('peer-name', peer.name || ''));
    row.appendChild(inputCell('peer-key', peer.public_key || '', 'mono'));
    row.appendChild(inputCell('peer-ip', peer.virtual_ip || ''));
    const relayCell = document.createElement('td');
    const relay = document.createElement('select');
    relay.className = 'peer-relay';
    [['', '默认'], ['true', '允许中继'], ['false', '仅直连']].forEach(([value, text]) => {
      const option = document.createElement('option');
      option.value = value;
      option.textContent = text;
      if ((peer.relay === true && value === 'true') || (peer.relay === false && value === 'false') || (peer.relay === undefined && value === '')) option.selected = true;
      relay.appendChild(option);
    });
    relayCell.appendChild(relay);
    row.appendChild(relayCell);
    const forceCell = document.createElement('td');
    const force = document.createElement('input');
    force.type = 'checkbox';
    force.className = 'peer-force';
    force.checked = Boolean(peer.force_relay);
    forceCell.appendChild(force);
    row.appendChild(forceCell);
    const routes = document.createElement('td');
    const routesInput = document.createElement('input');
    routesInput.type = 'text';
    routesInput.className = 'peer-lan-routes';
    routesInput.placeholder = '192.168.2.0/24, ...';
    routesInput.value = (peer.lan_routes || []).join(', ');
    routes.appendChild(routesInput);
    row.appendChild(routes);
    const action = document.createElement('td');
    const remove = document.createElement('button');
    remove.type = 'button';
    remove.className = 'danger';
    remove.textContent = '移除';
    remove.addEventListener('click', () => {
      if (!window.confirm('从表单移除此项？保存配置后才会生效。')) return;
      state.config = readStructuredConfig();
      state.config.peers.splice(index, 1);
      renderConfigForm();
    });
    action.appendChild(remove);
    row.appendChild(action);
    appendRow(body, row);
  });
}

function inputCell(className, value, extraClass) {
  const cell = document.createElement('td');
  const input = document.createElement('input');
  input.type = 'text';
  input.className = className + (extraClass ? ' ' + extraClass : '');
  input.value = value;
  cell.appendChild(input);
  return cell;
}

function renderConfigServices() {
  const body = $('config-services');
  body.replaceChildren();
  const services = (state.config && Array.isArray(state.config.services)) ? state.config.services : [];
  services.forEach((service, index) => {
    const row = document.createElement('tr');
    row.appendChild(inputCell('service-name', service.name || ''));
    const protocolCell = document.createElement('td');
    const protocol = document.createElement('select');
    protocol.className = 'service-protocol';
    ['tcp', 'udp'].forEach((value) => {
      const option = document.createElement('option');
      option.value = value;
      option.textContent = value;
      if ((service.protocol || 'tcp') === value) option.selected = true;
      protocol.appendChild(option);
    });
    protocolCell.appendChild(protocol);
    row.appendChild(protocolCell);
    row.appendChild(inputCell('service-port', service.port || ''));
    const peerCell = document.createElement('td');
    const select = makeAllowedSelect(service.allowed_peers || []);
    select.classList.add('service-allowed');
    peerCell.appendChild(select);
    row.appendChild(peerCell);
    const action = document.createElement('td');
    const remove = document.createElement('button');
    remove.type = 'button';
    remove.className = 'danger';
    remove.textContent = '移除';
    remove.addEventListener('click', () => {
      if (!window.confirm('从表单移除此项？保存配置后才会生效。')) return;
      state.config = readStructuredConfig();
      state.config.services.splice(index, 1);
      renderConfigForm();
    });
    action.appendChild(remove);
    row.appendChild(action);
    appendRow(body, row);
  });
}

function renderConfigRoutes() {
  const body = $('config-routes');
  body.replaceChildren();
  const routes = (state.config && Array.isArray(state.config.lan_routes)) ? state.config.lan_routes : [];
  routes.forEach((route, index) => {
    const row = document.createElement('tr');
    row.appendChild(inputCell('route-name', route.name || ''));
    row.appendChild(inputCell('route-cidr', route.cidr || ''));
    const masqCell = document.createElement('td');
    const masq = document.createElement('input');
    masq.type = 'checkbox';
    masq.className = 'route-masquerade';
    masq.checked = Boolean(route.masquerade);
    masqCell.appendChild(masq);
    row.appendChild(masqCell);
    const peerCell = document.createElement('td');
    const select = makeAllowedSelect(route.allowed_peers || []);
    select.classList.add('route-allowed');
    peerCell.appendChild(select);
    row.appendChild(peerCell);
    const action = document.createElement('td');
    const remove = document.createElement('button');
    remove.type = 'button';
    remove.className = 'danger';
    remove.textContent = '移除';
    remove.addEventListener('click', () => {
      if (!window.confirm('从表单移除此项？保存配置后才会生效。')) return;
      state.config = readStructuredConfig();
      state.config.lan_routes.splice(index, 1);
      renderConfigForm();
    });
    action.appendChild(remove);
    row.appendChild(action);
    appendRow(body, row);
  });
}

function readStructuredConfig() {
  const cfg = {};
  const text = (id) => $(id).value.trim();
  const setString = (key, id) => { const value = text(id); if (value !== '') cfg[key] = value; };
  setString('name', 'cfg-name');
  setString('virtual_ip', 'cfg-virtual-ip');
  setString('control', 'cfg-control');
  setString('control_key', 'cfg-control-key');
  setString('network', 'cfg-network');
  setString('preferred_virtual_ip', 'cfg-preferred-vip');
  setString('rendezvous', 'cfg-rendezvous');
  setString('server_key', 'cfg-server-key');
  setString('relay', 'cfg-relay');
  setString('relay_key', 'cfg-relay-key');
  setString('tun', 'cfg-tun');
  setString('udp_listen', 'cfg-udp-listen');
  setString('rendezvous_wait', 'cfg-rendezvous-wait');
  setString('punch_timeout', 'cfg-punch-timeout');
  setString('relay_wait', 'cfg-relay-wait');
  setString('lan_interface', 'cfg-lan-interface');
  const mtu = text('cfg-mtu');
  if (mtu !== '') cfg.mtu = Number(mtu);
  if ($('cfg-force-relay').checked) cfg.force_relay = true;
  cfg.peers = Array.from(document.querySelectorAll('#config-peers tr')).map((row) => {
    const peer = {};
    const name = row.querySelector('.peer-name').value.trim();
    const key = row.querySelector('.peer-key').value.trim();
    const ip = row.querySelector('.peer-ip').value.trim();
    if (name) peer.name = name;
    if (key) peer.public_key = key;
    if (ip) peer.virtual_ip = ip;
    const relay = row.querySelector('.peer-relay').value;
    if (relay === 'true') peer.relay = true;
    if (relay === 'false') peer.relay = false;
    if (row.querySelector('.peer-force').checked) peer.force_relay = true;
    const routes = row.querySelector('.peer-lan-routes').value.split(',').map((value) => value.trim()).filter(Boolean);
    if (routes.length) peer.lan_routes = routes;
    return peer;
  });
  cfg.services = Array.from(document.querySelectorAll('#config-services tr')).map((row) => {
    const service = {
      name: row.querySelector('.service-name').value.trim(),
      protocol: row.querySelector('.service-protocol').value,
      port: Number(row.querySelector('.service-port').value),
      allowed_peers: selectedValues(row.querySelector('.service-allowed')),
    };
    if (!service.allowed_peers.length) delete service.allowed_peers;
    return service;
  });
  cfg.lan_routes = Array.from(document.querySelectorAll('#config-routes tr')).map((row) => {
    const route = {
      name: row.querySelector('.route-name').value.trim(),
      cidr: row.querySelector('.route-cidr').value.trim(),
      allowed_peers: selectedValues(row.querySelector('.route-allowed')),
      masquerade: row.querySelector('.route-masquerade').checked,
    };
    if (!route.allowed_peers.length) delete route.allowed_peers;
    return route;
  });
  if (cfg.control && state.config?.invite && cfg.control === state.config.control &&
      cfg.control_key === state.config.control_key && cfg.network === state.config.network) cfg.invite = state.config.invite;
  if (!cfg.peers.length) cfg.peers = [];
  if (!cfg.services.length) cfg.services = [];
  if (!cfg.lan_routes.length) cfg.lan_routes = [];
  return cfg;
}

function onStructuredChange() {
  if (!state.config) return;
  state.config = readStructuredConfig();
  renderJSON();
}

function renderConfigView(view) {
  state.configView = view;
  $('rollback-button').disabled = !view.backup_exists;
  setText('config-source', view.exists ? view.path : '尚无配置。请导入邀请或保存配置。');
  $('backup-info').textContent = '备份：' + (view.backup_path || '-') + (view.backup_exists ? '（可用）' : '（无）');
  if (!view.exists) {
    setMessage('config-message', '未找到配置文件：' + view.path + '。填写表单并保存即可创建。', false);
  } else if (!view.valid) {
    setMessage('config-message', '配置文件无效：' + (view.error || '未知错误'), true);
  }
}

async function loadConfig() {
  try {
    const view = await api('/api/config');
    renderConfigView(view);
    if (view.valid && view.config) {
      state.config = view.config;
    } else {
      state.config = configDefaults();
    }
    renderConfigForm();
    if (view.valid) setMessage('config-message', '', false);
  } catch (err) {
    setMessage('config-message', '无法加载配置：' + err.message, true);
  }
  try {
    const settings = await api('/api/settings');
    state.settings = settings;
    setInputValue('settings-wintun-dll', settings.wintun_dll);
  } catch (err) {
    toast('无法加载设置：' + err.message, true);
  }
}

async function action(path, label, confirmText) {
  if (state.busy || (confirmText && !window.confirm(confirmText))) return;
  state.busy = true;
  updateButtons();
  try {
    setMessage('status-message', label + ' 请求已发送…', false);
    await api(path, { method: 'POST', confirm: Boolean(confirmText) });
    toast(label + ' 成功', false);
    await refreshStatus();
    setMessage('status-message', label + ' 成功', false);
  } catch (err) {
    if (err.message !== 'unauthorized') {
      toast(label + ' 失败：' + err.message, true);
      setMessage('status-message', label + ' 失败：' + err.message, true);
    }
  } finally {
    state.busy = false;
    updateButtons();
  }
}

let logRequest = 0;
async function refreshLogs() {
  const request = ++logRequest;
  if (!$('logs-limit').checkValidity()) return;
  try {
    const level = $('logs-level').value;
    const limit = $('logs-limit').value || '200';
    const data = await api('/api/logs?level=' + encodeURIComponent(level) + '&limit=' + encodeURIComponent(limit));
    if (request !== logRequest) return;
    const output = (data.entries || []).map((entry) => {
      const time = formatTime(entry.time);
      return '[' + time + '] [' + entry.level + '] ' + entry.message;
    }).join('\n') || '没有匹配的日志。';
    if ($('logs-output').textContent !== output) $('logs-output').textContent = output;
    $('copy-logs-button').disabled = !data.entries?.length;
  } catch (err) {
    if (err.message !== 'unauthorized') $('logs-output').textContent = '无法加载日志：' + err.message;
  }
}

function switchTab(tab) {
  $('toast').hidden = true;
  state.activeTab = tab;
  document.querySelectorAll('.tab').forEach(button => {
    const active = button.dataset.tab === tab;
    button.classList.toggle('active', active);
    button.setAttribute('aria-current', active ? 'page' : 'false');
    if (active) setText('page-title', button.textContent);
  });
  document.querySelectorAll('main section').forEach(section => { section.hidden = section.id !== tab + '-panel'; });
  $('page-title').focus({preventScroll: true});
  window.scrollTo(0, 0);
  if (tab === 'logs') refreshLogs();
}

function bindEvents() {
  $('login-form').addEventListener('submit', async (event) => {
    event.preventDefault();
    const token = $('token-input').value.trim();
    if (!token) return;
    state.token = token;
    try {
      renderStatus(await api('/api/status'));
      sessionStorage.setItem(TOKEN_KEY, token);
      $('token-input').value = '';
      showApp();
      $('login-error').textContent = '';
      await loadConfig();
    } catch (err) {
      if (err.message !== 'unauthorized') $('login-error').textContent = err.message;
    }
  });
  $('logout-button').addEventListener('click', () => {
    state.token = '';
    sessionStorage.removeItem(TOKEN_KEY);
    showLogin('');
  });
  document.querySelectorAll('.tab').forEach((button) => button.addEventListener('click', () => switchTab(button.dataset.tab)));
  $('start-button').addEventListener('click', () => action('/api/core/start', '启动核心'));
  $('stop-button').addEventListener('click', () => action('/api/core/stop', '停止核心', '停止本节点核心并移除 TUN、路由、网关规则和对端连接？'));
  $('restart-button').addEventListener('click', () => action('/api/core/restart', '重启核心', '重启本节点核心并重新安装 TUN、路由和网关规则？'));
  document.querySelectorAll('[data-open]').forEach(button => button.addEventListener('click', () => {
    switchTab(button.dataset.open);
    if (button.dataset.editor) $(button.dataset.editor).closest('fieldset').querySelector('button').focus();
    if (button.dataset.open === 'join') $('invite-link-input').focus();
  }));
  $('config-json').addEventListener('input', () => {
    $('structured-config').inert = true;
    setMessage('config-message', '应用 JSON 后可继续编辑表单。', false);
  });
  $('refresh-config-button').addEventListener('click', loadConfig);
  $('join-button').addEventListener('click', async () => {
    const link = ($('invite-link-input').value || '').trim();
    if (!link) {
      setMessage('invite-message', '请先粘贴 LTMesh 邀请链接。', true);
      return;
    }
    if (state.busy || !window.confirm('替换当前配置并启动或重启核心？')) return;
    state.busy = true;
    updateButtons();
    setMessage('invite-message', '正在导入邀请…', false);
    try {
      const view = await api('/api/join', { method: 'POST', body: JSON.stringify({ link }) });
      $('invite-link-input').value = '';
      setMessage('config-message', '');
      setMessage('invite-message', '邀请已导入；配置已保存并请求启动核心。', false);
      renderConfigView(view);
      state.config = view.config || state.config;
      renderConfigForm();
      await refreshStatus();
    } catch (err) {
      setMessage('invite-message', '加入失败：' + err.message, true);
    } finally {
      state.busy = false;
      updateButtons();
    }
  });
  $('add-peer-button').addEventListener('click', () => {
    state.config = readStructuredConfig();
    state.config.peers.push({ name: '', public_key: '', virtual_ip: '' });
    renderConfigForm();
  });
  $('add-service-button').addEventListener('click', () => {
    state.config = readStructuredConfig();
    state.config.services.push({ name: '', protocol: 'tcp', port: 8080, allowed_peers: [] });
    renderConfigForm();
  });
  $('add-route-button').addEventListener('click', () => {
    state.config = readStructuredConfig();
    state.config.lan_routes.push({ name: '', cidr: '', allowed_peers: [], masquerade: true });
    renderConfigForm();
  });
  $('structured-config').addEventListener('input', (event) => {
    if (event.target && event.target.id !== 'config-json') onStructuredChange();
  });
  $('structured-config').addEventListener('change', (event) => {
    if (event.target && event.target.id === 'config-json') return;
    if (event.target && event.target.id === 'cfg-mode') {
      const control = $('cfg-mode').value === 'control';
      const cfg = readStructuredConfig();
      if (control) {
        if ((cfg.peers || []).length && !window.confirm('切换到控制面模式并清除表单中的静态对端？')) {
          $('cfg-mode').value = 'static';
          return;
        }
        // Control fields stay as entered; control mode gets peers from the control service.
        cfg.peers = [];
      } else {
        const hasControl = cfg.control || cfg.control_key || cfg.network || cfg.preferred_virtual_ip;
        if (hasControl && !window.confirm('切换到静态模式并清除表单中的控制面字段？')) {
          $('cfg-mode').value = 'control';
          return;
        }
        delete cfg.invite; delete cfg.control; delete cfg.control_key; delete cfg.network; delete cfg.preferred_virtual_ip;
      }
      state.config = cfg;
      renderConfigForm(control ? 'control' : 'static');
      return;
    }
    onStructuredChange();
  });
  $('apply-json-button').addEventListener('click', async () => {
    let parsed;
    try { parsed = readJSON(); } catch (err) {
      setMessage('config-message', 'JSON 无效，请检查配置对象。', true);
      return;
    }
    try {
      const validation = await api('/api/config/validate', { method: 'POST', body: JSON.stringify(parsed) });
      state.config = validation.config || parsed;
      renderConfigForm();
      setMessage('config-message', 'JSON 有效，已应用到表单。', false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', '校验失败：' + err.message, true);
    }
  });
  $('validate-button').addEventListener('click', async () => {
    let parsed;
    try { parsed = readJSON(); } catch (err) {
      setMessage('config-message', 'JSON 无效，请检查配置对象。', true);
      return;
    }
    try {
      const result = await api('/api/config/validate', { method: 'POST', body: JSON.stringify(parsed) });
      const cfg = result.config || parsed;
      setMessage('config-message', '有效：' + (cfg.control ? 'control' : 'static') + ' 配置，节点 ' + cfg.name + '。保存后将以原子方式写入（会保留备份）。', false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', '校验失败：' + err.message, true);
    }
  });
  $('save-button').addEventListener('click', async () => {
    let parsed;
    try { parsed = readJSON(); } catch (err) {
      setMessage('config-message', 'JSON 无效，请检查配置对象。', true);
      return;
    }
    if (!window.confirm('保存此配置？运行中的核心会保持当前配置，直到重启。')) return;
    try {
      const view = await api('/api/config', { method: 'PUT', body: JSON.stringify(parsed) });
      renderConfigView(view);
      state.config = view.config || parsed;
      renderConfigForm();
      setMessage('config-message', '配置已保存' + (view.restart_required ? '；重启核心后生效。' : '。'), false);
      toast('配置已保存', false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', '保存失败：' + err.message, true);
    }
  });
  $('rollback-button').addEventListener('click', async () => {
    if (!window.confirm('恢复上一份配置备份？当前文件会成为新的备份。')) return;
    try {
      const view = await api('/api/config/rollback', { method: 'POST', confirm: true });
      renderConfigView(view);
      state.config = view.config || state.config;
      renderConfigForm();
      setMessage('config-message', '已恢复上一份配置' + (view.restart_required ? '；重启核心后生效。' : '。'), false);
      toast('配置已恢复', false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', '回滚失败：' + err.message, true);
    }
  });
  $('save-settings-button').addEventListener('click', async () => {
    const value = $('settings-wintun-dll').value.trim();
    try {
      const result = await api('/api/settings', { method: 'PUT', body: JSON.stringify({ wintun_dll: value }) });
      state.settings = result;
      setMessage('config-message', '设置已保存' + (result.restart_required ? '；重启核心后使用新的 Wintun DLL 路径。' : '。'), false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', '设置保存失败：' + err.message, true);
    }
  });
  $('copy-logs-button').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText($('logs-output').textContent);
      toast('日志已复制', false);
    } catch {
      toast('剪贴板不可用，请手动选择并复制日志。', true);
    }
  });
  $('refresh-logs-button').addEventListener('click', () => {
    if ($('logs-limit').reportValidity()) refreshLogs();
  });
  $('logs-level').addEventListener('change', refreshLogs);
  $('logs-limit').addEventListener('change', refreshLogs);
}

async function boot() {
  bindEvents();
  setInterval(() => {
    if (state.token && !$('app').hidden) refreshStatus();
    if (state.token && !$('app').hidden && state.activeTab === 'logs') refreshLogs();
  }, 2500);
  if (!state.token) {
    showLogin('');
    return;
  }
  try {
    renderStatus(await api('/api/status'));
    showApp();
    await loadConfig();
  } catch (err) {
    if (err.message !== 'unauthorized') showLogin(err.message);
    else showLogin('');
  }
}

boot();
