package io.github.joshsymonds.orrery.api

import android.content.Context
import android.content.SharedPreferences
import android.database.sqlite.SQLiteDatabase
import androidx.core.database.sqlite.transaction
import java.util.WeakHashMap
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import org.json.JSONArray
import org.json.JSONObject
import java.io.IOException

/**
 * The phone's record of the client inbox's alerts, in its own database: each alert it has heard of, with the
 * Inbox.Take seq it came at, the earliest seen time the server holds for it, this device's own delivered and seen times, and
 * whether it is read; the delivered and seen times of alerts acked before the book holds their record, since a push can
 * come before the take; the ids whose notification the phone has posted; and the alert acks not yet sent. Every method is
 * synchronized, so the push service, the receivers and the UI may call them from any thread. An entry whose alert is more
 * than 14 days old is dropped on each write, as the notice history is served.
 */
class AlertBook(
    context: Context,
    private val now: () -> Long = { System.currentTimeMillis() / 1000L },
) {
    // One snapshot per application. The push service, receivers and activity see each other's writes
    // without parsing the entire history again or installing a listener for each new receiver.
    private val shared = synchronized(LOCK) {
        val legacy = context.getSharedPreferences(PREFERENCES_NAME, Context.MODE_PRIVATE)
        stores.getOrPut(legacy) {
            val db = context.applicationContext.openOrCreateDatabase(PREFERENCES_NAME, Context.MODE_PRIVATE, null)
            Shared(db, open(db, legacy), now() - HISTORY_SECONDS)
        }
    }

    val rows: StateFlow<List<NoticeRow>> = shared.rows.asStateFlow()

    /** Inserts or updates each alert of [alerts], and marks read each unread row whose id [alerts] does not hold. */
    fun listed(alerts: List<InboxAlert>) {
        write {
            val held = alerts.mapTo(HashSet()) { it.id }
            for (alert in alerts) {
                hear(alert, records[alert.id]?.seq ?: 0L)
            }
            for (id in records.keys.toList()) {
                val record = records.getValue(id)
                if (id !in held && !record.read) records[id] = record.copy(read = true)
            }
        }
    }

    /** Inserts or updates [alert], which came at the Inbox.Take seq [seq]. */
    fun taken(alert: InboxAlert, seq: Long, delivered: Boolean = false) {
        write { at ->
            hear(alert, seq)
            if (delivered) acknowledge(alert.id, AlertAckState.DELIVERED, at)
        }
    }

    /** Marks the row of [id] read, and records [seen] as the earliest seen time the server holds for it. */
    fun cleared(id: String, seen: Long) {
        write {
            records[id]?.let { record ->
                records[id] = record.copy(
                    alert = record.alert.copy(seen = earliest(record.alert.seen, seen)),
                    read = true,
                )
            }
        }
    }

    /**
     * Calls [post] only when [id]'s notification has not been posted before, and records [id] as posted only when [post]
     * returns true. Returns whether it posted.
     */
    fun showOnce(id: String, post: () -> Boolean): Boolean = synchronized(LOCK) {
        val wasPosted = shared.book.posted.contains(id)
        val shown = !wasPosted && post()
        if (shown) write { posted.add(id) }
        shown
    }

    /**
     * Records this device's [state] for the alert [id] at now(), and queues its ack. Nothing is queued when that state is
     * already recorded for the alert. An alert the book does not hold yet keeps the state until its record is written, so
     * the record that Inbox.List or Inbox.Take writes later has it.
     */
    fun ack(id: String, state: AlertAckState) = ackAll(listOf(id), state)

    /** Marking the entire inbox seen is a single transaction. */
    fun ackAll(ids: List<String>, state: AlertAckState) {
        write { at -> for (id in ids) acknowledge(id, state, at) }
    }

    /** The ids of the unread rows, newest first. */
    fun unseen(): List<String> = synchronized(LOCK) {
        shared.book.rowsAt(now() - HISTORY_SECONDS).filter { !it.read }.map { it.id }
    }

    /** The alert acks not yet sent, in the order they were queued. */
    fun pendingAcks(): List<AlertAck> = synchronized(LOCK) { shared.book.acks.toList() }

    /** Drops [acks] from the queue of acks not yet sent: each one listed, and no other. */
    fun acksSent(acks: List<AlertAck>) {
        write {
            for (ack in acks) this.acks.remove(ack)
        }
    }

    private class Shared(val db: SQLiteDatabase, var book: Book, cutoff: Long) {
        val rows = MutableStateFlow(book.rowsAt(cutoff))
    }

    private inline fun write(change: Book.(at: Long) -> Unit) {
        synchronized(LOCK) {
            val at = now()
            val previous = shared.book
            val next = previous.copyForWrite()
            next.change(at)
            next.dropBefore(at - HISTORY_SECONDS)
            if (next == previous) return
            shared.db.transaction { save(this, previous, next) }
            shared.book = next
            if (next.records != previous.records) shared.rows.value = next.rowsAt(at - HISTORY_SECONDS)
        }
    }

    // Creating the table and importing the old preference file commit together. A process death
    // before clearing preferences cannot reimport stale data over newer records.
    private fun open(db: SQLiteDatabase, legacy: SharedPreferences): Book {
        if (db.version == 0) {
            db.transaction {
                execSQL("CREATE TABLE book (name TEXT PRIMARY KEY, value TEXT NOT NULL)")
                save(this, Book(), loadLegacy(legacy))
                version = 1
            }
        }
        if (legacy.all.isNotEmpty()) legacy.edit().clear().apply()
        val book = Book()
        db.rawQuery("SELECT name, value FROM book ORDER BY rowid", null).use { cursor ->
            while (cursor.moveToNext()) {
                val key = cursor.getString(0)
                val value = cursor.getString(1)
                when (key) {
                    POSTED_KEY -> JSONArray(value).let { array ->
                        for (i in 0 until array.length()) book.posted.add(array.getString(i))
                    }
                    ACKS_KEY -> JSONArray(value).let { array ->
                        for (i in 0 until array.length()) book.acks.add(array.getJSONObject(i).toAck())
                    }
                    EARLY_KEY -> JSONArray(value).let { array ->
                        for (i in 0 until array.length()) {
                            val ack = array.getJSONObject(i).toEarly()
                            book.early[ack.id] = ack
                        }
                    }
                    else -> {
                        val record = JSONObject(value).toRecord()
                        book.records[record.alert.id] = record
                    }
                }
            }
        }
        return book
    }

    private fun loadLegacy(preferences: SharedPreferences): Book {
        val records = LinkedHashMap<String, AlertRecord>()
        val recordArray = JSONArray(preferences.getString(RECORDS_KEY, null) ?: "[]")
        for (index in 0 until recordArray.length()) {
            val record = recordArray.getJSONObject(index).toRecord()
            records[record.alert.id] = record
        }
        val postedArray = JSONArray(preferences.getString(POSTED_KEY, null) ?: "[]")
        val posted = (0 until postedArray.length()).mapTo(LinkedHashSet()) { postedArray.getString(it) }
        val ackArray = JSONArray(preferences.getString(ACKS_KEY, null) ?: "[]")
        val acks = (0 until ackArray.length()).mapTo(ArrayList()) { ackArray.getJSONObject(it).toAck() }
        val earlyArray = JSONArray(preferences.getString(EARLY_KEY, null) ?: "[]")
        val early = LinkedHashMap<String, EarlyAck>()
        for (index in 0 until earlyArray.length()) {
            val ack = earlyArray.getJSONObject(index).toEarly()
            early[ack.id] = ack
        }
        return Book(records, posted, acks, early)
    }

    private fun save(db: SQLiteDatabase, before: Book, after: Book) {
        fun put(key: String, value: String) {
            db.execSQL(
                "INSERT INTO book VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value",
                arrayOf(key, value),
            )
        }
        for ((id, record) in after.records) {
            if (record != before.records[id]) put("alert:$id", record.toJson().toString())
        }
        for (id in before.records.keys) {
            if (id !in after.records) db.execSQL("DELETE FROM book WHERE name = ?", arrayOf("alert:$id"))
        }
        if (after.posted != before.posted) put(POSTED_KEY, JSONArray(after.posted.toList()).toString())
        if (after.acks != before.acks) put(ACKS_KEY, JSONArray(after.acks.map { it.toJson() }).toString())
        if (after.early != before.early) put(EARLY_KEY, JSONArray(after.early.values.map { it.toJson() }).toString())
    }

    private data class Book(
        val records: MutableMap<String, AlertRecord> = LinkedHashMap(),
        val posted: MutableSet<String> = LinkedHashSet(),
        val acks: MutableList<AlertAck> = ArrayList(),
        val early: MutableMap<String, EarlyAck> = LinkedHashMap(),
    ) {
        fun copyForWrite() = Book(LinkedHashMap(records), LinkedHashSet(posted), ArrayList(acks), LinkedHashMap(early))

        fun acknowledge(id: String, state: AlertAckState, at: Long) {
            val record = records[id]
            val recorded = record?.timeOf(state) ?: early[id]?.timeOf(state) ?: 0L
            if (recorded == 0L) {
                if (record != null) {
                    records[id] = record.acked(state, at)
                } else {
                    early[id] = (early[id] ?: EarlyAck(id)).acked(state, at)
                }
                acks.add(AlertAck(id, state, at))
            }
        }

        /** Stores [alert] at the Inbox.Take seq [seq], with the acks this device gave it before the book held its record. */
        fun hear(alert: InboxAlert, seq: Long) {
            records[alert.id] = heard(records[alert.id], alert, seq, early.remove(alert.id))
        }

        /** The rows of the alerts timed at or after [cutoff], newest first. */
        fun rowsAt(cutoff: Long): List<NoticeRow> = records.values
            .filter { it.alert.time >= cutoff }
            .sortedByDescending { it.alert.time }
            .map { noticeRowOf(it.alert, it.read) }

        /** Drops the alerts timed before [cutoff] with their posted ids, and the early acks given before [cutoff]. */
        fun dropBefore(cutoff: Long) {
            val dropped = records.values.filter { it.alert.time < cutoff }.map { it.alert.id }
            for (id in dropped) {
                records.remove(id)
                posted.remove(id)
            }
            early.values.removeAll { it.at < cutoff }
        }
    }

    companion object {
        private const val PREFERENCES_NAME = "orrery-alerts"
        private const val RECORDS_KEY = "alerts"
        private const val POSTED_KEY = "posted"
        private const val ACKS_KEY = "acks"
        private const val EARLY_KEY = "early"
        private const val HISTORY_SECONDS = 14L * 24L * 60L * 60L

        // Every AlertBook reads and writes the one shared store, so the lock is shared too: two instances must not
        // interleave a read and a write of it.
        private val LOCK = Any()
        private val stores = WeakHashMap<SharedPreferences, Shared>()
    }
}

