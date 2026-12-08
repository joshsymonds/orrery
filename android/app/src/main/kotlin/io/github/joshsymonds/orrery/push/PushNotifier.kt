package io.github.joshsymonds.orrery.push

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.RemoteInput
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.drawable.Icon
import android.os.Bundle
import io.github.joshsymonds.orrery.MainActivity
import io.github.joshsymonds.orrery.R
import io.github.joshsymonds.orrery.api.AlertShade
import io.github.joshsymonds.orrery.api.DesignKey
import io.github.joshsymonds.orrery.api.InboxAlert
import io.github.joshsymonds.orrery.api.parseAlertKey
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.ACTION_KEY
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.ACTION_REPLY
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.CHANNEL_ID
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_ALERT_ID
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_KEY
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_NOTIFICATION_ID
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_PANE
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_QUESTION_HASH
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_TIME
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.REMOTE_INPUT_KEY
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.notificationId
import org.json.JSONException
import org.json.JSONObject

data class PushEvent(
    val pane: String,
    val host: String,
    val project: String,
    val state: String,
    val summary: String,
    val label: String,
    val question: String,
    val questionHash: String,
    val options: List<String> = emptyList(),
    val request: String = "",
    val session: String = "",
    val epic: String = "",
    val alert: String = "",
    val account: String = "",
    val block: String = "",
    val blockRef: String = "",
    val time: Long = 0L,
    val silent: Boolean = false,
    val design: DesignKey? = null,
    val id: String = "",
)

// expanded, when set, is the notification's expanded text, shown when it is opened.
private class PushNotice(val title: String, val text: String, val channelId: String, val expanded: String? = null)

// How a waiting pane's stored question reads: an AskUserQuestion value with its first question's text, a tool
// permission with its tool and detail, or anything else.
private sealed interface Prompt {
    class Asked(val question: String) : Prompt
    class Permission(val tool: String, val detail: String) : Prompt
    object Plain : Prompt
}

class PushNotifier(private val context: Context) : AlertShade {
    private val manager = context.getSystemService(NotificationManager::class.java)
    private val preferences = PushPreferences(context)

