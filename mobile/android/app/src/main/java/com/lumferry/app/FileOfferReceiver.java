package com.lumferry.app;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

import org.json.JSONObject;

/** 处理系统通知上的「忽略」按钮：通知电脑立刻结束等待并清除本条邀请。 */
public class FileOfferReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context context, Intent intent) {
        if (context == null || intent == null) return;
        if (!FileOfferNotifier.ACTION_DECLINE.equals(intent.getAction())) return;
        final Context appCtx = context.getApplicationContext();
        final String offer = intent.getStringExtra(FileOfferNotifier.EXTRA_OFFER_JSON);
        FileOfferNotifier.cancel(appCtx);
        FileOfferNotifier.clearPending(appCtx);
        if (offer == null || offer.isEmpty()) return;
        final PendingResult pending = goAsync();
        new Thread(() -> {
            try {
                JSONObject o = new JSONObject(offer);
                FileOfferNotifier.postDecline(o.optString("ip", ""), o.optInt("port", 0), o.optString("job", ""));
            } catch (Exception ignored) {
            } finally {
                try {
                    pending.finish();
                } catch (Exception ignored) {
                }
            }
        }, "LumferryOfferDecline").start();
    }
}
