"use strict";

const $ = id => document.getElementById(id);
const tokenKey = "ltmesh-control-admin-token";
const tabs = document.querySelectorAll("[data-page]");
let currentNetwork, networks = [], busy = false, toastTimer;
const networkPath = id => "/api/networks/" + encodeURIComponent(id);

async function request(path, data) {
  const headers = { Accept: "application/json", Authorization: "Bearer " + sessionStorage.getItem(tokenKey) };
  const options = { headers };
  if (data !== undefined) {
    headers["Content-Type"] = "application/json";
    headers["X-LTmesh-CSRF"] = "1";
    options.method = "POST";
    options.body = JSON.stringify(data);
  }
  const response = await fetch(path, options);
  const result = await response.json();
  if (!response.ok) throw new Error(result.error || `HTTP ${response.status}`);
  return result;
}

function element(tag, text, className = "") {
  const node = document.createElement(tag);
  node.textContent = text ?? "";
  node.className = className;
  return node;
}

function table(id, headings, rows, empty) {
  const container = $(id);
  if (!rows.length) {
    container.replaceChildren(element("div", empty, "empty"));
    return;
  }
  const grid = document.createElement("table");
  const head = grid.createTHead().insertRow();
  for (const heading of headings) head.append(element("th", heading));
  const body = grid.createTBody();
  for (const values of rows) {
    const row = body.insertRow();
    for (const value of values) row.insertCell().append(value ?? "—");
  }
  container.replaceChildren(grid);
}

function notify(message) {
  clearTimeout(toastTimer);
  $("toast").textContent = message;
  toastTimer = setTimeout(() => { $("toast").textContent = ""; }, 3000);
}

// Serialize navigation, writes and refreshes so an old result never targets a new network.
async function run(task) {
  if (busy) return;
  busy = true;
  $("error").hidden = true;
  $("app").setAttribute("aria-busy", "true");
  $("refresh-btn").textContent = "Loading…";
  $("login-btn").disabled = true;
  $("login-btn").textContent = "Connecting…";
  $("network-detail").inert = true;
  try {
    await task();
  } catch (error) {
    if ($("app").hidden) {
      sessionStorage.removeItem(tokenKey);
      $("login-error").textContent = "Login failed: " + error.message;
    } else {
      $("error").firstElementChild.textContent = error.message + " · Displayed data may be stale.";
      $("error").hidden = false;
      $("error").scrollIntoView({ block: "nearest" });
    }
  } finally {
    busy = false;
    $("network-detail").inert = false;
    $("app").removeAttribute("aria-busy");
    $("refresh-btn").textContent = "Refresh";
    $("login-btn").textContent = "Open admin";
    $("login-btn").disabled = false;
  }
}

function renderNetworks() {
  const query = $("filter").value.trim().toLowerCase();
  const matches = networks.filter(n => [n.id, n.name, n.cidr].join(" ").toLowerCase().includes(query));
  const rows = matches.map(n => {
    const open = element("button", n.id, "secondary");
    return [open, n.name || "—", n.cidr, `${n.pool_start}–${n.pool_end}`, n.member_count, n.lease_count, n.invite_count];
  });
  table("networks", ["Network ID", "Name", "CIDR", "Address pool", "Members", "Leases", "All invites"], rows,
    query ? "No matching networks. Clear the filter to see all." : "No networks configured.");
  rows.forEach(([button], i) => {
    const row = button.closest("tr");
    const id = matches[i].id;
    row.className = "network-row" + (id === currentNetwork ? " selected" : "");
    row.onclick = () => run(async () => {
      const detail = await request(networkPath(id));
      renderDetail(detail);
      renderNetworks();
      requestAnimationFrame(() => {
        $("network-title").focus({ preventScroll: true });
        $("network-detail").scrollIntoView();
      });
    });
  });
}

