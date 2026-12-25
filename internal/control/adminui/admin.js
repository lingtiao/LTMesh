("use strict");

const $ = (id) => document.getElementById(id);
let currentNetwork = null;
const tokenKey = "ltmesh-control-admin-token";

function escapeHTML(value) {
  return String(value ?? "").replace(/[&<>"']/g, (c) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;"
  }[c]));
}

function getToken() {
  return sessionStorage.getItem(tokenKey) || "";
}

async function request(path, options = {}) {
  const headers = { Accept: "application/json" };
  headers.Authorization = "Bearer " + getToken();
  if (options.body !== undefined) {
    headers["Content-Type"] = "application/json";
    headers["X-LTmesh-CSRF"] = "1";
  }
  const response = await fetch(path, { ...options, headers });
  const text = await response.text();
  let body = null;
  try { body = text ? JSON.parse(text) : null; } catch (_) { body = { error: text }; }
  if (!response.ok) {
    throw new Error((body && body.error) || ("HTTP " + response.status));
  }
  return body;
}

function showLogin(message) {
  $("app").hidden = true;
  $("login").hidden = false;
  $("login-error").textContent = message || "";
}

function showApp() {
  $("login").hidden = true;
  $("app").hidden = false;
}

async function refreshStatus() {
  const status = await request("/api/status");
  $("status-line").textContent = "control " + status.version + " · " + status.public_key.slice(0, 16) + "…";
  const adv = status.advertised || {};
  const parts = [];
  parts.push("<p><strong>Advertised control:</strong> " + escapeHTML(adv.control || "(not configured)") + "</p>");
  if (adv.relay) parts.push("<p><strong>Relay:</strong> " + escapeHTML(adv.relay) + " · key " + escapeHTML((adv.relay_key || "").slice(0, 16)) + "…</p>");
  if (adv.rendezvous) parts.push("<p><strong>Rendezvous:</strong> " + escapeHTML(adv.rendezvous) + " · key " + escapeHTML((adv.server_key || "").slice(0, 16)) + "…</p>");
  if (!adv.control) parts.push("<p class=\"error\">Start control with --advertise-control (and relay/rendezvous) before creating invites.</p>");
  $("advertised").innerHTML = parts.join("");
  const rows = (status.networks || []).map((network) => `
    <tr class="network-row" data-id="${escapeHTML(network.id)}">
      <td>${escapeHTML(network.id)}</td>
      <td>${escapeHTML(network.name)}</td>
      <td>${escapeHTML(network.cidr)}</td>
      <td>${escapeHTML(network.pool_start)}–${escapeHTML(network.pool_end)}</td>
      <td>${network.member_count}</td>
      <td>${network.lease_count}</td>
      <td>${network.invite_count}</td>
    </tr>`).join("");
  $("networks").innerHTML = `<table><thead><tr><th>ID</th><th>Name</th><th>CIDR</th><th>Pool</th><th>Members</th><th>Leases</th><th>Invites</th></tr></thead><tbody>${rows || "<tr><td colspan=\"7\" class=\"muted\">No networks</td></tr>"}</tbody></table>`;
  document.querySelectorAll(".network-row").forEach((row) => {
    row.addEventListener("click", () => loadNetwork(row.dataset.id));
  });
  if (currentNetwork) await loadNetwork(currentNetwork);
}

