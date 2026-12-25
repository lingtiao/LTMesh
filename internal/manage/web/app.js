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
    showLogin('The management token is missing or incorrect.');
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
  setText('updated', 'Updated ' + new Date().toLocaleTimeString());
  setText('node-heading', status.node.name || 'Local node');
  setText('core-summary', status.core.running ? 'Running' : 'Stopped');
  $('core-summary').classList.toggle('online', status.core.running);
  setText('summary-ip', status.node.virtual_ip || status.control.lease?.virtual_ip || 'Not assigned');
  setText('summary-network', status.control.network || (status.node.mode === 'static' ? 'Static' : 'Not configured'));
  setText('summary-control', status.control.enabled ? (status.control.connected ? 'Connected' : 'Disconnected') : 'Disabled');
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
  setText('status-mode', status.node && status.node.mode);
  setText('status-config-path', status.node && status.node.config_path);
  setText('status-config-exists', status.node && status.node.config_exists ? 'yes' : 'no');
  setText('status-config-error', status.node && status.node.config_error);
  setText('status-version', status.version);
  setText('status-core-state', status.core && status.core.running ? 'running' : 'stopped');
  setText('status-started', formatTime(status.core && status.core.started_at));
  setText('status-last-action', status.core && status.core.last_action ? status.core.last_action + ' @ ' + formatTime(status.core.last_action_at) : '');
  setText('status-last-error', status.core && status.core.last_error);
  const control = status.control || {};
  setText('status-control-enabled', control.enabled ? 'yes' : 'no');
  setText('status-control-connected', control.connected ? 'yes' : 'no');
  setText('status-control-network', control.network);
  if (control.lease) {
    setText('status-lease', control.lease.virtual_ip + ' (' + control.lease.network + ')');
    setText('status-ttl', String(control.lease.remaining_seconds || 0) + ' s');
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
    body.appendChild(emptyRow(9, 'No peers configured/synchronized yet.'));
    return;
  }
  peers.forEach((peer) => {
    const row = document.createElement('tr');
    row.appendChild(td(peer.name, 'wrap'));
    row.appendChild(td(peer.virtual_ip));
    row.appendChild(monoCell(peer.public_key));
    let path = '-';
    if (peer.connected) path = peer.path || 'connected';
    else if (peer.force_relay) path = 'relay (offline)';
    else if (peer.relay_allowed) path = 'direct/relay (offline)';
    row.appendChild(td(path));
    row.appendChild(td(peer.connected ? 'yes' : 'no'));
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
    body.appendChild(emptyRow(4, 'No services published.'));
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
    body.appendChild(emptyRow(4, 'No LAN gateway routes published.'));
    return;
  }
  routes.forEach((route) => {
    const row = document.createElement('tr');
    row.appendChild(td(route.name));
    row.appendChild(td(route.cidr));
    row.appendChild(td(route.masquerade ? 'yes' : 'no'));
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
    if (err.message !== 'unauthorized') setMessage('status-message', 'Status unavailable: ' + err.message, true);
  }
}

function knownPeers() {
  const map = new Map();
  if (state.config && Array.isArray(state.config.peers)) {
    state.config.peers.forEach((peer) => {
      if (peer && peer.public_key) map.set(peer.public_key, peer.name || 'peer');
    });
  }
  if (state.status && Array.isArray(state.status.peers)) {
    state.status.peers.forEach((peer) => {
      if (peer && peer.public_key && !map.has(peer.public_key)) map.set(peer.public_key, peer.name || 'peer');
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
    name: (status && status.node && status.node.name) || 'node',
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
  if (!cfg || Array.isArray(cfg) || typeof cfg !== 'object') throw new Error('Expected an object.');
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
    [['', 'default'], ['true', 'relay allowed'], ['false', 'direct only']].forEach(([value, text]) => {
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
    remove.textContent = 'Remove';
    remove.addEventListener('click', () => {
      if (!window.confirm('Remove this entry from the form? Save the configuration to apply the change.')) return;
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
    remove.textContent = 'Remove';
    remove.addEventListener('click', () => {
      if (!window.confirm('Remove this entry from the form? Save the configuration to apply the change.')) return;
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
    remove.textContent = 'Remove';
    remove.addEventListener('click', () => {
      if (!window.confirm('Remove this entry from the form? Save the configuration to apply the change.')) return;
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
  setText('config-source', view.exists ? view.path : 'No configuration yet. Import an invite or save a configuration.');
  $('backup-info').textContent = 'Backup: ' + (view.backup_path || '-') + (view.backup_exists ? ' (available)' : ' (none)');
  if (!view.exists) {
    setMessage('config-message', 'No config file at ' + view.path + '. Fill the form and save to create it.', false);
  } else if (!view.valid) {
    setMessage('config-message', 'The config file is invalid: ' + (view.error || 'unknown error'), true);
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
    setMessage('config-message', 'Could not load configuration: ' + err.message, true);
  }
  try {
    const settings = await api('/api/settings');
    state.settings = settings;
    setInputValue('settings-wintun-dll', settings.wintun_dll);
  } catch (err) {
    toast('Could not load settings: ' + err.message, true);
  }
}

async function action(path, label, confirmText) {
  if (state.busy || (confirmText && !window.confirm(confirmText))) return;
  state.busy = true;
  updateButtons();
  try {
    setMessage('status-message', label + ' requested...', false);
    await api(path, { method: 'POST', confirm: Boolean(confirmText) });
    toast(label + ' succeeded', false);
    await refreshStatus();
    setMessage('status-message', label + ' succeeded', false);
  } catch (err) {
    if (err.message !== 'unauthorized') {
      toast(label + ' failed: ' + err.message, true);
      setMessage('status-message', label + ' failed: ' + err.message, true);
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
    }).join('\n') || 'No matching log entries.';
    if ($('logs-output').textContent !== output) $('logs-output').textContent = output;
    $('copy-logs-button').disabled = !data.entries?.length;
  } catch (err) {
    if (err.message !== 'unauthorized') $('logs-output').textContent = 'Could not load logs: ' + err.message;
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
  $('start-button').addEventListener('click', () => action('/api/core/start', 'Start core'));
  $('stop-button').addEventListener('click', () => action('/api/core/stop', 'Stop core', 'Stop the local core and remove its TUN, routes, gateway rules, and peer links?'));
  $('restart-button').addEventListener('click', () => action('/api/core/restart', 'Restart core', 'Restart the local core and reinstall its TUN, routes, and gateway rules?'));
  document.querySelectorAll('[data-open]').forEach(button => button.addEventListener('click', () => {
    switchTab(button.dataset.open);
    if (button.dataset.editor) $(button.dataset.editor).closest('fieldset').querySelector('button').focus();
    if (button.dataset.open === 'join') $('invite-link-input').focus();
  }));
  $('config-json').addEventListener('input', () => {
    $('structured-config').inert = true;
    setMessage('config-message', 'Apply JSON to resume editing the form.', false);
  });
  $('refresh-config-button').addEventListener('click', loadConfig);
  $('join-button').addEventListener('click', async () => {
    const link = ($('invite-link-input').value || '').trim();
    if (!link) {
      setMessage('invite-message', 'Paste a ltmesh://join link first.', true);
      return;
    }
    if (state.busy || !window.confirm('Replace the current configuration and start or restart the core?')) return;
    state.busy = true;
    updateButtons();
    setMessage('invite-message', 'Importing invite…', false);
    try {
      const view = await api('/api/join', { method: 'POST', body: JSON.stringify({ link }) });
      $('invite-link-input').value = '';
      setMessage('config-message', '');
      setMessage('invite-message', 'Invite imported; configuration saved and core start requested.', false);
      renderConfigView(view);
      state.config = view.config || state.config;
      renderConfigForm();
      await refreshStatus();
    } catch (err) {
      setMessage('invite-message', 'Join failed: ' + err.message, true);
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
        if ((cfg.peers || []).length && !window.confirm('Switch to control mode and clear static peer rows from the form?')) {
          $('cfg-mode').value = 'static';
          return;
        }
        // Control fields stay as entered; control mode gets peers from the control service.
        cfg.peers = [];
      } else {
        const hasControl = cfg.control || cfg.control_key || cfg.network || cfg.preferred_virtual_ip;
        if (hasControl && !window.confirm('Switch to static mode and clear control-plane fields from the form?')) {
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
      setMessage('config-message', 'Invalid JSON. Check the configuration object.', true);
      return;
    }
    try {
      const validation = await api('/api/config/validate', { method: 'POST', body: JSON.stringify(parsed) });
      state.config = validation.config || parsed;
      renderConfigForm();
      setMessage('config-message', 'JSON is valid and applied to the form.', false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', 'Validation failed: ' + err.message, true);
    }
  });
  $('validate-button').addEventListener('click', async () => {
    let parsed;
    try { parsed = readJSON(); } catch (err) {
      setMessage('config-message', 'Invalid JSON. Check the configuration object.', true);
      return;
    }
    try {
      const result = await api('/api/config/validate', { method: 'POST', body: JSON.stringify(parsed) });
      const cfg = result.config || parsed;
      setMessage('config-message', 'Valid ' + (cfg.control ? 'control' : 'static') + ' configuration for ' + cfg.name + '. Save it to write atomically (a backup is kept).', false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', 'Validation failed: ' + err.message, true);
    }
  });
  $('save-button').addEventListener('click', async () => {
    let parsed;
    try { parsed = readJSON(); } catch (err) {
      setMessage('config-message', 'Invalid JSON. Check the configuration object.', true);
      return;
    }
    if (!window.confirm('Save this configuration? The running core keeps its current configuration until restarted.')) return;
    try {
      const view = await api('/api/config', { method: 'PUT', body: JSON.stringify(parsed) });
      renderConfigView(view);
      state.config = view.config || parsed;
      renderConfigForm();
      setMessage('config-message', 'Configuration saved' + (view.restart_required ? '; restart the core to apply it.' : '.'), false);
      toast('Configuration saved', false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', 'Save failed: ' + err.message, true);
    }
  });
  $('rollback-button').addEventListener('click', async () => {
    if (!window.confirm('Restore the previous configuration backup? The current file becomes the new backup.')) return;
    try {
      const view = await api('/api/config/rollback', { method: 'POST', confirm: true });
      renderConfigView(view);
      state.config = view.config || state.config;
      renderConfigForm();
      setMessage('config-message', 'Previous configuration restored' + (view.restart_required ? '; restart the core to apply it.' : '.'), false);
      toast('Configuration restored', false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', 'Rollback failed: ' + err.message, true);
    }
  });
  $('save-settings-button').addEventListener('click', async () => {
    const value = $('settings-wintun-dll').value.trim();
    try {
      const result = await api('/api/settings', { method: 'PUT', body: JSON.stringify({ wintun_dll: value }) });
      state.settings = result;
      setMessage('config-message', 'Settings saved' + (result.restart_required ? '; restart the core to use the new Wintun DLL path.' : '.'), false);
    } catch (err) {
      if (err.message !== 'unauthorized') setMessage('config-message', 'Settings save failed: ' + err.message, true);
    }
  });
  $('copy-logs-button').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText($('logs-output').textContent);
      toast('Logs copied', false);
    } catch {
      toast('Clipboard unavailable. Select and copy the logs manually.', true);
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