    /** Posts [event] and returns whether it posted: not when the permission is denied, or its channel is switched off. */
    fun show(event: PushEvent): Boolean {
        if (context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return false
        ensureChannels()
        val tag = tagOf(event.epic, event.session, event.pane, event.alert, event.account, event.design)
        val id = notificationId(event.host, tag)
        val replacedChannelId = manager.activeNotifications.firstOrNull { it.id == id }?.notification?.channelId
        val notice = noticeOf(event)
        val channelId = if (event.silent) SILENT_CHANNEL_ID else notice.channelId
        if (!preferences.posts(channelId)) return false
        val builder = Notification.Builder(context, channelId)
            .setSmallIcon(SMALL_ICON)
            .setContentTitle(notice.title)
            .setContentText(notice.text)
            .setContentIntent(contentIntent(event, tag, id))
            .setOnlyAlertOnce(replacedChannelId == channelId && event.state !in ALERTING_STATES)
            .setExtras(timeExtras(event.time, event.id))
        notice.expanded?.let { builder.setStyle(Notification.BigTextStyle().bigText(it)) }
        if (event.id.isNotEmpty()) builder.setDeleteIntent(deleteIntentOf(event.id, event.host, tag))
        actionsOf(event, tag, id).forEach { builder.addAction(it) }
        manager.notify(id, builder.build())
        return true
    }

    /** Posts [alert] as the push of it would be posted: the same notice, keyed by the alert's key, and carrying its id. */
    fun showAlert(alert: InboxAlert): Boolean {
        val key = parseAlertKey(alert.key)
        val design = if (key.design.isEmpty()) {
            null
        } else {
            DesignKey(key.design, key.designEpic, key.designContract, key.designQuestion, key.designStep)
        }
        return show(
            PushEvent(
                pane = key.pane,
                host = key.host,
                project = alert.title,
                state = alert.state,
                summary = alert.body,
                label = "",
                question = "",
                questionHash = "",
                session = key.session,
                epic = key.epic,
                alert = key.alert,
                account = key.account,
                block = alert.block,
                time = alert.time,
                silent = alert.quiet,
                design = design,
                id = alert.id,
            ),
        )
    }

    /** Cancels the active notification posted for the alert [id], and no other. */
    fun cancelAlert(id: String) {
        manager.activeNotifications
            .filter { it.notification.extras.getString(EXTRA_ALERT_ID) == id }
            .forEach { manager.cancel(it.id) }
    }

    override fun show(alert: InboxAlert): Boolean = showAlert(alert)

    override fun cancel(id: String) {
        cancelAlert(id)
    }

    fun showResult(notificationId: Int, title: String, text: String) {
        if (context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
        ensureChannels()
        val existing = manager.activeNotifications.firstOrNull { it.id == notificationId }?.notification
        // A result keeps the alert of the notice it replaces, so swiping it away still acks that alert seen.
        val alert = existing?.extras?.getString(EXTRA_ALERT_ID).orEmpty()
        val builder = Notification.Builder(context, CHANNEL_ID)
            .setSmallIcon(SMALL_ICON)
            .setContentTitle(title)
            .setContentText(text)
            .setExtras(timeExtras(existing?.extras?.getLong(EXTRA_TIME) ?: 0L, alert))
        existing?.deleteIntent?.let { builder.setDeleteIntent(it) }
        existing?.contentIntent?.let { content ->
            builder.setContentIntent(content)
            builder.addAction(Notification.Action.Builder(Icon.createWithResource(context, SMALL_ICON), "Open", content).build())
        }
        manager.notify(notificationId, builder.build())
    }

    fun clear(
        host: String,
        pane: String,
        session: String,
        seen: Long,
        epic: String = "",
        alert: String = "",
        account: String = "",
        design: DesignKey? = null,
    ) {
        val id = notificationId(host, tagOf(epic, session, pane, alert, account, design))
        val notice = manager.activeNotifications.firstOrNull { it.id == id } ?: return
        if (notice.notification.extras.getLong(EXTRA_TIME) <= seen) manager.cancel(id)
    }

    internal fun ensureChannels() {
        manager.createNotificationChannel(
            NotificationChannel(CHANNEL_ID, QUESTIONS_CHANNEL_NAME, NotificationManager.IMPORTANCE_DEFAULT),
        )
        manager.createNotificationChannel(
            NotificationChannel(SILENT_CHANNEL_ID, REST_CHANNEL_NAME, NotificationManager.IMPORTANCE_LOW),
        )
    }

    // A design's notice is titled as the server titles it and reads its body; a question's body is the question, so it
    // expands to it in full. Whether it sounds is the push's own: a release is silent, every other design notice sounds.
    private fun noticeOf(event: PushEvent): PushNotice = when {
        event.design != null -> PushNotice(event.project, event.summary, CHANNEL_ID, expanded = event.summary)
        event.epic.isNotEmpty() -> epicNotice(event)
        event.account.isNotEmpty() -> PushNotice(event.project, event.summary, SILENT_CHANNEL_ID)
        event.alert.isNotEmpty() -> PushNotice(event.project, event.summary, CHANNEL_ID)
        else -> paneNotice(event)
    }

    private fun epicNotice(event: PushEvent): PushNotice {
        val slug = event.epic.substringAfterLast("/")
        return when (event.block) {
            "question" -> PushNotice("$slug asks you a question", event.summary, CHANNEL_ID, expanded = event.summary)
            "release_step" -> PushNotice("$slug: release step ${event.blockRef} failed", event.summary, CHANNEL_ID)
            "contract" -> PushNotice("$slug: a contract is ready to read", event.summary, SILENT_CHANNEL_ID)
            "report" -> PushNotice("$slug: its report is ready", event.summary, SILENT_CHANNEL_ID)
            else -> PushNotice("$slug needs you", event.summary, CHANNEL_ID)
        }
    }

    private fun paneNotice(event: PushEvent): PushNotice {
        val text = event.summary.ifEmpty { event.label }
        val dir = event.project
        return when (event.state) {
            "waiting" -> askNotice(event)
            "failed" -> PushNotice("$dir · failed", text, CHANNEL_ID)
            "interrupted" -> PushNotice("$dir · cut off", text, CHANNEL_ID)
            "lost" -> PushNotice("$dir · lost its process", text, CHANNEL_ID)
            "done" -> PushNotice("$dir · done", text, SILENT_CHANNEL_ID)
            else -> PushNotice("$dir · ${event.state}", text, SILENT_CHANNEL_ID)
        }
    }

    // A waiting session or pane is titled by its directory and what it asks. Its text is the question, or its detail or
    // summary; an ask with options is titled by its directory alone and expands to its question and numbered options.
    private fun askNotice(event: PushEvent): PushNotice {
        val dir = event.project
        val fallback = event.summary.ifEmpty { event.label }
        if (event.session.isNotEmpty()) {
            return when {
                event.options.isNotEmpty() -> optionsNotice(dir, event.question.ifEmpty { fallback }, event.options)
                event.question.isEmpty() -> PushNotice("$dir $UNREADABLE_ASK", fallback, CHANNEL_ID)
                else -> PushNotice("$dir asks: ${event.question}", fallback, CHANNEL_ID)
            }
        }
        if (event.question.isEmpty()) return PushNotice("$dir $UNREADABLE_ASK", fallback, CHANNEL_ID)
        return when (val prompt = promptOf(event.question)) {
            is Prompt.Asked -> askedNotice(dir, prompt.question, event.options, fallback)
            is Prompt.Permission -> PushNotice("$dir asks to run ${prompt.tool}", prompt.detail.ifEmpty { fallback }, CHANNEL_ID)
            Prompt.Plain -> PushNotice("$dir $UNREADABLE_ASK", fallback, CHANNEL_ID)
        }
    }

    private fun askedNotice(dir: String, question: String, options: List<String>, fallback: String): PushNotice =
        if (options.isNotEmpty()) optionsNotice(dir, question, options) else PushNotice("$dir asks: $question", fallback, CHANNEL_ID)

    private fun optionsNotice(dir: String, question: String, options: List<String>): PushNotice {
        val lines = listOf(question) + options.mapIndexed { index, label -> "${index + 1}. $label" }
        return PushNotice("$dir asks", question, CHANNEL_ID, expanded = lines.joinToString("\n"))
    }

    // promptOf reads a pane's stored question the way the web does: an AskUserQuestion value by its first question's
    // text, else a tool permission by its tool, else plain text, which is also what text that is not a JSON object is.
    private fun promptOf(stored: String): Prompt {
        val json = try {
            JSONObject(stored)
        } catch (e: JSONException) {
            return Prompt.Plain
        }
        val question = json.optJSONArray("questions")?.optJSONObject(0)?.let { stringOf(it, "question") }.orEmpty()
        if (question.isNotEmpty()) return Prompt.Asked(question)
        val tool = stringOf(json, "tool")
        if (tool.isEmpty()) return Prompt.Plain
        return Prompt.Permission(tool, detailOf(json.optJSONObject("input")))
    }

    // detailOf is the detail a permission asks about: its command, else its file path, else its URL, else nothing.
    private fun detailOf(input: JSONObject?): String {
        for (key in listOf("command", "file_path", "url")) {
            val value = input?.let { stringOf(it, key) }.orEmpty()
            if (value.isNotEmpty()) return value
        }
        return ""
    }

    private fun stringOf(json: JSONObject, key: String): String = json.opt(key) as? String ?: ""

    private fun tagOf(epic: String, session: String, pane: String, alert: String, account: String, design: DesignKey?): String = when {
        design != null -> DESIGN_TAG_PREFIX + listOf(design.design, design.epic, design.contract, design.question, design.step).joinToString("|")
        epic.isNotEmpty() -> epic
        session.isNotEmpty() -> session
        pane.isNotEmpty() -> pane
        account.isNotEmpty() -> "$ACCOUNT_TAG_PREFIX$account"
        alert.isNotEmpty() -> "$ALERT_TAG_PREFIX$alert"
        else -> ""
    }

    // A design's notice offers no answer on the notification: its proposed contracts are read, a release is only told, and
    // anything else is opened where it is asked (round 8, android-design-notifications).
    private fun actionsOf(event: PushEvent, tag: String, id: Int): List<Notification.Action> = when {
        event.design != null -> when {
            event.state == RELEASED_STATE -> emptyList()
            event.design.contract.isNotEmpty() -> listOf(openAction(event, tag, id, READ_WORDS))
            else -> listOf(openAction(event, tag, id))
        }
        event.epic.isNotEmpty() -> listOf(openAction(event, tag, id))
        event.alert.isNotEmpty() || event.account.isNotEmpty() -> emptyList()
        event.session.isEmpty() && event.pane.isEmpty() -> emptyList()
        else -> paneOrSessionActions(event, tag, id)
    }

    private fun paneOrSessionActions(event: PushEvent, tag: String, id: Int): List<Notification.Action> {
        val reply = replyAction(event, tag, id)
        val options = event.options
        if (event.state != "waiting") return listOf(reply)
        if (event.session.isNotEmpty()) {
            return if (options.size in 1..MAX_ANSWER_ACTIONS) {
                answersThen(options.mapIndexed { index, label -> sessionAnswerAction(event, tag, id, index, label) }, reply)
            } else {
                listOf(openAction(event, tag, id), reply)
            }
        }
        if (event.question.isEmpty()) return listOf(reply)
        return when (promptOf(event.question)) {
            is Prompt.Asked -> if (options.size in 1..MAX_ANSWER_ACTIONS) {
                answersThen(options.mapIndexed { index, label -> paneKeyAction(event, tag, id, index + 1, label) }, reply)
            } else {
                listOf(openAction(event, tag, id), reply)
            }
            is Prompt.Permission -> PERMISSION_ANSWERS.mapIndexed { index, label -> paneKeyAction(event, tag, id, index + 1, label) }
            Prompt.Plain -> listOf(openAction(event, tag, id), reply)
        }
    }

    // Answers take the room up to three; Reply follows them only while fewer than three are offered.
    private fun answersThen(answers: List<Notification.Action>, reply: Notification.Action): List<Notification.Action> =
        if (answers.size < MAX_ANSWER_ACTIONS) answers + reply else answers

    private fun contentIntent(event: PushEvent, tag: String, id: Int, slot: String = "content"): PendingIntent {
        val intent = Intent(context, MainActivity::class.java)
            .putExtra(EXTRA_NOTIFICATION_ID, id)
            .putExtra(EXTRA_DIR, event.project)
            .withAlertId(event)
        when {
            event.design != null -> intent
                .putExtra(EXTRA_DESIGN, event.design.design)
                .putExtra(EXTRA_DESIGN_EPIC, event.design.epic)
                .putExtra(EXTRA_DESIGN_CONTRACT, event.design.contract)
                .putExtra(EXTRA_DESIGN_QUESTION, event.design.question)
                .putExtra(EXTRA_DESIGN_STEP, event.design.step)
                .putExtra(EXTRA_STATE, event.state)
            event.epic.isNotEmpty() -> {
                intent.putExtra(EXTRA_EPIC, event.epic)
                if (event.block.isNotEmpty()) intent.putExtra(EXTRA_BLOCK, event.block)
                if (event.blockRef.isNotEmpty()) intent.putExtra(EXTRA_BLOCK_REF, event.blockRef)
            }
            event.session.isNotEmpty() -> intent.putExtra(EXTRA_SESSION, event.session)
            event.pane.isNotEmpty() -> intent.putExtra(EXTRA_PANE, event.pane).putExtra(EXTRA_HOST, event.host)
        }
        return PendingIntent.getActivity(
            context,
            requestCode(event.host, tag, slot),
            intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
    }

    // Open has its own slot, apart from the notification's content intent, so each action's request code stays distinct. It
    // is titled [title], Open unless the notice is to be read.
    private fun openAction(event: PushEvent, tag: String, id: Int, title: String = "Open"): Notification.Action =
        Notification.Action.Builder(Icon.createWithResource(context, SMALL_ICON), title, contentIntent(event, tag, id, "open"))
            .build()

    // A pane's key n answers its question with key n, guarded by the question's hash.
    private fun paneKeyAction(event: PushEvent, tag: String, id: Int, key: Int, title: String): Notification.Action {
        val intent = Intent(ACTION_KEY)
            .setPackage(context.packageName)
            .putExtra(EXTRA_NOTIFICATION_ID, id)
            .putExtra(EXTRA_DIR, event.project)
            .putExtra(EXTRA_PANE, event.pane)
            .putExtra(EXTRA_HOST, event.host)
            .putExtra(EXTRA_KEY, key.toString())
            .putExtra(EXTRA_QUESTION_HASH, event.questionHash)
            .withAlertId(event)
        return answerAction(event, tag, key, title, intent)
    }

    // A session's option sends its label as the answer to its request.
    private fun sessionAnswerAction(event: PushEvent, tag: String, id: Int, index: Int, label: String): Notification.Action {
        val intent = Intent(ACTION_KEY)
            .setPackage(context.packageName)
            .putExtra(EXTRA_NOTIFICATION_ID, id)
            .putExtra(EXTRA_DIR, event.project)
            .putExtra(EXTRA_SESSION, event.session)
            .putExtra(EXTRA_REQUEST, event.request)
            .putExtra(EXTRA_ANSWER, label)
            .withAlertId(event)
        return answerAction(event, tag, index + 1, label, intent)
    }

    // A notification of an alert carries its id on the intents it sends, so that answering it, tapping it or swiping it away
    // acks the alert seen.
    private fun Intent.withAlertId(event: PushEvent): Intent =
        if (event.id.isEmpty()) this else putExtra(EXTRA_ALERT_ID, event.id)

    // Swiping the notification away acks its alert seen: the delete intent is a broadcast naming the alert.
    private fun deleteIntentOf(alert: String, host: String, tag: String): PendingIntent {
        val intent = Intent(context, AlertSeenReceiver::class.java).putExtra(EXTRA_ALERT_ID, alert)
        return PendingIntent.getBroadcast(
            context,
            requestCode(host, tag, "delete"),
            intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
    }

    private fun answerAction(event: PushEvent, tag: String, slot: Int, title: String, intent: Intent): Notification.Action {
        val pending = PendingIntent.getBroadcast(
            context,
            requestCode(event.host, tag, "answer$slot"),
            intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        return Notification.Action.Builder(Icon.createWithResource(context, SMALL_ICON), title, pending).build()
    }

    private fun replyAction(event: PushEvent, tag: String, id: Int): Notification.Action {
        val intent = Intent(ACTION_REPLY)
            .setPackage(context.packageName)
            .putExtra(EXTRA_NOTIFICATION_ID, id)
            .putExtra(EXTRA_DIR, event.project)
            .putExtra(EXTRA_HOST, event.host)
            .withAlertId(event)
        if (event.session.isNotEmpty()) {
            intent.putExtra(EXTRA_SESSION, event.session)
        } else {
            intent.putExtra(EXTRA_PANE, event.pane)
        }
        val pending = PendingIntent.getBroadcast(
            context,
            requestCode(event.host, tag, "reply"),
            intent,
            PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val remoteInput = RemoteInput.Builder(REMOTE_INPUT_KEY).setLabel("Reply").build()
        return Notification.Action.Builder(Icon.createWithResource(context, SMALL_ICON), "Reply", pending)
            .addRemoteInput(remoteInput)
            .build()
    }

    private fun requestCode(host: String, tag: String, slot: String): Int = "$host|$tag|$slot".hashCode()

    private fun timeExtras(time: Long, alertId: String = ""): Bundle = Bundle().apply {
        putLong(EXTRA_TIME, time)
        if (alertId.isNotEmpty()) putString(EXTRA_ALERT_ID, alertId)
    }

    companion object {
        const val CHANNEL_ID = "panes"
        const val SILENT_CHANNEL_ID = "panes-silent"
        const val QUESTIONS_CHANNEL_NAME = "Questions and failures"
        const val REST_CHANNEL_NAME = "Everything else"
        private const val UNREADABLE_ASK = "asks you a question"
        const val ACTION_KEY = "io.github.joshsymonds.orrery.action.KEY"
        const val ACTION_REPLY = "io.github.joshsymonds.orrery.action.REPLY"
        const val EXTRA_PANE = "io.github.joshsymonds.orrery.extra.PANE"
        const val EXTRA_SESSION = "io.github.joshsymonds.orrery.extra.SESSION"
        const val EXTRA_EPIC = "io.github.joshsymonds.orrery.extra.EPIC"
        const val EXTRA_BLOCK = "io.github.joshsymonds.orrery.extra.BLOCK"
        const val EXTRA_BLOCK_REF = "io.github.joshsymonds.orrery.extra.BLOCK_REF"
        const val EXTRA_KEY = "io.github.joshsymonds.orrery.extra.KEY"
        const val EXTRA_QUESTION_HASH = "io.github.joshsymonds.orrery.extra.QUESTION_HASH"
        const val EXTRA_NOTIFICATION_ID = "io.github.joshsymonds.orrery.extra.NOTIFICATION_ID"
        const val EXTRA_TIME = "io.github.joshsymonds.orrery.extra.TIME"
        const val EXTRA_ALERT_ID = "io.github.joshsymonds.orrery.extra.ALERT_ID"
        const val EXTRA_DIR = "io.github.joshsymonds.orrery.extra.DIR"
        const val EXTRA_HOST = "io.github.joshsymonds.orrery.extra.HOST"
        const val EXTRA_REQUEST = "io.github.joshsymonds.orrery.extra.REQUEST"
        const val EXTRA_ANSWER = "io.github.joshsymonds.orrery.extra.ANSWER"
        const val EXTRA_DESIGN = "io.github.joshsymonds.orrery.extra.DESIGN"
        const val EXTRA_DESIGN_EPIC = "io.github.joshsymonds.orrery.extra.DESIGN_EPIC"
        const val EXTRA_DESIGN_CONTRACT = "io.github.joshsymonds.orrery.extra.DESIGN_CONTRACT"
        const val EXTRA_DESIGN_QUESTION = "io.github.joshsymonds.orrery.extra.DESIGN_QUESTION"
        const val EXTRA_DESIGN_STEP = "io.github.joshsymonds.orrery.extra.DESIGN_STEP"
        const val EXTRA_STATE = "io.github.joshsymonds.orrery.extra.STATE"
        const val REMOTE_INPUT_KEY = "reply"
        private const val ALERT_TAG_PREFIX = "alert:"
        private const val ACCOUNT_TAG_PREFIX = "account:"
        private const val DESIGN_TAG_PREFIX = "design:"
        private const val RELEASED_STATE = "done"
        private const val READ_WORDS = "Read"
        private val PERMISSION_ANSWERS = listOf("Yes", "Don't ask again", "No")
        private const val MAX_ANSWER_ACTIONS = 3
        private val ALERTING_STATES = setOf("waiting", "failed")
        private val SMALL_ICON = R.drawable.ic_notification

        fun notificationId(host: String, key: String): Int = "$host|$key".hashCode()
    }
}
