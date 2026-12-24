package com.ltmesh.android;

/** Safe UI/service status; never contains private keys or config secrets. */
public final class LtmeshStatus {
    public static volatile String phase = "disconnected";
    public static volatile String error = "";

    private LtmeshStatus() {}
}
