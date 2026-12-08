package io.github.joshsymonds.orrery.push

import android.util.Log
import io.github.joshsymonds.orrery.BackgroundWork
import io.github.joshsymonds.orrery.ServerSettings
import io.github.joshsymonds.orrery.api.AlertAckState
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.DesignKey
import io.github.joshsymonds.orrery.api.LiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.sendPendingAcks
import org.json.JSONException
import org.json.JSONObject
import org.unifiedpush.android.connector.FailedReason
import org.unifiedpush.android.connector.PushService
import org.unifiedpush.android.connector.data.PushEndpoint
import org.unifiedpush.android.connector.data.PushMessage

private const val TAG = "OrreryPushService"
private const val CLEAR_KIND = "clear"
private const val SILENT_TRUE = "true"

class OrreryPushService : PushService() {
    override fun onNewEndpoint(endpoint: PushEndpoint, instance: String) {
        val keys = endpoint.pubKeySet
        if (keys == null) {
            Log.w(TAG, "endpoint without keys; not registering")
            return
        }
        val registration = PushRegistration(ServerSettings(this), PushPreferences(this))
        BackgroundWork.run("push registration") {
            registration.register(endpoint.url, keys.pubKey, keys.auth)
        }
    }

    override fun onMessage(message: PushMessage, instance: String) {
        if (!message.decrypted) {
            Log.w(TAG, "dropped push that did not decrypt")
            return
        }
        val json = try {
            JSONObject(String(message.content, Charsets.UTF_8))
        } catch (e: JSONException) {
            Log.w(TAG, "dropped malformed push", e)
            return
        }
        if (json.optString("kind") == CLEAR_KIND) {
            val clear = parseClear(json) ?: return
            if (clear.id.isNotEmpty()) {
                PushNotifier(this).cancelAlert(clear.id)
                AlertBook(this).cleared(clear.id, clear.seen)
                return
            }
            PushNotifier(this).clear(
                clear.host,
                clear.pane,
                clear.session,
                clear.seen,
                epic = clear.epic,
                alert = clear.alert,
                account = clear.account,
                design = clear.design,
            )
            return
        }
        val event = parse(json) ?: return
        if (event.id.isEmpty()) {
            PushNotifier(this).show(event)
            return
        }
        postOnce(event)
    }

    /**
     * Posts a push with an id once per id: a repeat, from an earlier push, posts nothing and acks nothing. A posted push is
     * acked as delivered, and also as seen when the app is started, since the alert is then shown in the foreground. The
     * notification is not cancelled by the seen ack. The acks are sent on the background; a call that fails keeps them in
     * the book, and the next call from any sender carries them. An alert acked seen this way reads as read in the book,
     * whether the push or the take recorded it first.
     */
    private fun postOnce(event: PushEvent) {
        val book = AlertBook(this)
        if (!book.showOnce(event.id) { PushNotifier(this).show(event) }) return
        book.ack(event.id, AlertAckState.DELIVERED)
        if (LiveStreams.started) book.ack(event.id, AlertAckState.SEEN)
        BackgroundWork.run("alert delivered ack") {
            val settings = ServerSettings(this)
            val client = OrreryClient(settings.serverUrl, device = settings.device)
            sendPendingAcks(client, settings.device.takeCursor, book)
        }
    }

    override fun onRegistrationFailed(reason: FailedReason, instance: String) {
        Log.w(TAG, "registration failed: $reason")
    }

    override fun onUnregistered(instance: String) {
        Log.w(TAG, "unregistered by distributor")
    }

    private fun parse(json: JSONObject): PushEvent? {
        val event = try {
            PushEvent(
                pane = json.getString("pane"),
                host = json.getString("host"),
                project = json.getString("project"),
                state = json.getString("state"),
                summary = json.getString("summary"),
                label = json.getString("label"),
                question = json.getString("question"),
                questionHash = json.getString("question_hash"),
                options = json.optJSONArray("options")?.let { array -> List(array.length()) { array.optString(it) } }
                    .orEmpty(),
                request = json.optString("request"),
                session = json.optString("session"),
                epic = json.optString("epic"),
                alert = json.optString("alert"),
                account = json.optString("account"),
                block = json.optString("block"),
                blockRef = json.optString("block_ref"),
                time = optDecimal(json.optString("time")),
                silent = json.opt("silent") == SILENT_TRUE,
                design = designKeyOf(json),
                id = json.optString("id"),
            )
        } catch (e: JSONException) {
            Log.w(TAG, "dropped malformed push", e)
            return null
        }
        if (event.pane.isEmpty() && event.session.isEmpty() && event.epic.isEmpty() && event.alert.isEmpty() &&
            event.account.isEmpty() && event.design == null
        ) {
            Log.w(TAG, "dropped push naming no pane, session, epic, alert, account or design")
            return null
        }
        return event
    }

    private fun parseClear(json: JSONObject): ClearEvent? {
        val clear = try {
            ClearEvent(
                host = json.getString("host"),
                pane = json.optString("pane"),
                session = json.optString("session"),
                epic = json.optString("epic"),
                alert = json.optString("alert"),
                account = json.optString("account"),
                design = designKeyOf(json),
                seen = decimal(json.getString("seen")),
                id = json.optString("id"),
            )
        } catch (e: JSONException) {
            Log.w(TAG, "dropped malformed clear", e)
            return null
        }
        if (clear.pane.isEmpty() && clear.session.isEmpty() && clear.epic.isEmpty() && clear.alert.isEmpty() &&
            clear.account.isEmpty() && clear.design == null
        ) {
            Log.w(TAG, "dropped clear naming no pane, session, epic, alert, account or design")
            return null
        }
        return clear
    }

    // designKeyOf is the design a notice or clear names, with the part of it the notice is about, as internal/push sends
    // them (design, design_epic, design_contract, design_question and design_step); null when it names no design.
    private fun designKeyOf(json: JSONObject): DesignKey? {
        val design = json.optString("design")
        if (design.isEmpty()) return null
        return DesignKey(
            design = design,
            epic = json.optString("design_epic"),
            contract = json.optString("design_contract"),
            question = json.optString("design_question"),
            step = json.optString("design_step"),
        )
    }

    private fun optDecimal(text: String): Long = if (text.isEmpty()) 0L else decimal(text)

    private fun decimal(text: String): Long = text.toLongOrNull() ?: throw JSONException("not decimal: $text")
}

private data class ClearEvent(
    val host: String,
    val pane: String,
    val session: String,
    val epic: String,
    val alert: String,
    val account: String,
    val design: DesignKey?,
    val seen: Long,
    val id: String,
)