/** One alert the phone has heard of: its fields, the seq it came at, and this device's own delivered and seen times. */
private data class AlertRecord(
    val alert: InboxAlert,
    val seq: Long,
    val deliveredHere: Long,
    val seenHere: Long,
    val read: Boolean,
) {
    fun timeOf(state: AlertAckState): Long = when (state) {
        AlertAckState.DELIVERED -> deliveredHere
        AlertAckState.SEEN -> seenHere
    }

    fun acked(state: AlertAckState, at: Long): AlertRecord = when (state) {
        AlertAckState.DELIVERED -> copy(deliveredHere = at)
        AlertAckState.SEEN -> copy(seenHere = at)
    }.settled()

    /** A record is read once it is seen anywhere: by the server, or by this device. */
    fun settled(): AlertRecord = copy(read = read || alert.seen != 0L || seenHere != 0L)
}

/**
 * The times this device gave an alert before the book held its record: the delivered and seen times, and when it last gave
 * one, which bounds how long the book keeps it.
 */
private data class EarlyAck(
    val id: String,
    val deliveredHere: Long = 0L,
    val seenHere: Long = 0L,
    val at: Long = 0L,
) {
    fun timeOf(state: AlertAckState): Long = when (state) {
        AlertAckState.DELIVERED -> deliveredHere
        AlertAckState.SEEN -> seenHere
    }

    fun acked(state: AlertAckState, at: Long): EarlyAck = when (state) {
        AlertAckState.DELIVERED -> copy(deliveredHere = at, at = at)
        AlertAckState.SEEN -> copy(seenHere = at, at = at)
    }
}