async function loadNetwork(id) {
  currentNetwork = id;
  const detail = await request("/api/networks/" + encodeURIComponent(id));
  $("network-detail").hidden = false;
  $("network-title").textContent = "Network " + detail.id + (detail.name ? " — " + detail.name : "");
  $("network-summary").innerHTML = `<p>${escapeHTML(detail.cidr)} · pool ${escapeHTML(detail.pool_start)}–${escapeHTML(detail.pool_end)}</p>`;
  const memberRows = (detail.members_detail || []).map((member) => `
    <tr>
      <td>${escapeHTML(member.name)}</td>
      <td><code>${escapeHTML(member.public_key)}</code></td>
      <td>${escapeHTML(member.virtual_ip || "no lease")}</td>
      <td>${member.has_lease ? escapeHTML(member.lease_ttl_seconds) + "s" : ""}</td>
      <td>${member.dynamic ? "dynamic" : "static"}</td>
      <td><button class="danger remove-member" data-key="${escapeHTML(member.public_key)}">Remove / revoke</button></td>
    </tr>`).join("");
  $("members").innerHTML = `<table><thead><tr><th>Name</th><th>Public key</th><th>Virtual IP</th><th>Lease</th><th>Source</th><th></th></tr></thead><tbody>${memberRows || "<tr><td colspan=\"6\" class=\"muted\">No members</td></tr>"}</tbody></table>`;
  document.querySelectorAll(".remove-member").forEach((button) => {
    button.addEventListener("click", async () => {
      if (!confirm("Revoke this member and release its lease?")) return;
      try {
        await request("/api/networks/" + encodeURIComponent(id) + "/members/remove", {
          method: "POST", body: JSON.stringify({ public_key: button.dataset.key })
        });
        await refreshStatus();
      } catch (error) { alert(error.message); }
    });
  });
  $("revoked").textContent = (detail.revoked || []).join("\n") || "(none)";
  const inviteRows = (detail.invites || []).map((invite) => `
    <tr>
      <td>${escapeHTML(invite.id)}</td>
      <td>${escapeHTML(invite.name || "")}</td>
      <td>${escapeHTML(invite.status)}</td>
      <td>${escapeHTML(invite.uses)} / ${escapeHTML(invite.max_uses)}</td>
      <td>${escapeHTML(invite.expires_at || "")}</td>
      <td>${escapeHTML((invite.used_by || []).map((u) => u.public_key.slice(0, 12) + "…").join(", "))}</td>
      <td><button class="secondary revoke-invite" data-id="${escapeHTML(invite.id)}">Revoke</button></td>
    </tr>`).join("");
  $("invites").innerHTML = `<table><thead><tr><th>Invite ID</th><th>Name</th><th>Status</th><th>Uses</th><th>Expires</th><th>Used by</th><th></th></tr></thead><tbody>${inviteRows || "<tr><td colspan=\"7\" class=\"muted\">No invites</td></tr>"}</tbody></table>`;
  document.querySelectorAll(".revoke-invite").forEach((button) => {
    button.addEventListener("click", async () => {
      try {
        await request("/api/networks/" + encodeURIComponent(id) + "/invites/" + encodeURIComponent(button.dataset.id) + "/revoke", { method: "POST", body: "{}" });
        await refreshStatus();
      } catch (error) { alert(error.message); }
    });
  });
  $("services").textContent = JSON.stringify({ services: detail.services || [], routes: detail.routes || [] }, null, 2);
}

$("login-btn").addEventListener("click", async () => {
  const token = $("token").value.trim();
  if (!token) { $("login-error").textContent = "Enter the admin token"; return; }
  sessionStorage.setItem(tokenKey, token);
  try {
    showApp();
    await refreshStatus();
    $("login-error").textContent = "";
  } catch (error) {
    sessionStorage.removeItem(tokenKey);
    showLogin("Login failed: " + error.message);
  }
});

$("token").addEventListener("keydown", (event) => {
  if (event.key === "Enter") $("login-btn").click();
});

$("refresh-btn").addEventListener("click", async () => {
  try { await refreshStatus(); } catch (error) { alert(error.message); }
});

$("add-member-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  if (!currentNetwork) return;
  try {
    await request("/api/networks/" + encodeURIComponent(currentNetwork) + "/members", {
      method: "POST",
      body: JSON.stringify({ name: $("member-name").value.trim(), public_key: $("member-key").value.trim() })
    });
    $("member-name").value = "";
    $("member-key").value = "";
    await refreshStatus();
  } catch (error) { alert(error.message); }
});

$("invite-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  if (!currentNetwork) return;
  try {
    const ttlMinutes = Number($("invite-ttl").value || "60");
    const result = await request("/api/networks/" + encodeURIComponent(currentNetwork) + "/invites", {
      method: "POST",
      body: JSON.stringify({ name: $("invite-name").value.trim(), ttl_seconds: ttlMinutes * 60, max_uses: Number($("invite-uses").value || "1") })
    });
    $("invite-link").textContent = result.link;
    $("invite-qr").src = "data:image/png;base64," + result.qr_png_base64;
    $("invite-created").hidden = false;
    $("invite-form").reset();
    await refreshStatus();
  } catch (error) { alert(error.message); }
});

$("copy-link").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText($("invite-link").textContent);
  } catch (_) {
    alert("Clipboard unavailable; select the link manually.");
  }
});

(async function init() {
  if (!getToken()) { showLogin(""); return; }
  try { showApp(); await refreshStatus(); } catch (error) { showLogin(error.message); }
})();
