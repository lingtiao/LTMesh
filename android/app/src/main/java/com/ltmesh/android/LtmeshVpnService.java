package com.ltmesh.android;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.net.VpnService;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.system.Os;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

import com.ltmesh.android.androidbridge.Engine;

/** Foreground VpnService that owns the Go core for exactly one VPN session. */
public class LtmeshVpnService extends VpnService {
    static final String ACTION_CONNECT = "com.ltmesh.android.CONNECT";
    static final String ACTION_DISCONNECT = "com.ltmesh.android.DISCONNECT";
    private static final String TAG = "LtmeshVpnService";
    private static final String CHANNEL_ID = "ltmesh-vpn";
    private static final int NOTIFICATION_ID = 7781;

    private final ExecutorService executor = Executors.newSingleThreadExecutor();
    private final Handler mainHandler = new Handler(Looper.getMainLooper());

    private Engine engine;
    private ParcelFileDescriptor pendingTun;
    private volatile boolean stopping;
    private Runnable monitor;

    @Override
    public void onCreate() {
        super.onCreate();
        createNotificationChannel();
        try {
            engine = CoreHolder.get(this);
        } catch (Exception e) {
            Log.e(TAG, "unable to initialize Go core", e);
            LtmeshStatus.phase = "error";
            LtmeshStatus.error = "Core initialization failed: " + message(e);
        }
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent == null) {
            stopVpn("disconnected", "Service was restarted without a connect action");
            return START_NOT_STICKY;
        }
        String action = intent.getAction();
        if (ACTION_DISCONNECT.equals(action)) {
            startForegroundNotification("Stopping");
            executor.execute(() -> stopVpn("disconnected", ""));
            return START_NOT_STICKY;
        }
        if (!ACTION_CONNECT.equals(action)) {
            return START_NOT_STICKY;
        }
        stopping = false;
        LtmeshStatus.phase = "connecting";
        LtmeshStatus.error = "";
        startForegroundNotification("Connecting");
        executor.execute(this::connect);
        return START_NOT_STICKY;
    }

    private void connect() {
        try {
            Engine e = engine == null ? CoreHolder.get(this) : engine;
            engine = e;
            String state = e.state();
            if ("connected".equals(state) || "connecting".equals(state)) {
                // Only one active VPN session is allowed; keep the existing one.
                if ("connected".equals(state)) {
                    LtmeshStatus.phase = "connected";
                }
                mainHandler.post(() -> updateNotification("Connected"));
                return;
            }
            if ("error".equals(state)) {
                e.stop();
            }
            String config = e.loadConfig();
            if (config == null || config.trim().isEmpty()) {
                fail("No configuration saved; enter and save a configuration first");
                return;
            }
            String effective = e.controlAcquireConfig(config);
            if (stopping) {
                safeStop(e);
                return;
            }
            String prepared = e.prepareVPN(effective);
            JSONObject vpn = new JSONObject(prepared);
            String virtualIp = vpn.getString("virtual_ip");
            int mtu = vpn.optInt("mtu", 1200);
            JSONArray routes = vpn.optJSONArray("routes");
            if (stopping) {
                safeStop(e);
                return;
            }

            Builder builder = new Builder();
            builder.setSession("ltmesh").setMtu(mtu);
            builder.addAddress(virtualIp, 32);
            if (routes != null) {
                for (int i = 0; i < routes.length(); i++) {
                    String cidr = routes.optString(i);
                    if (cidr == null || cidr.isEmpty()) {
                        continue;
                    }
                    String[] parts = cidr.split("/");
                    if (parts.length != 2) {
                        throw new IllegalArgumentException("invalid route " + cidr);
                    }
                    int prefix = Integer.parseInt(parts[1]);
                    builder.addRoute(parts[0], prefix);
                }
            }
            // No 0.0.0.0/0 route and no DNS takeover: Android keeps its normal
            // DNS/routing outside the overlay, while peer and LAN prefixes are
            // routed through this VpnService TUN.
            ParcelFileDescriptor pfd = builder.establish();
            if (pfd == null) {
                fail("VPN permission was not granted, or another VPN is active");
                return;
            }
            if (stopping) {
                pfd.close();
                safeStop(e);
                return;
            }
            int fd = pfd.detachFd();
            pfd.close();
            if (stopping) {
                Os.close(fd);
                safeStop(e);
                return;
            }
            e.startWithFD(effective, fd);
            LtmeshStatus.phase = "connected";
            LtmeshStatus.error = "";
            mainHandler.post(() -> {
                updateNotification("Connected");
                scheduleMonitor();
            });
        } catch (Throwable t) {
            fail("Connect failed: " + message(t));
        }
    }

    private void safeStop(Engine e) {
        try {
            if (e != null) {
                e.stop();
            }
        } catch (Throwable ignored) {
        }
    }

    private void scheduleMonitor() {
        if (monitor != null) {
            mainHandler.removeCallbacks(monitor);
        }
        monitor = new Runnable() {
            @Override
            public void run() {
                if (stopping) {
                    return;
                }
                try {
                    Engine e = engine;
                    if (e == null) {
                        return;
                    }
                    String state = e.state();
                    if ("error".equals(state)) {
                        fail("Core error: " + e.errorMessage());
                        return;
                    }
                    if ("disconnected".equals(state)) {
                        fail("Core stopped unexpectedly");
                        return;
                    }
                } catch (Throwable t) {
                    fail("Core status failed: " + message(t));
                    return;
                }
                mainHandler.postDelayed(this, 1000);
            }
        };
        mainHandler.postDelayed(monitor, 1000);
    }

    private void fail(String text) {
        Log.e(TAG, text);
        stopping = true;
        if (monitor != null) {
            mainHandler.removeCallbacks(monitor);
            monitor = null;
        }
        try {
            if (engine != null) {
                engine.stop();
            }
        } catch (Throwable ignored) {
        }
        closePendingTun();
        LtmeshStatus.phase = "error";
        LtmeshStatus.error = text;
        mainHandler.post(() -> {
            updateNotification("Error: " + text);
            stopForeground(STOP_FOREGROUND_REMOVE);
            stopSelf();
        });
    }

    private void stopVpn(String phase, String error) {
        stopping = true;
        if (monitor != null) {
            mainHandler.removeCallbacks(monitor);
            monitor = null;
        }
        try {
            if (engine != null) {
                engine.stop();
            }
        } catch (Throwable t) {
            Log.w(TAG, "stop core", t);
        }
        closePendingTun();
        LtmeshStatus.phase = phase;
        LtmeshStatus.error = error == null ? "" : error;
        mainHandler.post(() -> {
            stopForeground(STOP_FOREGROUND_REMOVE);
            stopSelf();
        });
    }

    private void closePendingTun() {
        ParcelFileDescriptor pfd = pendingTun;
        pendingTun = null;
        if (pfd != null) {
            try {
                pfd.close();
            } catch (Throwable ignored) {
            }
        }
    }

    @Override
    public void onRevoke() {
        stopping = true;
        executor.execute(() -> {
            try {
                if (engine != null) {
                    engine.stop();
                }
            } catch (Throwable ignored) {
            }
            LtmeshStatus.phase = "disconnected";
            LtmeshStatus.error = "VPN permission revoked";
            mainHandler.post(() -> {
                stopForeground(STOP_FOREGROUND_REMOVE);
                stopSelf();
            });
        });
        super.onRevoke();
    }

    @Override
    public void onDestroy() {
        stopping = true;
        if (monitor != null) {
            mainHandler.removeCallbacks(monitor);
            monitor = null;
        }
        try {
            if (engine != null) {
                engine.stop();
            }
        } catch (Throwable ignored) {
        }
        closePendingTun();
        executor.shutdownNow();
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return super.onBind(intent);
    }

    private void createNotificationChannel() {
        if (Build.VERSION.SDK_INT < 26) {
            return;
        }
        NotificationChannel channel = new NotificationChannel(
                CHANNEL_ID, getString(R.string.notification_channel_name), NotificationManager.IMPORTANCE_LOW);
        channel.setDescription(getString(R.string.notification_channel_description));
        NotificationManager manager = getSystemService(NotificationManager.class);
        if (manager != null) {
            manager.createNotificationChannel(channel);
        }
    }

    private Notification buildNotification(String text) {
        Intent open = new Intent(this, MainActivity.class);
        PendingIntent content = PendingIntent.getActivity(this, 0, open,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        Intent stop = new Intent(this, LtmeshVpnService.class).setAction(ACTION_DISCONNECT);
        PendingIntent stopIntent = PendingIntent.getService(this, 1, stop,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder builder;
        if (Build.VERSION.SDK_INT >= 26) {
            builder = new Notification.Builder(this, CHANNEL_ID);
        } else {
            builder = new Notification.Builder(this);
        }
        builder.setSmallIcon(R.drawable.ic_ltmesh)
                .setContentTitle("ltmesh VPN")
                .setContentText(text)
                .setContentIntent(content)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .addAction(new Notification.Action.Builder(
                        android.R.drawable.ic_media_pause, "Stop", stopIntent).build());
        return builder.build();
    }

    private void startForegroundNotification(String text) {
        Notification notification = buildNotification(text);
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        } else {
            startForeground(NOTIFICATION_ID, notification);
        }
    }

    private void updateNotification(String text) {
        NotificationManager manager = getSystemService(NotificationManager.class);
        if (manager != null) {
            manager.notify(NOTIFICATION_ID, buildNotification(text));
        }
    }

    private static String message(Throwable t) {
        if (t == null) {
            return "unknown error";
        }
        String m = t.getMessage();
        return m == null || m.isEmpty() ? t.getClass().getSimpleName() : m;
    }
}