async function refreshStatus() {
  const previous = $("stats").querySelector("strong");
  if (previous) previous.textContent = "Checking…";
  let status;
  try {
    status = await request("/api/status");
  } catch (error) {
    if (previous) previous.textContent = "Unavailable";
    throw error;
  }
  $("login").hidden = true;
  $("app").hidden = false;
  $("status-line").textContent = `v${status.version} · ${status.public_key.slice(0, 16)}…`;
  const adv = status.advertised || {};
  const endpoint = (label, value, key) => {
    const block = element("div");
    block.append(element("dt", label), element("dd", value || "Not configured"));
    if (key) block.append(element("small", `Key ${key.slice(0, 16)}…`));
    return block;
  };
  $("advertised").replaceChildren(endpoint("Control", adv.control), endpoint("Relay", adv.relay, adv.relay_key),
    endpoint("Rendezvous", adv.rendezvous, adv.server_key), endpoint("force_relay", adv.force_relay ? "On" : "Off"));
  if (!adv.control) $("advertised").append(element("div", "Set --advertise-control before creating invites."));
  networks = status.networks || [];
  const total = key => networks.reduce((sum, n) => sum + n[key], 0);
  const stats = [["Control", "Online"], ["Networks", networks.length], ["Members", total("member_count")],
    ["Active invites", "…"], ["Leases", total("lease_count")]];
  $("stats").replaceChildren(...stats.map(([label, value]) => {
    const card = element("div", label, "stat");
    card.append(element("strong", value));
    return card;
  }));
  renderNetworks();
  const selected = networks.find(n => n.id === currentNetwork) || networks[0];
  if (!selected) $("network-detail").hidden = true;
  // Summary counts include revoked and expired invites. Only fetch details where needed.
  let active = 0;
  const count = detail => (detail.invites || []).filter(invite => invite.status === "active").length;
  const metric = $("stats").children[3].lastElementChild;
  try {
    if (selected) {
      const detail = await request(networkPath(selected.id));
      active += count(detail);
      renderDetail(detail);
      renderNetworks();
    }
    const others = networks.filter(n => n.invite_count && n.id !== selected.id);
    for (let i = 0; i < others.length; i += 4) {
      const batch = await Promise.all(others.slice(i, i + 4).map(n => request(networkPath(n.id))));
      for (const detail of batch) active += count(detail);
    }
    metric.textContent = active;
  } catch (error) {
    metric.textContent = "Unknown";
    throw error;
  }
}

function selectPage(page) {
  for (const button of tabs) button.setAttribute("aria-pressed", String(button.dataset.page === page));
  for (const panel of document.querySelectorAll("[data-panel]")) panel.hidden = panel.dataset.panel !== page;
}
for (const button of tabs) button.onclick = () => selectPage(button.dataset.page);

function destructive(label, className, question, path, body) {
  const button = element("button", label, "danger " + className);
  button.onclick = () => {
    if (!confirm(question)) return;
    run(async () => {
      await request(path, body);
      notify("Revoked");
      await refreshStatus();
    });
  };
  return button;
}

