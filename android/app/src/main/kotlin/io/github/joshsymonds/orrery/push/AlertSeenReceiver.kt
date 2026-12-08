package io.github.joshsymonds.orrery.push

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import io.github.joshsymonds.orrery.BackgroundWork
import io.github.joshsymonds.orrery.ServerSettings
import io.github.joshsymonds.orrery.api.AlertAckState
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.sendPendingAcks
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_ALERT_ID

/**
 * Acks an alert seen when the owner swipes its notification away: the notification's delete intent names the alert. The
 * work runs on a plain thread under goAsync, as a notification action's does.
 */
class AlertSeenReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val alert = intent.getStringExtra(EXTRA_ALERT_ID).orEmpty()
        if (alert.isEmpty()) return
        val pending = goAsync()
        BackgroundWork.run("alert seen") {
            try {
                ackAlertSeen(context, alert)
            } finally {
                pending.finish()
            }
        }
    }
}

/**
 * Acks the alert [id] seen on this phone, then sends the acks the book holds in one call. A call that fails keeps them in
 * the book for the next call, so the ack is not lost.
 */
internal fun ackAlertSeen(context: Context, id: String) {
    val settings = ServerSettings(context)
    val client = OrreryClient(settings.serverUrl, device = settings.device)
    val book = AlertBook(context)
    book.ack(id, AlertAckState.SEEN)
    sendPendingAcks(client, settings.device.takeCursor, book)
}
