package com.ltmesh.android;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.graphics.drawable.GradientDrawable;
import android.view.View;
import android.view.WindowInsets;
import android.widget.AdapterView;
import android.widget.ArrayAdapter;
import android.widget.Spinner;
import java.io.File;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.ArrayList;
import java.util.List;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.net.VpnService;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.InputType;
import com.ltmesh.android.androidbridge.Androidbridge;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONObject;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

import com.ltmesh.android.androidbridge.Engine;

/** Native dashboard. Connection is owned by LtmeshVpnService. */
public class MainActivity extends Activity {
    private static final int REQUEST_VPN = 1001;
    private static final int REQUEST_NOTIFICATION = 1002;

    private final Handler handler = new Handler(Looper.getMainLooper());
    private static final ExecutorService IO = Executors.newSingleThreadExecutor();
    private Engine engine;
    private EditText nameField;
    private EditText controlField;
    private EditText controlKeyField;
    private EditText networkField;
    private EditText preferredIpField;
    private EditText rendezvousField;
    private EditText serverKeyField;
    private EditText relayField;
    private EditText relayKeyField;
    private EditText advancedField;
    private CheckBox forceRelayField;
    private TextView publicKeyView;
    private TextView statusView, leaseView, peersView, routesView, servicesView, logsView, summary;
    private final ScrollView[] pages = new ScrollView[4];
    private final Button[] tabs = new Button[4];
    private Button connect, disconnect, save, clear, join;
    private EditText linkField;
    private EditText codeField, codeServerField;
    private Spinner profileSpinner;
    private ArrayAdapter<String> profileAdapter;
    private NetworkProfiles.Store profileStore = new NetworkProfiles.Store();
    private boolean polling, pendingConnect, busy, reading, initialized, hasConfig, loadingProfiles, addingCode;
    private String savedConfig = "";
    private String pendingLink;
    private int current;

    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        buildUi();
        if (state != null) {
            pendingConnect = state.getBoolean("permission");
            select(state.getInt("page"));
        } else {
            processInviteIntent(getIntent());
        }
        IO.execute(() -> {
            try {
                Engine loaded = CoreHolder.get(getApplicationContext());
                String config = loaded.loadConfig();
                String key = loaded.exportPublicKey();
                runOnUiThread(() -> {
                    if (isDestroyed() || isFinishing()) return;
                    engine = loaded;
                    publicKeyView.setText(key);
                    try {
                        populate(config.isEmpty() ? new JSONObject() : new JSONObject(config));
                        savedConfig = config;
                        hasConfig = !config.isEmpty();
                        loadProfiles();
                        initialized = true;
                        updateActions();
                        refreshStatus();
                        if (pendingLink != null) importLink(pendingLink);
                    } catch (Exception e) {
                        showError("配置读取失败，请检查应用数据");
                    }
                });
            } catch (Exception e) {
                runOnUiThread(() -> showError("无法初始化本机身份或配置，请重新打开应用"));
            }
        });
    }

    @Override protected void onSaveInstanceState(Bundle state) {
        state.putInt("page", current);
        state.putBoolean("permission", pendingConnect);
        super.onSaveInstanceState(state);
    }

    private int dp(int size) {
        return Math.round(size * getResources().getDisplayMetrics().density);
    }

    private GradientDrawable rounded(int color) {
        GradientDrawable shape = new GradientDrawable();
        shape.setColor(getColor(color));
        shape.setCornerRadius(dp(16));
        return shape;
    }

    private LinearLayout column() {
        LinearLayout layout = new LinearLayout(this);
        layout.setOrientation(LinearLayout.VERTICAL);
        layout.setPadding(dp(16), dp(16), dp(16), dp(16));
        return layout;
    }

    private TextView text(LinearLayout parent, String label, int size) {
        TextView view = new TextView(this);
        view.setText(label);
        view.setTextSize(size);
        view.setTextColor(getColor(size >= 18 ? R.color.ink : R.color.secondary));
        view.setPadding(0, 0, 0, dp(8));
        if (size >= 18) view.setTypeface(android.graphics.Typeface.DEFAULT_BOLD);
        parent.addView(view);
        return view;
    }

    private LinearLayout card(LinearLayout parent, String title) {
        LinearLayout box = column();
        box.setBackground(rounded(R.color.surface));
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
        params.bottomMargin = dp(16);
        parent.addView(box, params);
        text(box, title, 18);
        return box;
    }

    private Button action(LinearLayout parent, String label, boolean primary, Runnable run) {
        Button button = new Button(this);
        button.setText(label);
        button.setAllCaps(false);
        button.setMinHeight(dp(48));
        button.setTextColor(getColor(primary ? R.color.background : R.color.primary));
        button.setBackground(rounded(primary ? R.color.primary : R.color.background));
        button.setOnClickListener(v -> run.run());
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
        params.topMargin = dp(8);
        parent.addView(button, params);
        return button;
    }

    private LinearLayout page(LinearLayout root, int index, String title) {
        ScrollView scroll = pages[index] = new ScrollView(this);
        LinearLayout content = column();
        scroll.addView(content);
        root.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        text(content, title, 26);
        return content;
    }

    private void buildUi() {
        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        if (Build.VERSION.SDK_INT >= 35) {
            root.setOnApplyWindowInsetsListener((v, insets) -> {
                android.graphics.Insets edges = insets.getInsets(WindowInsets.Type.systemBars()
                        | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                v.setPadding(edges.left, edges.top, edges.right, edges.bottom);
                return WindowInsets.CONSUMED;
            });
        }
        LinearLayout home = page(root, 0, "LTMesh");
        LinearLayout overview = card(home, "网络状态");
        statusView = text(overview, "正在加载本机身份…", 24);
        statusView.setTextColor(getColor(R.color.primary));
        leaseView = text(overview, "", 16);
        connect = action(overview, "连接", true, () -> {
            if (hasConfig) requestConnect(); else select(1);
        });
        disconnect = action(overview, "断开连接", false, () -> confirm("断开 VPN？", "当前设备将停止访问虚拟网络。", "断开", this::disconnect));
        action(overview, "刷新状态", false, this::refreshStatus);
        LinearLayout networks = card(home, "网络");
        text(networks, "已保存网络", 14);
        profileSpinner = new Spinner(this);
        profileAdapter = new ArrayAdapter<>(this, android.R.layout.simple_spinner_item, new ArrayList<>());
        profileAdapter.setDropDownViewResource(android.R.layout.simple_spinner_dropdown_item);
        profileSpinner.setAdapter(profileAdapter);
        profileSpinner.setOnItemSelectedListener(new AdapterView.OnItemSelectedListener() {
            @Override public void onItemSelected(AdapterView<?> parent, View view, int position, long id) {
                if (loadingProfiles || addingCode || position < 0 || position >= profileStore.profiles.size()) return;
                if (active() || busy) {
                    showError("请先断开当前 VPN 再切换网络");
                    return;
                }
                NetworkProfiles.Profile profile = profileStore.profiles.get(position);
                if (profile.id.equals(profileStore.selected)) return;
                profileStore.selected = profile.id;
                NetworkProfiles.save(getApplicationContext(), profileStore);
                if (!profile.config.isEmpty()) persist(profile.config, false);
            }
            @Override public void onNothingSelected(AdapterView<?> parent) { }
        });
        networks.addView(profileSpinner);
        codeServerField = addField(networks, "服务器地址（数字码查询）", "https://control.lt12138.top");
        codeServerField.setText("https://control.lt12138.top");
        codeField = addField(networks, "10 位数字加入码", "");
        codeField.setInputType(InputType.TYPE_CLASS_NUMBER);
        action(networks, "添加网络", false, this::addNetworkByCode);
        text(networks, "数字码由管理后台生成；切换网络前请断开 VPN。", 14);
        peersView = text(card(home, "对端与路径"), "", 16);
        servicesView = text(card(home, "本机服务"), "", 16);
        routesView = text(card(home, "LAN 路由"), "", 16);

        LinearLayout onboarding = page(root, 1, "加入网络");
        LinearLayout invite = card(onboarding, "邀请链接");
        text(invite, "请仅使用可信管理员的邀请。导入后保留本机身份，并申请 VPN 授权。", 16);
        linkField = addField(invite, "长按输入框粘贴", "ltmesh://join?profile=…");
        linkField.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        linkField.setSaveEnabled(false);
        if (Build.VERSION.SDK_INT >= 26) linkField.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        join = action(invite, "导入并连接", true, () -> {
            String link = linkField.getText().toString().trim();
            linkField.setText("");
            importLink(link);
        });
        summary = text(card(onboarding, "已保存网络"), "", 16);
        action(onboarding, "手动配置", false, () -> select(2));

        LinearLayout settings = page(root, 2, "设置");
        LinearLayout identity = card(settings, "本机身份");
        nameField = addField(identity, "节点名称", defaultName());
        text(identity, "公钥可分享，私钥仅保留在本机。", 14);
        publicKeyView = text(identity, "", 14);
        publicKeyView.setTextIsSelectable(true);
        action(identity, "复制公钥", false, () -> {
            ClipboardManager clipboard = getSystemService(ClipboardManager.class);
            if (clipboard != null && initialized) {
                clipboard.setPrimaryClip(ClipData.newPlainText("LTMesh 公钥", publicKeyView.getText()));
                toast("已复制公钥");
            }
        });
        LinearLayout control = card(settings, "控制面");
        controlField = addField(control, "控制地址", "主机:端口");
        controlKeyField = addField(control, "控制公钥", "64 位十六进制");
        networkField = addField(control, "网络 ID", "");
        preferredIpField = addField(control, "首选虚拟 IP（可选）", "");
        LinearLayout paths = card(settings, "连接路径");
        rendezvousField = addField(paths, "打洞服务地址", "主机:端口");
        serverKeyField = addField(paths, "打洞服务公钥", "64 位十六进制");
        relayField = addField(paths, "中继地址", "主机:端口");
        relayKeyField = addField(paths, "中继公钥", "64 位十六进制");
        forceRelayField = new CheckBox(this);
        forceRelayField.setText("强制中继 · 跳过直连");
        paths.addView(forceRelayField);
        LinearLayout advanced = card(settings, "路由与高级配置");
        text(advanced, "仅安装对端 /32 和获授权的 LAN 路由，不接管默认路由或 DNS。修改后需重新连接。", 15);
        advancedField = addField(advanced, "静态 / 高级 JSON（非空时覆盖表单）", "");
        advancedField.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        advancedField.setMinLines(4);
        advancedField.setTypeface(android.graphics.Typeface.MONOSPACE);
        save = action(advanced, "保存配置", true, this::saveForm);
        clear = action(advanced, "清除配置", false, () -> confirm("清除本机配置？", "将移除网络设置及邀请，保留设备身份。此操作无法撤销。", "清除", this::clearConfig));

        LinearLayout logs = page(root, 3, "诊断日志");
        LinearLayout recent = card(logs, "最近 120 条 · 已脱敏");
        action(recent, "刷新日志", false, this::refreshStatus);
        logsView = text(recent, "暂无日志", 14);
        logsView.setTextIsSelectable(true);
        LinearLayout nav = new LinearLayout(this);
        nav.setBackgroundColor(getColor(R.color.surface));
        String[] labels = {"状态", "加入", "设置", "日志"};
        for (int i = 0; i < labels.length; i++) {
            int index = i;
            Button tab = tabs[i] = new Button(this);
            tab.setText(labels[i]);
            tab.setOnClickListener(v -> select(index));
            nav.addView(tab, new LinearLayout.LayoutParams(0, -2, 1));
        }
        root.addView(nav);
        setContentView(root);
        select(0);
        updateActions();
    }

    private void select(int selected) {
        current = selected;
        for (int i = 0; i < pages.length; i++) {
            pages[i].setVisibility(i == selected ? View.VISIBLE : View.GONE);
            tabs[i].setSelected(i == selected);
            tabs[i].setBackground(rounded(i == selected ? R.color.primary : R.color.surface));
            tabs[i].setTextColor(getColor(i == selected ? R.color.background : R.color.secondary));
        }
        refreshStatus();
    }

    private EditText addField(LinearLayout parent, String label, String hint) {
        TextView caption = text(parent, label, 14);
        EditText field = new EditText(this);
        field.setId(View.generateViewId());
        caption.setLabelFor(field.getId());
        field.setSingleLine(true);
        field.setSaveEnabled(false);
        field.setMinHeight(dp(48));
        field.setHint(hint);
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        parent.addView(field);
        return field;
    }

    private String defaultName() {
        String model = Build.MODEL == null ? "device" : Build.MODEL.replace(' ', '-');
        return "android-" + model;
    }

    private void loadProfiles() {
        profileStore = NetworkProfiles.load(getApplicationContext());
        if (profileStore.profiles.isEmpty() && !savedConfig.isEmpty()) {
            try { upsertProfile(savedConfig); } catch (Exception ignored) { }
        }
        boolean found = false;
        for (NetworkProfiles.Profile profile : profileStore.profiles) {
            if (profile.id.equals(profileStore.selected)) found = true;
        }
        if (!found && !profileStore.profiles.isEmpty()) {
            profileStore.selected = profileStore.profiles.get(0).id;
        }
        NetworkProfiles.save(getApplicationContext(), profileStore);
        refreshProfileSpinner();
    }

    private void refreshProfileSpinner() {
        if (profileSpinner == null || profileAdapter == null) return;
        loadingProfiles = true;
        profileAdapter.clear();
        int selected = 0;
        for (int i = 0; i < profileStore.profiles.size(); i++) {
            NetworkProfiles.Profile profile = profileStore.profiles.get(i);
            profileAdapter.add(profile.name);
            if (profile.id.equals(profileStore.selected)) selected = i;
        }
        profileAdapter.notifyDataSetChanged();
        if (!profileStore.profiles.isEmpty()) profileSpinner.setSelection(selected, false);
        loadingProfiles = false;
    }

    private void upsertProfile(String config) throws Exception {
        NetworkProfiles.Profile profile = NetworkProfiles.upsert(profileStore, config,
                config.isEmpty() ? "default" : new JSONObject(config).optString("network", "default"));
        NetworkProfiles.save(getApplicationContext(), profileStore);
        refreshProfileSpinner();
    }

    private void addNetworkByCode() {
        if (active() || busy || !initialized || addingCode) {
            showError("请先断开当前 VPN 并等待操作完成");
            return;
        }
        String code = codeField.getText().toString().trim();
        if (!code.matches("\\d{10}")) {
            showError("请输入 10 位数字加入码");
            return;
        }
        String server = codeServerField.getText().toString().trim();
        if (!server.startsWith("http://") && !server.startsWith("https://")) server = "https://" + server;
        while (server.endsWith("/")) server = server.substring(0, server.length() - 1);
        final String endpoint = server + "/api/join-codes/" + code;
        addingCode = true;
        updateActions();
        IO.execute(() -> {
            try {
                JSONObject profile = fetchJoinCode(endpoint);
                JSONObject config = buildInviteConfig(profile);
                String text = config.toString(2);
                engine.validateConfig(text);
                runOnUiThread(() -> {
                    if (isDestroyed() || isFinishing()) return;
                    addingCode = false;
                    try { upsertProfile(text); } catch (Exception ignored) { }
                    codeField.setText("");
                    persist(text, false);
                    toast("网络已添加，请点击连接");
                });
            } catch (Exception e) {
                runOnUiThread(() -> {
                    addingCode = false;
                    updateActions();
                    showError("数字码无效或已过期");
                });
            }
        });
    }

    private JSONObject fetchJoinCode(String endpoint) throws Exception {
        HttpURLConnection connection = (HttpURLConnection) new URL(endpoint).openConnection();
        connection.setConnectTimeout(15000);
        connection.setReadTimeout(15000);
        connection.setRequestMethod("GET");
        connection.setRequestProperty("Accept", "application/json");
        try {
            int code = connection.getResponseCode();
            if (code != 200) throw new java.io.IOException("HTTP " + code);
            try (InputStream input = connection.getInputStream();
                 ByteArrayOutputStream output = new ByteArrayOutputStream()) {
                byte[] buffer = new byte[4096];
                int n;
                while ((n = input.read(buffer)) != -1) output.write(buffer, 0, n);
                return new JSONObject(output.toString("UTF-8"));
            }
        } finally {
            connection.disconnect();
        }
    }

    private void populate(JSONObject obj) {
        nameField.setText(obj.optString("name", defaultName()));
        controlField.setText(obj.optString("control", ""));
        controlKeyField.setText(obj.optString("control_key", ""));
        networkField.setText(obj.optString("network", ""));
        preferredIpField.setText(obj.optString("preferred_virtual_ip", ""));
        rendezvousField.setText(obj.optString("rendezvous", ""));
        serverKeyField.setText(obj.optString("server_key", ""));
        relayField.setText(obj.optString("relay", ""));
        relayKeyField.setText(obj.optString("relay_key", ""));
        forceRelayField.setChecked(obj.optBoolean("force_relay", false));
        advancedField.setText("");
        JSONObject visible = new JSONObject();
        java.util.Iterator<String> keys = obj.keys();
        boolean advanced = !obj.has("control");
        while (keys.hasNext()) {
            String key = keys.next();
            if (key.equals("invite")) continue;
            if (!java.util.Arrays.asList("name", "control", "control_key", "network", "preferred_virtual_ip",
                    "rendezvous", "server_key", "relay", "relay_key", "force_relay").contains(key)) advanced = true;
            try { visible.put(key, obj.opt(key)); } catch (org.json.JSONException ignored) { }
        }
        if (advanced && visible.length() != 0) advancedField.setText(visible.toString());
        summary.setText(obj.length() == 0 ? "还没有配置，请导入邀请或手动设置。" : obj.optString("network", "静态网络"));
    }

    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        processInviteIntent(intent);
    }

    private void processInviteIntent(Intent intent) {
        if (intent == null || intent.getData() == null) return;
        String link = intent.getDataString();
        intent.setData(null);
        select(1);
        if (!initialized) pendingLink = link;
        else importLink(link);
    }

    private void importLink(String link) {
        pendingLink = null;
        if (active() || busy) {
            showError("请先断开连接并等待操作完成");
            return;
        }
        try {
            if (link.length() > 4096 || !link.startsWith("ltmesh://join?")) throw new IllegalArgumentException();
            Uri uri = Uri.parse(link);
            if (uri.getFragment() != null || uri.getQueryParameters("profile").size() != 1) {
                throw new IllegalArgumentException();
            }
            JSONObject profile = new JSONObject(Androidbridge.parseJoinLink(link));
            JSONObject config = buildInviteConfig(profile);
            confirm(hasConfig ? "覆盖现有配置并连接？" : "加入网络？",
                    "网络：" + config.getString("network") + "\n控制地址：" + config.getString("control")
                    + "\n请确认邀请来源可信。", "导入并连接", () -> persist(config.toString(), true));
        } catch (Exception e) {
            showError("邀请链接无效，请粘贴完整的 LTMesh 邀请链接");
        }
    }

    private JSONObject buildInviteConfig(JSONObject profile) throws Exception {
        JSONObject config = new JSONObject();
        String profileName = profile.optString("name", "");
        config.put("name", profileName.isEmpty() ? defaultName() : profileName);
        config.put("control", profile.getString("control"));
        config.put("control_key", profile.getString("control_key"));
        config.put("network", profile.getString("network"));
        config.put("invite", profile.getString("invite"));
        String relay = profile.optString("relay", "");
        if (!relay.isEmpty()) {
            config.put("relay", relay);
            config.put("relay_key", profile.optString("relay_key", ""));
            if (profile.optBoolean("force_relay", false)) {
                config.put("force_relay", true);
            }
        }
        String rendezvous = profile.optString("rendezvous", "");
        if (!rendezvous.isEmpty()) {
            config.put("rendezvous", rendezvous);
            config.put("server_key", profile.optString("server_key", ""));
        }
        return config;
    }

    private String buildConfig() throws Exception {
        String advanced = advancedField.getText().toString().trim();
        if (!advanced.isEmpty()) {
            return advanced;
        }
        JSONObject obj = new JSONObject();
        put(obj, "name", nameField);
        put(obj, "control", controlField);
        put(obj, "control_key", controlKeyField);
        put(obj, "network", networkField);
        put(obj, "preferred_virtual_ip", preferredIpField);
        put(obj, "rendezvous", rendezvousField);
        put(obj, "server_key", serverKeyField);
        put(obj, "relay", relayField);
        put(obj, "relay_key", relayKeyField);
        if (forceRelayField.isChecked()) {
            obj.put("force_relay", true);
        }
        return obj.toString(2);
    }

    private static void put(JSONObject obj, String key, EditText field) throws Exception {
        String value = field.getText().toString().trim();
        if (!value.isEmpty()) {
            obj.put(key, value);
        }
    }

    private boolean active() {
        String state = LtmeshStatus.phase;
        return pendingConnect || "connected".equals(state) || "connecting".equals(state) || "stopping".equals(state);
    }

    private void updateActions() {
        boolean ready = initialized && !busy && !addingCode && !active();
        connect.setText(hasConfig ? "连接" : "加入网络");
        connect.setVisibility(active() ? View.GONE : View.VISIBLE);
        disconnect.setVisibility(active() ? View.VISIBLE : View.GONE);
        disconnect.setEnabled(!pendingConnect && !"stopping".equals(LtmeshStatus.phase));
        if (profileSpinner != null) profileSpinner.setEnabled(ready);
        for (Button button : new Button[]{connect, join, clear, save}) {
            boolean enabled = ready && (button != clear || hasConfig);
            button.setEnabled(enabled);
            button.setAlpha(enabled ? 1f : 0.5f);
        }
    }

    private void confirm(String title, String detail, String accept, Runnable run) {
        new AlertDialog.Builder(this).setTitle(title).setMessage(detail)
                .setNegativeButton("取消", null).setPositiveButton(accept, (dialog, which) -> run.run()).show();
    }

    private void saveForm() {
        try {
            String raw = buildConfig();
            JSONObject form = new JSONObject(raw);
            // Never forward a stored invite to a different controller or network.
            if (hasConfig) {
                JSONObject previous = new JSONObject(savedConfig);
                if (previous.has("invite") && !form.has("invite")
                        && previous.optString("control").equals(form.optString("control"))
                        && previous.optString("control_key").equals(form.optString("control_key"))
                        && previous.optString("network").equals(form.optString("network"))) {
                    form.put("invite", previous.getString("invite"));
                }
            }
            Runnable write = () -> persist(form.toString(), false, raw);
            if (hasConfig) confirm("覆盖本机配置？", "新配置将在下次连接时生效。", "保存", write);
            else write.run();
        } catch (Exception e) {
            showError("JSON 格式有误，请检查配置");
        }
    }

    private void clearConfig() {
        persist("", false);
    }

    private void persist(String config, boolean connectAfter) {
        persist(config, connectAfter, null);
    }

    private void persist(String config, boolean connectAfter, String original) {
        if (active() || busy || !initialized) return;
        busy = true;
        updateActions();
        IO.execute(() -> {
            try {
                if (config.isEmpty()) {
                    File file = new File(getFilesDir(), "config.json");
                    if (file.exists() && !file.delete()) throw new java.io.IOException();
                } else {
                    if (original != null) engine.validateConfig(original);
                    engine.validateConfig(config);
                    engine.saveConfig(config);
                }
                JSONObject parsed = config.isEmpty() ? new JSONObject() : new JSONObject(config);
                runOnUiThread(() -> {
                    if (isDestroyed() || isFinishing()) return;
                    busy = false;
                    savedConfig = config;
                    hasConfig = !config.isEmpty();
                    if (!config.isEmpty()) {
                        try { upsertProfile(config); } catch (Exception ignored) { }
                    }
                    populate(parsed);
                    updateActions();
                    toast(hasConfig ? "配置已保存" : "配置已清除，身份保留");
                    select(0);
                    if (connectAfter) requestConnect();
                });
            } catch (Exception e) {
                runOnUiThread(() -> {
                    busy = false;
                    updateActions();
                    showError("无法保存或清除配置，请检查地址、公钥和网络设置");
                });
            }
        });
    }

    private void requestConnect() {
        if (!hasConfig || active() || busy) return;
        if (Build.VERSION.SDK_INT >= 33
                && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            pendingConnect = true;
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, REQUEST_NOTIFICATION);
            return;
        }
        prepareVpn();
    }

    private void prepareVpn() {
        Intent prepare = VpnService.prepare(this);
        if (prepare != null) {
            startActivityForResult(prepare, REQUEST_VPN);
        } else {
            startVpnService();
        }
    }

    private void startVpnService() {
        Intent intent = new Intent(this, LtmeshVpnService.class).setAction(LtmeshVpnService.ACTION_CONNECT);
        if (Build.VERSION.SDK_INT >= 26) {
            startForegroundService(intent);
        } else {
            startService(intent);
        }
        LtmeshStatus.phase = "connecting";
        LtmeshStatus.error = "";
        refreshStatus();
    }

    private void disconnect() {
        Intent intent = new Intent(this, LtmeshVpnService.class).setAction(LtmeshVpnService.ACTION_DISCONNECT);
        if (Build.VERSION.SDK_INT >= 26) {
            startForegroundService(intent);
        } else {
            startService(intent);
        }
        refreshStatus();
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode == REQUEST_VPN) {
            if (resultCode == RESULT_OK) {
                startVpnService();
            } else {
                showError("未授权 VPN，未启动连接");
            }
        }
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grantResults) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults);
        if (requestCode == REQUEST_NOTIFICATION) {
            boolean granted = grantResults.length > 0 && grantResults[0] == PackageManager.PERMISSION_GRANTED;
            if (pendingConnect) {
                pendingConnect = false;
                if (!granted) {
                    Toast.makeText(this, "通知权限已拒绝，VPN 运行时可能无法显示通知", Toast.LENGTH_LONG).show();
                }
                prepareVpn();
            }
        }
    }

    @Override
    protected void onResume() {
        super.onResume();
        polling = true;
        handler.post(poll);
    }

    @Override
    protected void onPause() {
        super.onPause();
        polling = false;
        handler.removeCallbacks(poll);
    }

    @Override
    protected void onDestroy() {
        polling = false;
        handler.removeCallbacks(poll);
        // Intentionally do NOT stop the VPN here: the Service owns the core and
        // the connection survives rotation / leaving this Activity.
        super.onDestroy();
    }

    private final Runnable poll = new Runnable() {
        @Override
        public void run() {
            if (!polling) {
                return;
            }
            refreshStatus();
            handler.postDelayed(this, 1000);
        }
    };

    private void refreshStatus() {
        if (!initialized || reading) return;
        updateActions();
        if (current != 0 && current != 3) return;
        reading = true;
        boolean wantLogs = current == 3;
        IO.execute(() -> {
            try {
                JSONObject status = new JSONObject(engine.statusJSON());
                String logs = wantLogs ? Dashboard.logs(new JSONObject(engine.logsJSON(120))) : null;
                Dashboard data = new Dashboard(status);
                runOnUiThread(() -> {
                    reading = false;
                    if (isDestroyed()) return;
                    updateActions();
                    statusView.setText(data.phase);
                    leaseView.setText(data.detail);
                    peersView.setText(data.peers);
                    routesView.setText(data.routes);
                    servicesView.setText(data.services);
                    if (logs != null) logsView.setText(logs);
                });
            } catch (Exception e) {
                runOnUiThread(() -> {
                    reading = false;
                    statusView.setText("暂时无法获取状态");
                });
            }
        });
    }

    private void toast(String message) {
        Toast.makeText(this, message, Toast.LENGTH_SHORT).show();
    }

    private void showError(String message) {
        if (isDestroyed() || isFinishing()) return;
        new AlertDialog.Builder(this).setMessage(message).setPositiveButton("知道了", null).show();
    }
}