/**
 * The record of [alert] as an alert of the book now holds it, given the record it had before, if any, or else the acks this
 * device gave it before the book held a record.
 */
private fun heard(earlier: AlertRecord?, alert: InboxAlert, seq: Long, given: EarlyAck?): AlertRecord = AlertRecord(
    alert = alert.copy(seen = earliest(earlier?.alert?.seen ?: 0L, alert.seen)),
    seq = seq,
    deliveredHere = earlier?.deliveredHere ?: given?.deliveredHere ?: 0L,
    seenHere = earlier?.seenHere ?: given?.seenHere ?: 0L,
    read = earlier?.read == true,
).settled()

/** The earlier of two seen times, where 0 means none: the one that is set, or the earlier when both are. */
private fun earliest(first: Long, second: Long): Long = when {
    first == 0L -> second
    second == 0L -> first
    else -> minOf(first, second)
}

private fun AlertRecord.toJson(): JSONObject = JSONObject()
    .put("id", alert.id)
    .put("key", alert.key)
    .put("state", alert.state)
    .put("title", alert.title)
    .put("body", alert.body)
    .put("block", alert.block)
    .put("message", alert.message)
    .put("time", alert.time)
    .put("quiet", alert.quiet)
    .put("seen", alert.seen)
    .put("seq", seq)
    .put("deliveredHere", deliveredHere)
    .put("seenHere", seenHere)
    .put("read", read)

