package com.ltmesh.android;

import android.Manifest;
import android.app.Activity;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.net.VpnService;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.InputType;
import android.util.Base64;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

import com.ltmesh.android.androidbridge.Engine;

/** Minimal configuration/status UI. Connection is owned by LtmeshVpnService. */
public class MainActivity extends Activity {
    private static final int REQUEST_VPN = 1001;
    private static final int REQUEST_NOTIFICATION = 1002;

    private final Handler handler = new Handler(Looper.getMainLooper());
    private final ExecutorService initExecutor = Executors.newSingleThreadExecutor();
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
    private TextView statusView;
    private TextView logsView;
    private boolean polling;
    private boolean pendingConnect;
    private String joinInvite = "";
    private String pendingInviteConfig = "";
    private String lastInviteLink = "";

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        buildUi();
        publicKeyView.setText("Initializing identity...");
        nameField.setText(defaultName());
        processInviteIntent(getIntent());
        initExecutor.execute(() -> {
            try {
                Engine loaded = CoreHolder.get(getApplicationContext());
                String config = loaded.loadConfig();
                String publicKey = loaded.exportPublicKey();
                runOnUiThread(() -> {
                    engine = loaded;
                    try {
                        if (config != null && !config.trim().isEmpty()) {
                            populate(new JSONObject(config));
                        }
                    } catch (Exception e) {
                        showError("Config load failed: " + message(e));
                    }
                    publicKeyView.setText(publicKey);
                    if (!pendingInviteConfig.isEmpty()) {
                        String pending = pendingInviteConfig;
                        pendingInviteConfig = "";
                        try {
                            populate(new JSONObject(pending));
                            requestConnect();
                        } catch (Exception e) {
                            showError("Invite import failed: " + message(e));
                        }
                    }
                });
            } catch (Throwable e) {
                runOnUiThread(() -> showError("Core initialization failed: " + message(e)));
            }
        });
    }

    private void buildUi() {
        int pad = (int) (16 * getResources().getDisplayMetrics().density);
        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setPadding(pad, pad, pad, pad);

        TextView title = new TextView(this);
        title.setText("ltmesh Android client");
        title.setTextSize(22);
        root.addView(title);

        nameField = addField(root, "Node name", "");
        controlField = addField(root, "Control address (host:port)", "e.g. 203.0.113.10:7780");
        controlKeyField = addField(root, "Control public key (64 hex)", "");
        networkField = addField(root, "Network id", "");
        preferredIpField = addField(root, "Preferred virtual IP (optional)", "");
        rendezvousField = addField(root, "Rendezvous address (host:port)", "");
        serverKeyField = addField(root, "Rendezvous public key (64 hex)", "");
        relayField = addField(root, "Relay address (host:port)", "");
        relayKeyField = addField(root, "Relay public key (64 hex)", "");
        forceRelayField = new CheckBox(this);
        forceRelayField.setText("Force relay (skip direct P2P)");
        root.addView(forceRelayField);

        advancedField = addField(root, "Advanced / static JSON (optional, overrides form)", "");
        advancedField.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE);
        advancedField.setMinLines(4);
        advancedField.setTypeface(android.graphics.Typeface.MONOSPACE);

        LinearLayout buttons = new LinearLayout(this);
        buttons.setOrientation(LinearLayout.VERTICAL);
        Button save = new Button(this);
        save.setText("Save");
        save.setOnClickListener(v -> saveConfig());
        Button connect = new Button(this);
        connect.setText("Connect");
        connect.setOnClickListener(v -> requestConnect());
        Button disconnect = new Button(this);
        disconnect.setText("Disconnect");
        disconnect.setOnClickListener(v -> disconnect());
        Button refresh = new Button(this);
        refresh.setText("Refresh");
        refresh.setOnClickListener(v -> refreshStatus());
        buttons.addView(save);
        buttons.addView(connect);
        buttons.addView(disconnect);
        buttons.addView(refresh);
        root.addView(buttons);

        TextView identityLabel = new TextView(this);
        identityLabel.setText("Public identity (safe to share; private key stays app-private)");
        identityLabel.setPadding(0, pad, 0, 0);
        root.addView(identityLabel);
        publicKeyView = new TextView(this);
        publicKeyView.setTextIsSelectable(true);
        publicKeyView.setTypeface(android.graphics.Typeface.MONOSPACE);
        root.addView(publicKeyView);
        Button copy = new Button(this);
        copy.setText("Copy public key");
        copy.setOnClickListener(v -> {
            ClipboardManager clipboard = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
            if (clipboard != null) {
                clipboard.setPrimaryClip(ClipData.newPlainText("ltmesh public key", publicKeyView.getText()));
                Toast.makeText(this, "Public key copied", Toast.LENGTH_SHORT).show();
            }
        });
        root.addView(copy);

        TextView statusLabel = new TextView(this);
        statusLabel.setText("Status");
        statusLabel.setPadding(0, pad, 0, 0);
        root.addView(statusLabel);
        statusView = new TextView(this);
        statusView.setTextIsSelectable(true);
        statusView.setTypeface(android.graphics.Typeface.MONOSPACE);
        root.addView(statusView);

        TextView logsLabel = new TextView(this);
        logsLabel.setText("Recent logs (redacted, bounded)");
        logsLabel.setPadding(0, pad, 0, 0);
        root.addView(logsLabel);
        logsView = new TextView(this);
        logsView.setTextIsSelectable(true);
        logsView.setTypeface(android.graphics.Typeface.MONOSPACE);
        root.addView(logsView);

        ScrollView scroll = new ScrollView(this);
        scroll.addView(root);
        setContentView(scroll);
    }

    private EditText addField(LinearLayout root, String label, String hint) {
        TextView labelView = new TextView(this);
        labelView.setText(label);
        labelView.setPadding(0, 8, 0, 0);
        root.addView(labelView);
        EditText field = new EditText(this);
        field.setSingleLine(true);
        field.setHint(hint);
        field.setInputType(InputType.TYPE_CLASS_TEXT);
        root.addView(field);
        return field;
    }

    private String defaultName() {
        String model = Build.MODEL == null ? "device" : Build.MODEL.replace(' ', '-');
        return "android-" + model;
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
        joinInvite = obj.optString("invite", "");
        advancedField.setText("");
        if (!obj.has("control") || obj.has("peers") || obj.has("services") || obj.has("lan_routes")) {
            advancedField.setText(obj.toString());
        }
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        processInviteIntent(intent);
    }

    private void processInviteIntent(Intent intent) {
        if (intent == null || intent.getData() == null) {
            return;
        }
        Uri uri = intent.getData();
        if (!"ltmesh".equals(uri.getScheme()) || !"join".equals(uri.getHost())) {
            return;
        }
        String link = uri.toString();
        if (link.equals(lastInviteLink)) {
            return;
        }
        lastInviteLink = link;
        try {
            JSONObject profile = parseJoinProfile(uri);
            JSONObject config = buildInviteConfig(profile);
            String text = config.toString(2);
            if (engine == null) {
                pendingInviteConfig = text;
                showError("Invite imported; initializing identity...");
                return;
            }
            populate(config);
            requestConnect();
        } catch (Throwable t) {
            showError("Invite import failed: " + message(t));
        }
    }

    private JSONObject parseJoinProfile(Uri uri) throws Exception {
        String encoded = uri.getQueryParameter("profile");
        if (encoded == null || encoded.trim().isEmpty()) {
            throw new IllegalArgumentException("join link has no profile");
        }
        byte[] raw = Base64.decode(encoded.trim(), Base64.URL_SAFE | Base64.NO_PADDING | Base64.NO_WRAP);
        JSONObject profile = new JSONObject(new String(raw, java.nio.charset.StandardCharsets.UTF_8));
        if (profile.optInt("v", 0) != 1) {
            throw new IllegalArgumentException("unsupported join profile version");
        }
        requireString(profile, "control");
        requireString(profile, "control_key");
        requireString(profile, "network");
        requireString(profile, "invite");
        if (profile.optString("relay").isEmpty() && profile.optString("rendezvous").isEmpty()) {
            throw new IllegalArgumentException("join profile requires relay or rendezvous");
        }
        return profile;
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

    private static void requireString(JSONObject obj, String key) throws Exception {
        String value = obj.optString(key, "");
        if (value.trim().isEmpty()) {
            throw new IllegalArgumentException("join profile missing " + key);
        }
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
        if (!joinInvite.isEmpty()) {
            obj.put("invite", joinInvite);
        }
        return obj.toString(2);
    }

    private static void put(JSONObject obj, String key, EditText field) throws Exception {
        String value = field.getText().toString().trim();
        if (!value.isEmpty()) {
            obj.put(key, value);
        }
    }

    private boolean saveConfig() {
        if (engine == null) {
            showError("Core is not initialized");
            return false;
        }
        try {
            String json = buildConfig();
            engine.validateConfig(json);
            engine.saveConfig(json);
            Toast.makeText(this, "Configuration saved", Toast.LENGTH_SHORT).show();
            return true;
        } catch (Throwable t) {
            showError("Save failed: " + message(t));
            return false;
        }
    }

    private void requestConnect() {
        if (engine == null) {
            showError("Core is not initialized");
            return;
        }
        if (!saveConfig()) {
            return;
        }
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
                showError("VPN permission was denied");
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
                    Toast.makeText(this, "Notification permission denied; VPN may run without a visible notification", Toast.LENGTH_LONG).show();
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
        initExecutor.shutdownNow();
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
        if (engine == null) {
            statusView.setText("Initializing identity and core...");
            return;
        }
        try {
            JSONObject status = new JSONObject(engine.statusJSON());
            StringBuilder sb = new StringBuilder();
            sb.append("phase: ").append(LtmeshStatus.phase).append('\n');
            sb.append("core state: ").append(status.optString("state", "unknown")).append('\n');
            if (!LtmeshStatus.error.isEmpty()) {
                sb.append("error: ").append(LtmeshStatus.error).append('\n');
            }
            String coreError = status.optString("error", "");
            if (!coreError.isEmpty() && !coreError.equals(LtmeshStatus.error)) {
                sb.append("core error: ").append(coreError).append('\n');
            }
            sb.append("name: ").append(status.optString("name", "")).append('\n');
            sb.append("public key: ").append(status.optString("public_key", "")).append('\n');
            sb.append("virtual IP: ").append(status.optString("virtual_ip", "")).append('\n');
            sb.append("mode: ").append(status.optString("mode", "")).append('\n');
            JSONObject lease = status.optJSONObject("lease");
            if (lease != null) {
                sb.append("lease: ").append(lease.optString("network", "")).append(" ttl=")
                        .append(lease.optLong("ttl_seconds", 0)).append(" remaining=")
                        .append(lease.optLong("remaining_seconds", 0)).append("s\n");
                JSONArray members = lease.optJSONArray("members");
                if (members != null) {
                    sb.append("members: ").append(members.length()).append('\n');
                }
            }
            JSONArray peers = status.optJSONArray("peers");
            if (peers != null) {
                for (int i = 0; i < peers.length(); i++) {
                    JSONObject peer = peers.optJSONObject(i);
                    if (peer == null) {
                        continue;
                    }
                    sb.append("peer ").append(peer.optString("name", "")).append(' ')
                            .append(peer.optString("virtual_ip", "")).append(' ')
                            .append(peer.optBoolean("connected", false) ? "connected" : "offline");
                    if (peer.optBoolean("connected", false)) {
                        sb.append(" path=").append(peer.optString("path", ""));
                    }
                    sb.append('\n');
                }
            }
            JSONArray services = status.optJSONArray("services");
            if (services != null && services.length() > 0) {
                sb.append("services: ").append(services.length()).append('\n');
            }
            JSONArray routes = status.optJSONArray("lan_routes");
            if (routes != null && routes.length() > 0) {
                sb.append("local LAN routes: ").append(routes.length()).append('\n');
            }
            sb.append("unknown drops: ").append(status.optLong("unknown_drops", 0)).append('\n');
            statusView.setText(sb.toString());

            JSONObject logs = new JSONObject(engine.logsJSON(120));
            JSONArray entries = logs.optJSONArray("entries");
            StringBuilder lb = new StringBuilder();
            if (entries != null) {
                for (int i = 0; i < entries.length(); i++) {
                    JSONObject entry = entries.optJSONObject(i);
                    if (entry == null) {
                        continue;
                    }
                    lb.append(entry.optString("time", "")).append(' ')
                            .append(entry.optString("level", "")).append(' ')
                            .append(entry.optString("message", "")).append('\n');
                }
            }
            logsView.setText(lb.toString());
        } catch (Throwable t) {
            statusView.setText("Status unavailable: " + message(t));
        }
    }

    private void showError(String text) {
        LtmeshStatus.error = text;
        if (statusView != null) {
            statusView.setText("Error: " + text);
        }
        Toast.makeText(this, text, Toast.LENGTH_LONG).show();
    }

    private static String message(Throwable t) {
        if (t == null) {
            return "unknown error";
        }
        String m = t.getMessage();
        return m == null || m.isEmpty() ? t.getClass().getSimpleName() : m;
    }
}