function renderDetail(detail) {
  if (currentNetwork !== detail.id) {
    selectPage("members");
    $("add-member-form").reset();
    $("invite-form").reset();
  }
  currentNetwork = detail.id;
  const path = networkPath(currentNetwork);
  $("network-detail").hidden = false;
  $("network-title").textContent = "Network " + detail.id + (detail.name ? " — " + detail.name : "");
  $("network-summary").textContent = `${detail.cidr} · Pool ${detail.pool_start}–${detail.pool_end}`;
  const members = detail.members_detail || [];
  const key = value => element("code", value);
  const ttl = m => `${m.lease_ttl_seconds ?? 0}s`;
  table("members", ["Name", "Public key", "Virtual IP", "Lease", "Source", "Action"], members.map(m => [
    m.name, key(m.public_key), m.virtual_ip || "No lease", m.has_lease ? ttl(m) : "—", m.dynamic ? "Dynamic" : "Static",
    destructive("Remove / revoke", "remove-member", `Remove ${m.name} (${m.public_key.slice(0, 12)}…) and release its lease?`,
      path + "/members/remove", { public_key: m.public_key })
  ]), "No members. Add a public key or create an invite.");
  $("revoked").textContent = (detail.revoked || []).join("\n") || "No revoked keys";
  table("leases", ["Name", "Virtual IP", "Remaining", "Expires", "Public key"], members.filter(m => m.has_lease)
    .map(m => [m.name, m.virtual_ip, ttl(m), m.lease_expires_at, key(m.public_key)]), "No leases.");
  const invites = detail.invites || [];
  table("invites", ["Invite ID", "Name", "Status", "Uses", "Expires", "Used by", "Action"], invites.map(i => [
    i.id, i.name || "—", element("span", i.status, i.status === "active" ? "badge active" : "badge"),
    `${i.uses} / ${i.max_uses}`, i.expires_at, (i.used_by || []).map(u => u.public_key.slice(0, 12) + "…").join(", ") || "—",
    i.revoked ? "—" : destructive("Revoke", "revoke-invite", `Revoke invite ${i.id}? This link will stop working.`,
      path + "/invites/" + encodeURIComponent(i.id) + "/revoke", {})
  ]), "No invites. Create one above to join a device.");
  table("joins", ["Joined", "Invite ID", "Public key"], invites.flatMap(i => (i.used_by || []).map(u =>
    [u.used_at, i.id, key(u.public_key)])).sort((a, b) => Date.parse(b[0]) - Date.parse(a[0])), "No recorded invitation uses.");
  const allowed = item => key((item.allowed_peers || []).join("\n") || "—");
  table("services", ["Name", "Protocol", "Port", "Owner", "Allowed peers"], (detail.services || []).map(s =>
    [s.name, s.protocol, s.port, key(s.owner_public_key), allowed(s)]), "No published services.");
  table("routes", ["Name", "CIDR", "Masquerade", "Owner", "Allowed peers"], (detail.routes || []).map(r =>
    [r.name, r.cidr, r.masquerade ? "On" : "Off", key(r.owner_public_key), allowed(r)]), "No published LAN routes.");
}

$("login-btn").onclick = () => {
  const token = $("token").value.trim();
  if (!token) { $("login-error").textContent = "Enter the admin token"; return; }
  $("token").value = "";
  sessionStorage.setItem(tokenKey, token);
  run(refreshStatus);
};
$("token").onkeydown = event => { if (event.key === "Enter") $("login-btn").click(); };
$("refresh-btn").onclick = $("retry").onclick = () => run(refreshStatus);
$("filter").oninput = renderNetworks;

$("add-member-form").onsubmit = event => {
  event.preventDefault();
  const publicKey = $("member-key").value.trim();
  if (!confirm(`Allow ${publicKey.slice(0, 12)}… to join ${currentNetwork}?`)) return;
  run(async () => {
    await request(networkPath(currentNetwork) + "/members", { name: $("member-name").value.trim(), public_key: publicKey });
    $("add-member-form").reset();
    notify("Member added or restored");
    await refreshStatus();
  });
};

const dialog = $("invite-created");
$("invite-form").onsubmit = event => {
  event.preventDefault();
  run(async () => {
    const result = await request(networkPath(currentNetwork) + "/invites", {
      name: $("invite-name").value.trim(), ttl_seconds: Number($("invite-ttl").value) * 60, max_uses: Number($("invite-uses").value)
    });
    $("invite-link").textContent = result.link;
    $("invite-qr").src = "data:image/png;base64," + result.qr_png_base64;
    dialog.showModal();
    $("invite-form").reset();
    await refreshStatus();
  });
};
$("copy-link").onclick = async () => {
  try {
    await navigator.clipboard.writeText($("invite-link").textContent);
    $("copy-status").textContent = "Link copied";
  } catch (_) {
    $("copy-status").textContent = "Clipboard unavailable; select the link manually.";
  }
};
$("close").onclick = () => dialog.close();
dialog.onclose = () => {
  $("invite-link").textContent = $("copy-status").textContent = "";
  $("invite-qr").removeAttribute("src");
};
window.addEventListener("pagehide", () => { if (dialog.open) { dialog.close(); dialog.onclose(); } });
if (sessionStorage.getItem(tokenKey)) run(refreshStatus);