private fun JSONObject.toRecord(): AlertRecord = AlertRecord(
    alert = InboxAlert(
        id = getString("id"),
        key = getString("key"),
        state = getString("state"),
        title = getString("title"),
        body = getString("body"),
        block = getString("block"),
        message = getLong("message"),
        time = getLong("time"),
        quiet = getBoolean("quiet"),
        seen = getLong("seen"),
    ),
    seq = getLong("seq"),
    deliveredHere = getLong("deliveredHere"),
    seenHere = getLong("seenHere"),
    read = getBoolean("read"),
)

private fun EarlyAck.toJson(): JSONObject = JSONObject()
    .put("id", id)
    .put("deliveredHere", deliveredHere)
    .put("seenHere", seenHere)
    .put("at", at)

private fun JSONObject.toEarly(): EarlyAck = EarlyAck(
    id = getString("id"),
    deliveredHere = getLong("deliveredHere"),
    seenHere = getLong("seenHere"),
    at = getLong("at"),
)

private fun AlertAck.toJson(): JSONObject = JSONObject()
    .put("alertId", alertId)
    .put("state", state.name)
    .put("time", time)

private fun JSONObject.toAck(): AlertAck = AlertAck(
    alertId = getString("alertId"),
    state = AlertAckState.valueOf(getString("state")),
    time = getLong("time"),
)

/**
 * The parts an alert's key names, as the server writes it (internal/alertinbox keyString): 'pane:<host>:<pane>',
 * 'session:<id>', 'epic:<id>', 'alert:<name>', 'account:<name>' or 'design:<design>:<part>:<id>'. Each is empty when the key
 * does not name it.
 */
internal data class AlertKeyParts(
    val host: String = "",
    val pane: String = "",
    val session: String = "",
    val epic: String = "",
    val alert: String = "",
    val account: String = "",
    val design: String = "",
    val designEpic: String = "",
    val designContract: String = "",
    val designQuestion: String = "",
    val designStep: String = "",
)

internal fun parseAlertKey(key: String): AlertKeyParts {
    val rest = key.substringAfter(':', "")
    return when (key.substringBefore(':')) {
        "pane" -> AlertKeyParts(
            host = rest.substringBeforeLast(':', ""),
            pane = rest.substringAfterLast(':'),
        )
        "session" -> AlertKeyParts(session = rest)
        "epic" -> AlertKeyParts(epic = rest)
        "alert" -> AlertKeyParts(alert = rest)
        "account" -> AlertKeyParts(account = rest)
        "design" -> designParts(rest)
        else -> AlertKeyParts()
    }
}

private fun designParts(rest: String): AlertKeyParts {
    val fields = rest.split(':', limit = 3)
    val design = fields[0]
    val id = fields.getOrElse(2) { "" }
    return when (fields.getOrElse(1) { "" }) {
        "epic" -> AlertKeyParts(design = design, designEpic = id)
        "contract" -> AlertKeyParts(design = design, designContract = id)
        "question" -> AlertKeyParts(design = design, designQuestion = id)
        "step" -> AlertKeyParts(design = design, designStep = id)
        else -> AlertKeyParts(design = design)
    }
}

/** The notice row of [alert], as the notice history shows it: its key's parts, its block as its kind, and [read]. */
fun noticeRowOf(alert: InboxAlert, read: Boolean): NoticeRow {
    val key = parseAlertKey(alert.key)
    return NoticeRow(
        pane = key.pane,
        session = key.session,
        epic = key.epic,
        alert = key.alert,
        state = alert.state,
        title = alert.title,
        body = alert.body,
        blockKind = alert.block,
        blockRef = "",
        time = alert.time,
        read = read,
        host = key.host,
        account = key.account,
        design = key.design,
        designEpic = key.designEpic,
        designContract = key.designContract,
        designQuestion = key.designQuestion,
        designStep = key.designStep,
        message = alert.message,
        id = alert.id,
    )
}

/** Cancels the alert notifications of the phone's shade: the streams post none, so they only cancel. */
interface AlertShade {
    /** Cancels the notification posted for the alert [id], if one is shown. */
    fun cancel(id: String)
}

/**
 * Sends the alert acks [book] holds, with [through] as the seq read to, in one Inbox.Ack. The acks are dropped from the
 * book on success, and kept on an IOException, which returns false, so the next call sends them. With none pending it
 * makes no call.
 */
fun sendPendingAcks(client: OrreryClient, through: Long, book: AlertBook): Boolean {
    val pending = book.pendingAcks()
    if (pending.isEmpty()) return true
    return try {
        client.ackInbox(through, emptyList(), pending)
        book.acksSent(pending)
        true
    } catch (e: IOException) {
        false
    }
}
