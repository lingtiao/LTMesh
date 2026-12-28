"use strict";

const $ = id => document.getElementById(id);
const tokenKey = "ltmesh-control-admin-token";
const tabs = document.querySelectorAll("[data-page]");
let currentNetwork, networks = [], busy = false, toastTimer;
const networkPath = id => "/api/networks/" + encodeURIComponent(id);

async function request(path, data, method) {
  const headers = { Accept: "application/json", Authorization: "Bearer " + sessionStorage.getItem(tokenKey) };
  const options = { headers };
  if (method) options.method = method;
  if ((method && method !== "GET") || data !== undefined) headers["X-LTmesh-CSRF"] = "1";
  if (data !== undefined) {
    headers["Content-Type"] = "application/json";
    if (!method) options.method = "POST";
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
  $("refresh-btn").textContent = "加载中…";
  $("login-btn").disabled = true;
  $("login-btn").textContent = "连接中…";
  $("network-detail").inert = true;
  try {
    await task();
  } catch (error) {
    if ($("app").hidden) {
      sessionStorage.removeItem(tokenKey);
      $("login-error").textContent = "登录失败：" + error.message;
    } else {
      $("error").firstElementChild.textContent = error.message + " · 当前显示的数据可能已过期。";
      $("error").hidden = false;
      $("error").scrollIntoView({ block: "nearest" });
    }
  } finally {
    busy = false;
    $("network-detail").inert = false;
    $("app").removeAttribute("aria-busy");
    $("refresh-btn").textContent = "刷新";
    $("login-btn").textContent = "打开后台";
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
  table("networks", ["网络 ID", "名称", "CIDR", "地址池", "成员", "租约", "全部邀请"], rows,
    query ? "没有匹配的网络，清空搜索条件查看全部。" : "尚未配置网络。");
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
  if (previous) previous.textContent = "检查中…";
  let status;
  try {
    status = await request("/api/status");
  } catch (error) {
    if (previous) previous.textContent = "不可用";
    throw error;
  }
  $("login").hidden = true;
  $("app").hidden = false;
  $("status-line").textContent = `v${status.version} · ${status.public_key.slice(0, 16)}…`;
  const adv = status.advertised || {};
  const endpoint = (label, value, key) => {
    const block = element("div");
    block.append(element("dt", label), element("dd", value || "未配置"));
    if (key) block.append(element("small", `密钥 ${key.slice(0, 16)}…`));
    return block;
  };
  $("advertised").replaceChildren(endpoint("控制面", adv.control), endpoint("中继", adv.relay, adv.relay_key),
    endpoint("打洞服务", adv.rendezvous, adv.server_key), endpoint("强制中继", adv.force_relay ? "开启" : "关闭"));
  if (!adv.control) $("advertised").append(element("div", "请先设置 --advertise-control 再创建邀请。"));
  networks = status.networks || [];
  const total = key => networks.reduce((sum, n) => sum + n[key], 0);
  const stats = [["控制面", "在线"], ["网络", networks.length], ["成员", total("member_count")],
    ["活跃邀请", "…"], ["租约", total("lease_count")]];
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
    metric.textContent = "未知";
    throw error;
  }
}

function selectPage(page) {
  for (const button of tabs) button.setAttribute("aria-pressed", String(button.dataset.page === page));
  for (const panel of document.querySelectorAll("[data-panel]")) panel.hidden = panel.dataset.panel !== page;
}
for (const button of tabs) button.onclick = () => selectPage(button.dataset.page);

function setMemberFixedIP(path, member) {
  const button = element("button", "固定 IP", "secondary fixed-ip-member");
  button.onclick = () => {
    const fixed = prompt("固定 IP（留空清除）", member.fixed_ip || member.virtual_ip || "");
    if (fixed === null) return;
    run(async () => {
      await request(path + "/members/fixed-ip", { public_key: member.public_key, fixed_ip: fixed.trim() });
      notify(fixed.trim() ? "固定 IP 已保存" : "固定 IP 已清除");
      await refreshStatus();
    });
  };
  return button;
}

function renameMember(path, member) {
  const button = element("button", "重命名", "secondary rename-member");
  button.onclick = () => {
    const name = prompt("新的成员名称", member.name);
    if (name === null) return;
    run(async () => {
      await request(path + "/members/rename", { public_key: member.public_key, name: name.trim() });
      notify("成员名称已修改");
      await refreshStatus();
    });
  };
  return button;
}

function removeNetwork(detail) {
  const button = element("button", "删除网络", "danger delete-network");
  button.onclick = () => {
    if (!confirm(`删除网络 ${detail.id}？该网络的成员、邀请、租约和运行配置都会被移除。`)) return;
    run(async () => {
      await request(networkPath(detail.id), undefined, "DELETE");
      currentNetwork = null;
      $("network-detail").hidden = true;
      notify("网络已删除");
      await refreshStatus();
    });
  };
  return button;
}

function destructive(label, className, question, path, body) {
  const button = element("button", label, "danger " + className);
  button.onclick = () => {
    if (!confirm(question)) return;
    run(async () => {
      await request(path, body);
      notify("已撤销");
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
  $("network-title").textContent = "网络 " + detail.id + (detail.name ? " — " + detail.name : "");
  $("network-delete-slot").replaceChildren(removeNetwork(detail));
  $("network-summary").textContent = `${detail.cidr} · 地址池 ${detail.pool_start}–${detail.pool_end}`;
  const members = detail.members_detail || [];
  const key = value => element("code", value);
  const ttl = m => `${m.lease_ttl_seconds ?? 0} 秒`;
  table("members", ["名称", "公钥", "固定 IP", "虚拟 IP", "租约", "来源", "操作"], members.map(m => [
    m.name, key(m.public_key), m.fixed_ip || "—", m.virtual_ip || "无租约", m.has_lease ? ttl(m) : "—", m.dynamic ? "动态" : "静态",
    (() => {
      const actions = document.createElement("span");
      actions.className = "actions";
      actions.append(setMemberFixedIP(path, m), renameMember(path, m),
        destructive("移除 / 撤销", "remove-member", `移除 ${m.name}（${m.public_key.slice(0, 12)}…）并释放其租约？`,
          path + "/members/remove", { public_key: m.public_key }));
      return actions;
    })()
  ]), "暂无成员。添加公钥或创建邀请。");
  $("revoked").textContent = (detail.revoked || []).join("\n") || "暂无已撤销公钥";
  table("leases", ["名称", "虚拟 IP", "剩余", "过期时间", "公钥"], members.filter(m => m.has_lease)
    .map(m => [m.name, m.virtual_ip, ttl(m), m.lease_expires_at, key(m.public_key)]), "暂无租约。");
  const invites = detail.invites || [];
  table("invites", ["邀请 ID", "名称", "状态", "使用次数", "过期时间", "使用者", "操作"], invites.map(i => [
    i.id, i.name || "—", element("span", ({active:"活跃",exhausted:"已用尽",expired:"已过期",revoked:"已撤销"}[i.status] || i.status), i.status === "active" ? "badge active" : "badge"),
    `${i.uses} / ${i.max_uses}`, i.expires_at, (i.used_by || []).map(u => u.public_key.slice(0, 12) + "…").join(", ") || "—",
    i.revoked ? "—" : destructive("撤销", "revoke-invite", `撤销邀请 ${i.id}？该链接将无法继续使用。`,
      path + "/invites/" + encodeURIComponent(i.id) + "/revoke", {})
  ]), "暂无邀请。请在上方创建邀请以接入设备。");
  table("joins", ["加入时间", "邀请 ID", "公钥"], invites.flatMap(i => (i.used_by || []).map(u =>
    [u.used_at, i.id, key(u.public_key)])).sort((a, b) => Date.parse(b[0]) - Date.parse(a[0])), "暂无邀请使用记录。");
  const allowed = item => key((item.allowed_peers || []).join("\n") || "—");
  table("services", ["名称", "协议", "端口", "所有者", "允许的对端"], (detail.services || []).map(s =>
    [s.name, s.protocol, s.port, key(s.owner_public_key), allowed(s)]), "暂无已发布服务。");
  table("routes", ["名称", "CIDR", "NAT 伪装", "所有者", "允许的对端"], (detail.routes || []).map(r =>
    [r.name, r.cidr, r.masquerade ? "开启" : "关闭", key(r.owner_public_key), allowed(r)]), "暂无已发布 LAN 路由。");
}

function generateAddressPool() {
  const value = $("new-network-cidr").value.trim();
  const match = value.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\/(\d{1,2})$/);
  if (!match) { notify("CIDR 格式无效，例如 10.243.0.0/24"); return; }
  const parts = match.slice(1, 5).map(Number);
  const prefix = Number(match[5]);
  if (parts.some(part => part > 255) || prefix < 8 || prefix > 30) {
    notify("CIDR 必须是 IPv4 /8 到 /30");
    return;
  }
  const base = ((parts[0] << 24) | (parts[1] << 16) | (parts[2] << 8) | parts[3]) >>> 0;
  const mask = prefix === 0 ? 0 : (0xffffffff << (32 - prefix)) >>> 0;
  const network = (base & mask) >>> 0;
  const broadcast = (network | (~mask)) >>> 0;
  const usable = broadcast - network - 1;
  if (usable < 1) { notify("CIDR 没有可分配的地址"); return; }
  const ip = number => [number >>> 24, (number >>> 16) & 255, (number >>> 8) & 255, number & 255].join(".");
  // Keep the same reasonable pool size (191 addresses) but randomly move it
  // inside the CIDR, so repeated clicks produce different address ranges.
  const poolSize = Math.min(usable, 191);
  const previousStart = $("new-network-pool-start").value.trim();
  const previousEnd = $("new-network-pool-end").value.trim();
  let startOffset = 1;
  let endOffset = poolSize;
  if (usable > poolSize) {
    for (let attempt = 0; attempt < 30; attempt++) {
      const candidateStart = 1 + Math.floor(Math.random() * (usable - poolSize + 1));
      const candidateEnd = candidateStart + poolSize - 1;
      const candidateStartIP = ip(network + candidateStart);
      const candidateEndIP = ip(network + candidateEnd);
      if (candidateStartIP !== previousStart || candidateEndIP !== previousEnd) {
        startOffset = candidateStart;
        endOffset = candidateEnd;
        break;
      }
    }
  }
  $("new-network-pool-start").value = ip(network + startOffset);
  $("new-network-pool-end").value = ip(network + endOffset);
  notify(usable > poolSize ? "已生成不同地址池，可再次点击更换" : "该 CIDR 只有一种可用地址范围");
}
$("generate-pool").onclick = generateAddressPool;

$("create-network-form").onsubmit = event => {
  event.preventDefault();
  run(async () => {
    await request("/api/networks", {
      id: $("new-network-id").value.trim(),
      name: $("new-network-name").value.trim(),
      cidr: $("new-network-cidr").value.trim(),
      pool_start: $("new-network-pool-start").value.trim(),
      pool_end: $("new-network-pool-end").value.trim()
    });
    $("create-network-form").reset();
    notify("网络已添加");
    await refreshStatus();
  });
};

$("login-btn").onclick = () => {
  const token = $("token").value.trim();
  if (!token) { $("login-error").textContent = "请输入管理 token"; return; }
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
  if (!confirm(`允许 ${publicKey.slice(0, 12)}… 加入 ${currentNetwork}？`)) return;
  run(async () => {
    await request(networkPath(currentNetwork) + "/members", { name: $("member-name").value.trim(), public_key: publicKey });
    $("add-member-form").reset();
    notify("成员已添加或恢复");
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
    $("invite-code").textContent = result.code || result.token;
    $("invite-link").textContent = result.link;
    $("invite-qr").src = "data:image/png;base64," + result.qr_png_base64;
    dialog.showModal();
    $("invite-form").reset();
    await refreshStatus();
  });
};
$("copy-code").onclick = async () => {
  try {
    await navigator.clipboard.writeText($("invite-code").textContent);
    $("copy-status").textContent = "数字码已复制";
  } catch (_) {
    $("copy-status").textContent = "剪贴板不可用，请手动选择数字码。";
  }
};
$("copy-link").onclick = async () => {
  try {
    await navigator.clipboard.writeText($("invite-link").textContent);
    $("copy-status").textContent = "链接已复制";
  } catch (_) {
    $("copy-status").textContent = "剪贴板不可用，请手动选择链接。";
  }
};
$("close").onclick = () => dialog.close();
dialog.onclose = () => {
  $("invite-code").textContent = $("invite-link").textContent = $("copy-status").textContent = "";
  $("invite-qr").removeAttribute("src");
};
window.addEventListener("pagehide", () => { if (dialog.open) { dialog.close(); dialog.onclose(); } });
if (sessionStorage.getItem(tokenKey)) run(refreshStatus);
