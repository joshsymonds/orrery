package io.github.joshsymonds.orrery.ui

import android.content.Context
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.AlertShade
import io.github.joshsymonds.orrery.api.DeviceIdentity
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.InboxAlert
import io.github.joshsymonds.orrery.api.LiveStreams
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.NoticeRow
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.Alert
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertAckState as AlertAckStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import java.time.LocalDateTime
import java.time.ZoneOffset
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class NoticesScreenTest {
    private companion object {
        val NOW: Long = LocalDateTime.of(2026, 11, 20, 14, 0).toEpochSecond(ZoneOffset.UTC)
        const val HOST = "example-host"
        const val ALPHA = "/home/user/alpha"
        const val BETA = "/home/user/beta"
        const val PANE_ID = "%7"
        const val EPIC_ID = "example-repo/example-epic"
        const val SESSION_ID = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
        const val ALERT_KEY = "disk-full"
        const val ACCOUNT_KEY = "work-account@1700000000"
        const val ACCOUNT_TITLE = "Work account"
        const val NOTICES_PREFIX = "/orrery.v1.Notices/"
        const val INBOX_LIST = "/orrery.v1.Inbox/List"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val DESIGNS_LIST = "/orrery.v1.Designs/List"
        const val DESIGN_ID = "example-repo/tide-alerts"
        const val UNREAD_WORDS = "unread"
        const val SIXTY_SECONDS = 60_000L
        const val ALERT_PREFERENCES = "orrery-alerts"
        const val NO_NOTICES = "No notices."
        const val NOTHING_COLLECTS = "Questions, endings and failures from sessions and epics you are not looking at collect here."
        const val FAILED = "The notices could not be read."
    }

    /** An alert that posts nothing, so every alert stays as the server or the take made it. */
    private object UnpostedShade : AlertShade {
        override fun show(alert: InboxAlert): Boolean = false

        override fun cancel(id: String) = Unit
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val opened = mutableListOf<NoticeRow>()
    private val landed = mutableListOf<DesignLanding>()
    private var backed = 0

    /** An alert of the client inbox, keyed [key] as the server keys it, and read when it is seen at [NOW] when [read] says. */
    private fun alert(
        id: String,
        key: String,
        state: String,
        title: String,
        time: Long,
        read: Boolean,
        block: String = "",
        body: String = "",
    ): Alert = Alert.newBuilder()
        .setId(id)
        .setKey(key)
        .setState(state)
        .setTitle(title)
        .setBody(body)
        .setBlock(block)
        .setMessage(0L)
        .setTime(time)
        .setQuiet(false)
        .setSeen(if (read) NOW else 0L)
        .build()

    /** The alerts the inbox lists: a waiting pane and an alert today, an epic yesterday, read when [allRead] says. */
    private fun listedHistory(allRead: Boolean = false): List<Alert> = listOf(
        alert("pane-alpha", "pane:$HOST:$PANE_ID", "waiting", "$ALPHA · $PANE_ID", NOW - 600, read = allRead, block = "question"),
        alert("alert-disk", "alert:$ALERT_KEY", "firing", "Disk nearly full", NOW - 1200, read = true),
        alert(
            "epic-example",
            "epic:$EPIC_ID",
            "waiting",
            "example-repo · example-epic",
            NOW - 86_400 - 60,
            read = allRead,
            block = "question",
        ),
    )

    /** The alert the inbox takes: a session done on Monday 16 November, seen. */
    private fun takenHistory(): List<Alert> = listOf(
        alert(
            "session-beta",
            "session:$SESSION_ID",
            "done",
            "$BETA · $SESSION_ID",
            LocalDateTime.of(2026, 11, 16, 14, 31).toEpochSecond(ZoneOffset.UTC),
            read = true,
        ),
    )

    private fun panesBody(): PanesListResponse = PanesListResponse.newBuilder()
        .addPanes(
            PaneProto.newBuilder()
                .setId(PANE_ID)
                .setHost(HOST)
                .setCwd(ALPHA)
                .setState("waiting")
                .setChanged(NOW - 600),
        )
        .build()

    private fun headlessBody(): ListHeadlessResponse = ListHeadlessResponse.newBuilder()
        .addSessions(
            HeadlessSession.newBuilder()
                .setId(SESSION_ID)
                .setDir(BETA)
                .setLabel("beta-agent")
                .setState("done")
                .setChanged(LocalDateTime.of(2026, 11, 16, 14, 31).toEpochSecond(ZoneOffset.UTC)),
        )
        .build()

    private fun epicsBody(): EpicsListResponse = EpicsListResponse.newBuilder()
        .addEpics(
            Epic.newBuilder()
                .setId(EPIC_ID)
                .setRepository("example-repo")
                .setSlug("example-epic")
                .setOutcome("released")
                .setChanged(NOW - 86_400)
                .setLive(false),
        )
        .build()

    /**
     * Serves the tree the rows lead from, and the alerts the inbox lists and takes: [listed] by Inbox.List, then each of
     * [taken] at its seq by Inbox.Take. Procedures not served answer not found, which the tree reads as none.
     */
    private fun serve(
        server: FakeOrreryServer,
        listed: List<Alert> = listedHistory(),
        taken: List<Alert> = takenHistory(),
    ): FakeInbox {
        server.respond(PANES_LIST, panesBody())
        server.respond(LIST_HEADLESS, headlessBody())
        server.respond(EPICS_LIST, epicsBody())
        val inbox = FakeInbox(server)
        inbox.listAlerts(*listed.toTypedArray())
        taken.forEachIndexed { index, alert -> inbox.pushAlert(index + 1L, alert) }
        return inbox
    }

    /**
     * Shows the Notices screen with its live streams run while the lifecycle of [owner] (the composition's, by default) is
     * started, as the activity runs them. The rows are the alert book the streams keep, timed against [NOW].
     */
    private fun setScreen(server: FakeOrreryServer, owner: LifecycleOwner? = null) {
        val context: Context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences(ALERT_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        // Made once, outside the composition, so a recomposition does not hand the screen a client it has not read with.
        val identity = DeviceIdentity(context)
        val client = OrreryClient(server.baseUrl, device = identity)
        val streams = LiveStreams(client, identity, AlertBook(context) { NOW }, UnpostedShade)
        composeRule.setContent {
            val lifecycleOwner = owner ?: LocalLifecycleOwner.current
            CompositionLocalProvider(LocalLifecycleOwner provides lifecycleOwner, LocalLiveStreams provides streams) {
                LaunchedEffect(streams, lifecycleOwner) {
                    lifecycleOwner.lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) { streams.run() }
                }
                NoticesScreen(
                    client = client,
                    onBack = { backed++ },
                    onOpen = { opened.add(it) },
                    onOpenDesign = { landed.add(it) },
                    now = { NOW },
                    zone = ZoneOffset.UTC,
                )
            }
        }
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun requestsTo(server: FakeOrreryServer, path: String) = server.requests.filter { it.rawPath == path }

    /** The ids of the alerts the server has been acked seen, in the order the acks came. */
    private fun FakeInbox.seenIds(): List<String> = acked
        .flatMap { it.alertsList }
        .filter { it.state == AlertAckStateProto.ALERT_ACK_STATE_SEEN }
        .map { it.alertId }

    private fun topOf(text: String): Float = composeRule.onNodeWithText(text).fetchSemanticsNode().boundsInRoot.top

    private fun awaitText(text: String) {
        composeRule.awaitUntil("$text is shown") { countNodes(hasText(text)) > 0 }
    }

    /** Lets the main thread and every request it started finish, so an ack the screen sent is on the server. */
    private fun settle() {
        Quiescence.awaitUntil("the screen's work settles", step = { composeRule.waitForIdle() }) {
            Quiescence.inFlight() == null
        }
    }

    // Round 8 (audit 1 N4, components.css .ncentre .day): the day heads are in the label face, upper case, where they were
    // small bold in sentence case; and each row's words are one line after its directory (N1).
    @Test
    fun theHistoryIsGroupedByDayNewestFirstWithItsDayHeads() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            assertTrue(topOf("TODAY") < topOf("alpha waiting on you"))
            assertTrue(topOf("alpha waiting on you") < topOf("Disk nearly full"))
            assertTrue(topOf("Disk nearly full") < topOf("YESTERDAY"))
            assertTrue(topOf("YESTERDAY") < topOf("example-epic asks you a question"))
            assertTrue(topOf("example-epic asks you a question") < topOf("MONDAY 16 NOVEMBER"))
            assertTrue(topOf("MONDAY 16 NOVEMBER") < topOf("beta done"))
        }
    }

    @Test
    fun aKeyListedTwiceShowsBothRows() {
        // The inbox keeps a row per alert: a pane that asks again after its first alert was read lists twice.
        val twice = listOf(
            alert("pane-waiting", "pane:$HOST:$PANE_ID", "waiting", "$ALPHA · $PANE_ID", NOW - 600, read = false),
            alert("pane-done", "pane:$HOST:$PANE_ID", "done", "$ALPHA · $PANE_ID", NOW - 1200, read = true),
        )
        FakeOrreryServer().use { server ->
            serve(server, listed = twice, taken = emptyList())
            setScreen(server)
            awaitText("alpha waiting on you")

            assertEquals(1, countNodes(hasText("alpha waiting on you")))
            assertEquals(1, countNodes(hasText("alpha done")))
        }
    }

    @Test
    fun aRowIsLedAndWordedAsTheWebWordsItAndShowsItsClock() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            // Round 8 (audit 1 N1): what a row says is one bold line after its directory, so an epic leads with its mark, which
            // its inbox card draws, then says its slug and its block's words on that line.
            composeRule.onNodeWithTag("epicmark:$EPIC_ID", useUnmergedTree = true).assertExists()
            assertEquals(1, countNodes(hasText("example-epic asks you a question")))
            // A pane leads with its state's glyph, then names its directory's last element and says its state's words.
            assertEquals(1, countNodes(hasText("alpha waiting on you")))
            assertEquals(1, countNodes(hasText("13:50")))
            assertEquals(1, countNodes(hasText("13:40")))
            assertEquals(1, countNodes(hasText("13:59")))
            assertEquals(1, countNodes(hasText("14:31")))
        }
    }

    @Test
    fun aSessionIsNamedByItsDirectoryAndNeverShowsItsId() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            assertEquals(1, countNodes(hasText("beta done")))
            assertEquals(0, countNodes(hasText(SESSION_ID, substring = true)))
        }
    }

    @Test
    fun unreadRowsAreMarkedAndReadRowsAreNot() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            // The pane and the epic are unread; the alert and the session are read.
            assertEquals(2, countNodes(hasContentDescription(UNREAD_WORDS)))
        }
    }

    @Test
    fun aTapAcksTheRowSeenAndOpensIt() {
        FakeOrreryServer().use { server ->
            val inbox = serve(server)
            setScreen(server)
            awaitText("alpha waiting on you")

            composeRule.onNodeWithText("alpha waiting on you").performClick()
            composeRule.awaitUntil("the pane's alert is acked seen") { inbox.seenIds().contains("pane-alpha") }
            settle()

            assertEquals(listOf("pane-alpha"), inbox.seenIds())
            assertEquals(listOf(PANE_ID), opened.map { it.pane })
        }
    }

    // Round 8 (audit 1 N5): a design's notice is led and worded as the page's other notices, naming the directory of the
    // conversation that works the design; a tap acks it seen and lands where the notice is about, here the question in that
    // conversation.
    @Test
    fun aDesignsQuestionReadsItsTitleAndATapAcksItSeenAndLandsAtTheQuestion() {
        FakeOrreryServer().use { server ->
            val question = alert(
                "design-question",
                "design:$DESIGN_ID:question:Q1",
                "waiting",
                "tide-alerts · Q1",
                NOW - 60,
                read = false,
            )
            val inbox = serve(server, listed = listOf(question), taken = emptyList())
            server.respond(
                DESIGNS_LIST,
                DesignsListResponse.newBuilder()
                    .addDesigns(Design.newBuilder().setId(DESIGN_ID).setTitle("tide-alerts").setConversation(SESSION_ID))
                    .build(),
            )
            setScreen(server)
            awaitText("beta tide-alerts · Q1")

            composeRule.onNodeWithText("beta tide-alerts · Q1").performClick()
            composeRule.awaitUntil("the design's question is acked seen") { inbox.seenIds().contains("design-question") }
            settle()

            assertEquals(listOf("design-question"), inbox.seenIds())
            assertEquals(0, opened.size)
            val landing = landed.single() as DesignLanding.Conversation
            assertEquals(SESSION_ID, landing.pane.id)
            assertEquals(AskedQuestion(DESIGN_ID, "Q1"), landing.asked)
        }
    }

    @Test
    fun aTapOnAnAlertRowAcksItSeenAndOpensNothing() {
        FakeOrreryServer().use { server ->
            val inbox = serve(server)
            setScreen(server)
            awaitText("Disk nearly full")

            composeRule.onNodeWithText("Disk nearly full").performClick()
            composeRule.awaitUntil("the alert is acked seen") { inbox.seenIds().contains("alert-disk") }
            settle()

            assertEquals(listOf("alert-disk"), inbox.seenIds())
            assertEquals(0, opened.size)
        }
    }

    @Test
    fun `an account question notice draws as a limit notice with no control`() {
        val question = listOf(
            alert(
                "account-work",
                "account:$ACCOUNT_KEY",
                "waiting",
                ACCOUNT_TITLE,
                NOW - 600,
                read = false,
                block = "question",
            ),
        )
        FakeOrreryServer().use { server ->
            val inbox = serve(server, listed = question, taken = emptyList())
            setScreen(server)
            awaitText(ACCOUNT_TITLE)

            // It leads with the clock a limit leads with and says nothing more than its title: no state or question words.
            assertEquals(1, countNodes(hasTestTag("notice-icon:clock")))
            assertEquals(0, countNodes(hasText("waiting on you", substring = true)))
            assertEquals(0, countNodes(hasText("asks you a question", substring = true)))

            // Its one action is the tap a limit takes: the account's alert acked seen, and nothing opened to answer it from.
            composeRule.onNodeWithText(ACCOUNT_TITLE).performClick()
            composeRule.awaitUntil("the account's alert is acked seen") { inbox.seenIds().contains("account-work") }
            settle()

            assertEquals(listOf("account-work"), inbox.seenIds())
            assertEquals(0, opened.size)
        }
    }

    @Test
    fun markAllReadIsShownWhileARowIsUnreadAndAcksEachUnreadRowSeen() {
        FakeOrreryServer().use { server ->
            val inbox = serve(server)
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            composeRule.onNodeWithText("Mark all read").performClick()
            composeRule.awaitUntil("the unread rows are acked seen") {
                inbox.seenIds().toSet() == setOf("pane-alpha", "epic-example")
            }
            settle()

            assertEquals(setOf("pane-alpha", "epic-example"), inbox.seenIds().toSet())
        }
    }

    @Test
    fun markAllReadIsNotShownWhenEveryRowIsRead() {
        FakeOrreryServer().use { server ->
            serve(server, listed = listedHistory(allRead = true))
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            assertEquals(0, countNodes(hasText("Mark all read")))
        }
    }

    /**
     * The Notices screen reads its rows from the alert book and never on a timer: while its lifecycle is stopped, as a
     * minute and more pass, the inbox is not listed again and no Notices procedure is called.
     */
    @Test
    fun theListIsReadOnceAndNotAgainOnATimerWhileTheScreenIsStopped() {
        val owner = HandLifecycleOwner()
        owner.lifecycle.currentState = Lifecycle.State.STARTED
        FakeOrreryServer().use { server ->
            val inbox = serve(server)
            composeRule.mainClock.autoAdvance = false
            setScreen(server, owner = owner)
            composeRule.awaitUntil("the alerts are listed") { requestsTo(server, INBOX_LIST).size == 1 }
            settle()

            composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
            composeRule.mainClock.autoAdvance = true
            composeRule.awaitUntil("the foreground is reported out") { inbox.reported.any { !it.foreground } }
            settle()

            // Frames would step past the minute, so the clock moves by the exact span.
            composeRule.mainClock.autoAdvance = false
            composeRule.mainClock.advanceTimeBy(3 * SIXTY_SECONDS, ignoreFrameDuration = true)
            settle()
            assertEquals(1, requestsTo(server, INBOX_LIST).size)
            assertEquals(0, server.requests.count { it.rawPath.startsWith(NOTICES_PREFIX) })
        }
    }

    @Test
    fun aSeenAndAReadAllAckEachRowAndTheListIsNotReadAgain() {
        FakeOrreryServer().use { server ->
            val inbox = serve(server)
            setScreen(server)
            awaitText("alpha waiting on you")
            assertEquals(1, requestsTo(server, INBOX_LIST).size)

            composeRule.onNodeWithText("alpha waiting on you").performClick()
            composeRule.awaitUntil("the pane's alert is acked seen") { inbox.seenIds().contains("pane-alpha") }
            settle()

            composeRule.onNodeWithText("Mark all read").performClick()
            composeRule.awaitUntil("the epic's alert is acked seen") { inbox.seenIds().contains("epic-example") }
            settle()

            assertEquals(1, requestsTo(server, INBOX_LIST).size)
        }
    }

    /** A failed Inbox.List shows no failed line, and keeps the rows the take gave: the book always answers. */
    @Test
    fun aFailedInboxListShowsNoFailedLineAndKeepsTheRowsItTook() {
        FakeOrreryServer().use { server ->
            serve(server)
            server.fail(INBOX_LIST, Code.UNAVAILABLE, "synthetic outage")
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            assertEquals(0, countNodes(hasText(FAILED)))
            assertEquals(1, countNodes(hasText("beta done")))
        }
    }

    @Test
    fun anEmptyHistorySaysWhatCollectsThere() {
        FakeOrreryServer().use { server ->
            serve(server, listed = emptyList(), taken = emptyList())
            setScreen(server)
            awaitText(NO_NOTICES)

            assertEquals(1, countNodes(hasText(NOTHING_COLLECTS)))
        }
    }

    @Test
    fun backReturnsToTheScreenBehind() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            composeRule.onNode(hasContentDescription("Back")).performClick()

            assertEquals(1, backed)
        }
    }

    // Round 8 (audit 1 N4): Back is the raised icon button of the touch title row, named for the reader, not a text button.
    @Test
    fun backIsARaisedButtonNamedBack() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            assertEquals(0, countNodes(hasText("Back")))
            val back = composeRule.onNodeWithTag("notices-back").fetchSemanticsNode().config
            assertEquals(listOf("Back"), back[SemanticsProperties.ContentDescription])
            assertEquals(Role.Button, back[SemanticsProperties.Role])
        }
    }

    // Round 8 (audit 1 N1): each row's rail is in its notice's tone: a pane waiting on him and an epic's question are
    // attention, an alert is bad, and a session that is done is untoned.
    @Test
    fun eachRowsRailIsInItsNoticesTone() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            val tones = composeRule.onAllNodesWithTag("notice-row").fetchSemanticsNodes().map { it.config[NoticeToneKey] }
            assertEquals(listOf(NoticeTone.ATTENTION, NoticeTone.BAD, NoticeTone.ATTENTION, NoticeTone.NONE), tones)
        }
    }

    // Round 8 (audit 1 N2): the line under a row's words is the first line of the notice's body.
    @Test
    fun aRowsSecondLineIsTheFirstLineOfItsBody() {
        val withBody = listOf(
            alert(
                "pane-alpha",
                "pane:$HOST:$PANE_ID",
                "waiting",
                "$ALPHA · $PANE_ID",
                NOW - 600,
                read = false,
                body = "Which fix should I make?\nThe rest of the question.",
            ),
        )
        FakeOrreryServer().use { server ->
            serve(server, listed = withBody, taken = emptyList())
            setScreen(server)
            awaitText("alpha waiting on you")

            composeRule.onNodeWithTag("notice-body", useUnmergedTree = true).assertTextEquals("Which fix should I make?")
        }
    }
}
