package com.ltmesh.android;

import org.json.JSONArray;
import org.json.JSONObject;

/** Format only explicitly selected bridge fields, never raw config or exceptions. */
final class Dashboard {
    final String phase, detail, peers, routes, services;

    Dashboard(JSONObject status) {
        String state = LtmeshStatus.phase;
        boolean connected = "connected".equals(state);
        switch (state) {
            case "connecting": phase = "正在连接…"; break;
            case "connected": phase = "已连接"; break;
            case "stopping": phase = "正在断开…"; break;
            case "error": phase = "连接失败"; break;
            default: phase = "未连接";
        }
        JSONObject lease = connected ? status.optJSONObject("lease") : null;
        String ip = connected ? status.optString("virtual_ip") : "";
        String summary = "虚拟 IP   " + (ip.isEmpty() ? "—" : ip) + "\n租约   " + (lease == null ? "—" :
                lease.optString("network") + " · 剩余 " + Math.max(0, lease.optLong("remaining_seconds"))
                        + " / " + lease.optLong("ttl_seconds") + " 秒");
        JSONArray members = lease == null ? null : lease.optJSONArray("members");
        for (int i = 0; members != null && i < members.length(); i++) {
            JSONObject member = members.optJSONObject(i);
            if (member != null) {
                summary += "\n成员   " + member.optString("name") + " · " + member.optString("virtual_ip");
            }
        }
        if (!LtmeshStatus.error.isEmpty() || "error".equals(state)) {
            summary += "\n请检查网络、授权和配置，或查看诊断日志。";
        }
        detail = summary;
        StringBuilder nodes = new StringBuilder(), lans = new StringBuilder(), local = new StringBuilder();
        int relay = 0;
        JSONArray list = connected ? status.optJSONArray("peers") : null;
        for (int i = 0; list != null && i < list.length(); i++) {
            JSONObject peer = list.optJSONObject(i);
            if (peer == null) continue;
            String name = peer.optString("name");
            String path = peer.optBoolean("connected") ? peer.optString("path", "在线") : "离线";
            if ("relay".equals(path)) relay++;
            if ("relay".equals(path)) path = "中继";
            else if ("direct".equals(path)) path = "直连";
            nodes.append('\n').append(name).append(" · ").append(peer.optString("virtual_ip")).append(" · ").append(path);
            JSONArray cidrs = peer.optJSONArray("lan_routes");
            for (int j = 0; cidrs != null && j < cidrs.length(); j++) {
                lans.append(cidrs.optString(j)).append(" · ").append(name).append('\n');
            }
        }
        peers = (list == null ? 0 : list.length()) + " 个对端  ·  " + relay + " 条中继路径" + nodes;
        routes = lans.length() == 0 ? "暂无对端发布的路由" : lans.toString().trim();
        JSONArray published = connected ? status.optJSONArray("services") : null;
        for (int i = 0; published != null && i < published.length(); i++) {
            JSONObject service = published.optJSONObject(i);
            if (service != null) local.append(service.optString("name")).append(" · ")
                    .append(service.optString("protocol")).append('/').append(service.optInt("port")).append('\n');
        }
        services = local.length() == 0 ? "暂无本机发布的服务" : local.toString().trim();
    }

    static String logs(JSONObject logs) {
        JSONArray entries = logs.optJSONArray("entries");
        StringBuilder result = new StringBuilder();
        for (int i = entries == null ? -1 : entries.length() - 1; i >= 0; i--) {
            JSONObject entry = entries.optJSONObject(i);
            if (entry == null) continue;
            String line = entry.optString("message");
            if (line.matches("(?is).*(invite|token|ltmesh://|profile=|private.key|password|secret|authorization).*")) {
                line = "[敏感信息已隐藏]";
            }
            result.append(entry.optString("time")).append(" · ").append(entry.optString("level"))
                    .append('\n').append(line.replaceAll("[A-Za-z0-9_-]{32,}", "…")).append("\n\n");
        }
        return result.length() == 0 ? "暂无日志" : result.toString();
    }
}
