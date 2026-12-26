package com.ltmesh.android;

import android.content.Context;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.UUID;

/** App-private list of saved network profiles. Switching still uses one VPN. */
final class NetworkProfiles {
    static final class Profile {
        String id;
        String name;
        String network;
        String config;

        Profile(String id, String name, String network, String config) {
            this.id = id;
            this.name = name;
            this.network = network;
            this.config = config;
        }

        JSONObject toJson() throws Exception {
            JSONObject obj = new JSONObject();
            obj.put("id", id);
            obj.put("name", name);
            obj.put("network", network);
            obj.put("config", config);
            return obj;
        }

        static Profile fromJson(JSONObject obj) {
            return new Profile(obj.optString("id"), obj.optString("name"),
                    obj.optString("network"), obj.optString("config"));
        }
    }

    static final class Store {
        final List<Profile> profiles = new ArrayList<>();
        String selected = "";
    }

    private static final String FILE = "networks.json";

    private NetworkProfiles() {}

    private static byte[] readAll(File file) throws Exception {
        try (InputStream input = new FileInputStream(file);
             ByteArrayOutputStream output = new ByteArrayOutputStream()) {
            byte[] buffer = new byte[4096];
            int n;
            while ((n = input.read(buffer)) != -1) output.write(buffer, 0, n);
            return output.toByteArray();
        }
    }

    static Store load(Context context) {
        Store store = new Store();
        try {
            File file = new File(context.getFilesDir(), FILE);
            if (!file.exists()) return store;
            JSONObject root = new JSONObject(new String(readAll(file), StandardCharsets.UTF_8));
            store.selected = root.optString("selected", "");
            JSONArray array = root.optJSONArray("profiles");
            if (array != null) {
                for (int i = 0; i < array.length(); i++) {
                    JSONObject item = array.optJSONObject(i);
                    if (item != null) store.profiles.add(Profile.fromJson(item));
                }
            }
        } catch (Exception ignored) { }
        return store;
    }

    static void save(Context context, Store store) {
        try {
            JSONObject root = new JSONObject();
            root.put("selected", store.selected == null ? "" : store.selected);
            JSONArray array = new JSONArray();
            for (Profile profile : store.profiles) array.put(profile.toJson());
            root.put("profiles", array);
            File file = new File(context.getFilesDir(), FILE);
            try (FileOutputStream output = new FileOutputStream(file)) {
                output.write(root.toString().getBytes(StandardCharsets.UTF_8));
            }
        } catch (Exception ignored) { }
    }

    static Profile upsert(Store store, String config, String fallbackNetwork) throws Exception {
        JSONObject object = new JSONObject(config);
        String network = object.optString("network", fallbackNetwork);
        if (network.isEmpty()) network = "default";
        Profile existing = null;
        for (Profile profile : store.profiles) {
            if (network.equals(profile.network)) {
                existing = profile;
                break;
            }
        }
        if (existing == null) {
            existing = new Profile(UUID.randomUUID().toString(), network, network, config);
            store.profiles.add(existing);
        } else {
            existing.config = config;
            existing.name = network;
        }
        store.selected = existing.id;
        return existing;
    }
}
