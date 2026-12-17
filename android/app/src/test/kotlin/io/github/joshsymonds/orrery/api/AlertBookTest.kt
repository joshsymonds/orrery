package io.github.joshsymonds.orrery.api

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertAckState as AlertAckStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxAckResponse
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val ALERTS_PREFERENCES = "orrery-alerts"
private const val NOW = 1_700_000_000L
private const val DAY = 86_400L
private const val DESIGN = "example-owner/example-design"

// The alert book's clock is the test's own: each test moves it by setting clock, and no test reads the real one.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class AlertBookTest {
    private lateinit var context: Context
    private var clock = NOW

    @Before
    fun setUp() {
        context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences(ALERTS_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        clock = NOW
    }

    private fun book(): AlertBook = AlertBook(context) { clock }

    private fun alert(id: String, key: String = "alert:severe", time: Long = NOW): InboxAlert = InboxAlert(
        id = id,
        key = key,
        state = "waiting",
        title = "Build",
        body = "Build finished",
        block = "question",
        message = 9L,
        time = time,
        quiet = false,
        seen = 0L,
    )

    private fun AlertBook.ids(): List<String> = rows.value.map { it.id }

    @Test
    fun anAckMigratesLegacyHistoryWithoutSerializingAllAlertsTogether() {
        val prefs = context.getSharedPreferences(ALERTS_PREFERENCES, Context.MODE_PRIVATE)
        val old = """{"id":"old","key":"session:test","state":"","title":"t","body":"b","block":"","message":1,
            "time":$NOW,"quiet":false,"seen":0,"seq":7,"deliveredHere":0,"seenHere":0,"read":false}"""
        prefs.edit().putString("alerts", "[$old]").putString("posted", """["old"]""").commit()
        val first = book()
        first.taken(alert("new"), 8L)
        first.ack("old", AlertAckState.SEEN)
        assertFalse("large JSON array retained", prefs.contains("alerts"))
        val reopened = book()
        assertEquals(setOf("new", "old"), reopened.ids().toSet())
        assertEquals(listOf("new"), reopened.unseen())
        assertEquals(listOf(AlertAck("old", AlertAckState.SEEN, NOW)), reopened.pendingAcks())
        assertFalse(reopened.showOnce("old") { error("duplicate notification") })
    }

    @Test
    fun noticeRowOfMapsEachKindOfKeyAsTheServerWritesIt() {
        val base = NoticeRow(
            pane = "",
            session = "",
            epic = "",
            alert = "",
            state = "waiting",
            title = "Build",
            body = "Build finished",
            blockKind = "question",
            blockRef = "",
            time = NOW,
            read = false,
            message = 9L,
            id = "alert-1",
        )
        val cases = listOf(
            "pane:devbox:%7" to base.copy(pane = "%7", host = "devbox"),
            "session:sess-1" to base.copy(session = "sess-1"),
            "epic:example-repo/example-epic" to base.copy(epic = "example-repo/example-epic"),
            "alert:severe" to base.copy(alert = "severe"),
            "account:work@1700000000" to base.copy(account = "work@1700000000"),
            "design:$DESIGN:epic:E1" to base.copy(design = DESIGN, designEpic = "E1"),
            "design:$DESIGN:contract:C1" to base.copy(design = DESIGN, designContract = "C1"),
            "design:$DESIGN:question:Q3" to base.copy(design = DESIGN, designQuestion = "Q3"),
            "design:$DESIGN:step:S2" to base.copy(design = DESIGN, designStep = "S2"),
        )

        for ((key, expected) in cases) {
            assertEquals(key, expected, noticeRowOf(alert("alert-1", key), read = false))
        }
    }

    @Test
    fun aSecondShowOnceOfOneIdPostsNothing() {
        val book = book()
        var posts = 0

        assertTrue(book.showOnce("alert-1") {
            posts++
            true
        })
        assertFalse(book.showOnce("alert-1") {
            posts++
            true
        })

        assertEquals(1, posts)
    }

    @Test
    fun aPostThatReportsNothingPostedIsTriedAgain() {
        val book = book()

        assertFalse(book.showOnce("alert-1") { false })
        assertTrue(book.showOnce("alert-1") { true })
    }

    @Test
    fun aSeenAckMarksItsRowReadAndQueuesOneAck() {
        val book = book()
        book.taken(alert("alert-1"), seq = 7L)
        assertFalse(book.rows.value.single().read)

        book.ack("alert-1", AlertAckState.SEEN)

        assertTrue(book.rows.value.single().read)
        assertEquals(listOf(AlertAck("alert-1", AlertAckState.SEEN, NOW)), book.pendingAcks())
    }

    @Test
    fun aRepeatedDeliveredAckIsQueuedOnce() {
        val book = book()
        book.taken(alert("alert-1"), seq = 7L)

        book.ack("alert-1", AlertAckState.DELIVERED)
        clock = NOW + 5L
        book.ack("alert-1", AlertAckState.DELIVERED)

        assertEquals(listOf(AlertAck("alert-1", AlertAckState.DELIVERED, NOW)), book.pendingAcks())
    }

    @Test
    fun listedMarksReadEachUnreadRowTheListDoesNotHold() {
        val book = book()
        book.taken(alert("alert-1"), seq = 1L)
        book.taken(alert("alert-2"), seq = 2L)

        book.listed(listOf(alert("alert-1")))

        assertEquals(mapOf("alert-1" to false, "alert-2" to true), book.rows.value.associate { it.id to it.read })
        assertEquals(listOf("alert-1"), book.unseen())
    }

    @Test
    fun aFailedSendKeepsItsAcksForTheNextSend() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            val client = OrreryClient(server.baseUrl)
            val book = book()
            book.taken(alert("alert-1"), seq = 3L)
            book.ack("alert-1", AlertAckState.DELIVERED)
            inbox.replyAcks { Reply.Failure(Code.UNAVAILABLE, "synthetic failure", 0L) }

            assertFalse(sendPendingAcks(client, through = 3L, book = book))
            assertEquals(listOf(AlertAck("alert-1", AlertAckState.DELIVERED, NOW)), book.pendingAcks())
            assertEquals(1, inbox.acked.size)

            inbox.replyAcks { Reply.Message(InboxAckResponse.getDefaultInstance(), 0L) }

            assertTrue(sendPendingAcks(client, through = 3L, book = book))
            assertEquals(emptyList<AlertAck>(), book.pendingAcks())
            assertEquals(2, inbox.acked.size)
            assertEquals(listOf("alert-1"), inbox.acked.last().alertsList.map { it.alertId })
            assertEquals(
                listOf(AlertAckStateProto.ALERT_ACK_STATE_DELIVERED),
                inbox.acked.last().alertsList.map { it.state },
            )
        }
    }

    @Test
    fun withNoAckPendingNoCallIsMade() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)

            assertTrue(sendPendingAcks(OrreryClient(server.baseUrl), through = 0L, book = book()))

            assertTrue(inbox.acked.isEmpty())
        }
    }

    @Test
    fun aWriteByOneBookShowsInTheRowsOfAnother() {
        val first = book()
        val second = book()

        first.taken(alert("alert-1"), seq = 1L)
        assertEquals(listOf("alert-1"), second.ids())

        second.ack("alert-1", AlertAckState.SEEN)
        assertTrue(first.rows.value.single().read)
    }

    @Test
    fun anAlertMoreThanFourteenDaysOldIsDroppedOnTheNextWrite() {
        val book = book()
        book.taken(alert("edge", time = NOW - 14 * DAY), seq = 1L)
        book.taken(alert("recent", time = NOW - DAY), seq = 2L)
        assertEquals(listOf("recent", "edge"), book.ids())

        clock = NOW + 1L
        book.taken(alert("later", time = NOW + 1L), seq = 3L)

        assertEquals(listOf("later", "recent"), book.ids())
    }
}
