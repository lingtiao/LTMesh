package com.ltmesh.android;

import android.content.Context;
import android.os.Build;

import java.io.File;

import com.ltmesh.android.androidbridge.Androidbridge;
import com.ltmesh.android.androidbridge.Engine;

/** Process-local holder for the single Android VPN core engine. */
public final class CoreHolder {
    private static Engine engine;

    private CoreHolder() {}

    public static synchronized Engine get(Context context) throws Exception {
        if (engine == null) {
            File dir = context.getFilesDir();
            File config = new File(dir, "config.json");
            File identity = new File(dir, "identity.json");
            String model = Build.MODEL == null ? "device" : Build.MODEL.replace(' ', '-');
            engine = Androidbridge.newEngine(
                    config.getAbsolutePath(), identity.getAbsolutePath(), "android-" + model);
        }
        return engine;
    }

    public static synchronized void clear() {
        engine = null;
    }
}
