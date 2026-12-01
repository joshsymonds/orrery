package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.CompositionLocalProvider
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
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.NoticeRow
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListedNotice
import io.github.joshsymonds.orrery.gen.orrery.v1.NoticeBlock
import io.github.joshsymonds.orrery.gen.orrery.v1.NoticeKey
import io.github.joshsymonds.orrery.gen.orrery.v1.NoticesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.NoticesReadAllResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.NoticesSeenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.NoticesSeenResponse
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
        const val ALPHA = "/home/user/alpha"
        const val BETA = "/home/user/beta"
        const val PANE_ID = "%7"
        const val EPIC_ID = "example-repo/example-epic"
        const val SESSION_ID = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
        const val ALERT_KEY = "disk-full"
        const val ACCOUNT_KEY = "work-account@1700000000"
        const val ACCOUNT_TITLE = "Work account"
        const val NOTICES_LIST = "/orrery.v1.Notices/List"
        const val NOTICES_SEEN = "/orrery.v1.Notices/Seen"
        const val NOTICES_READ_ALL = "/orrery.v1.Notices/ReadAll"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val DESIGNS_LIST = "/orrery.v1.Designs/List"
        const val DESIGN_ID = "example-repo/tide-alerts"
        const val UNREAD_WORDS = "unread"
        const val SIXTY_SECONDS = 60_000L
        const val NO_NOTICES = "No notices."
        const val NOTHING_COLLECTS = "Questions, endings and failures from sessions and epics you are not looking at collect here."
        const val FAILED = "The notices could not be read."
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val opened = mutableListOf<NoticeRow>()
    private val landed = mutableListOf<DesignLanding>()
    private var backed = 0

    private fun notice(
        keyOf: (NoticeKey.Builder) -> Unit,
        state: String,
        title: String,
        time: Long,
        read: Boolean,
        blockKind: String = "",
    ): ListedNotice {
        val key = NoticeKey.newBuilder().also(keyOf).build()
        return ListedNotice.newBuilder()
            .setKey(key)
            .setState(state)
            .setTitle(title)
            .setBody("")
            .setBlock(NoticeBlock.newBuilder().setKind(blockKind))
            .setTime(time)
            .setRead(read)
            .build()
    }

    /** The history: a waiting pane and an alert today, an epic yesterday, a session on Monday 16 November. */
    private fun noticesBody(allRead: Boolean = false): NoticesListResponse = NoticesListResponse.newBuilder()
        .addNotices(
            notice({ it.setPane(PANE_ID) }, "waiting", "$ALPHA · $PANE_ID", NOW - 600, allRead, blockKind = "question"),
        )
        .addNotices(notice({ it.setAlert(ALERT_KEY) }, "firing", "Disk nearly full", NOW - 1200, read = true))
        .addNotices(
            notice({ it.setEpic(EPIC_ID) }, "waiting", "example-repo · example-epic", NOW - 86_400 - 60, allRead, "question"),
        )
        .addNotices(
            notice(
                { it.setSession(SESSION_ID) },
                "done",
                "$BETA · $SESSION_ID",
                LocalDateTime.of(2026, 11, 16, 14, 31).toEpochSecond(ZoneOffset.UTC),
                read = true,
            ),
        )
        .build()

    private fun panesBody(): PanesListResponse = PanesListResponse.newBuilder()
        .addPanes(
            PaneProto.newBuilder()
                .setId(PANE_ID)
                .setHost("example-host")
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

    /** Serves the history and the tree it leads from. Procedures not served answer not found, which the tree reads as none. */
    private fun serve(server: FakeOrreryServer, notices: NoticesListResponse = noticesBody()) {
        server.respond(NOTICES_LIST, notices)
        server.respond(NOTICES_SEEN, NoticesSeenResponse.getDefaultInstance())
        server.respond(NOTICES_READ_ALL, NoticesReadAllResponse.getDefaultInstance())
        server.respond(PANES_LIST, panesBody())
        server.respond(LIST_HEADLESS, headlessBody())
        server.respond(EPICS_LIST, epicsBody())
    }

    private fun setScreen(server: FakeOrreryServer, owner: LifecycleOwner? = null) {
        // Made once, outside the composition, so a recomposition does not hand the screen a client it has not read with.
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            CompositionLocalProvider(LocalLifecycleOwner provides (owner ?: LocalLifecycleOwner.current)) {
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

    private fun topOf(text: String): Float = composeRule.onNodeWithText(text).fetchSemanticsNode().boundsInRoot.top

    private fun awaitText(text: String) {
        composeRule.awaitUntil("$text is shown") { countNodes(hasText(text)) > 0 }
    }

    /** Lets the main thread and every request it started finish, so a Seen or ReadAll the screen sent is on the server. */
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
        // The history keeps a row per delivery: a pane that asks again after its first notice was read lists twice.
        val twice = NoticesListResponse.newBuilder()
            .addNotices(notice({ it.setPane(PANE_ID) }, "waiting", "$ALPHA · $PANE_ID", NOW - 600, read = false))
            .addNotices(notice({ it.setPane(PANE_ID) }, "done", "$ALPHA · $PANE_ID", NOW - 1200, read = true))
            .build()
        FakeOrreryServer().use { server ->
            serve(server, twice)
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
    fun aTapSendsSeenForTheRowAndOpensIt() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("alpha waiting on you")

            composeRule.onNodeWithText("alpha waiting on you").performClick()
            composeRule.awaitUntil("the pane is marked seen") { requestsTo(server, NOTICES_SEEN).isNotEmpty() }
            settle()

            assertEquals(PANE_ID, NoticesSeenRequest.parseFrom(requestsTo(server, NOTICES_SEEN).single().body).key.pane)
            assertEquals(listOf(PANE_ID), opened.map { it.pane })
        }
    }

    // Round 8 (audit 1 N5): a design's notice is led and worded as the page's other notices, naming the directory of the
    // conversation that works the design; a tap sends Seen under the design's key and lands where the notice is about,
    // here the question in that conversation.
    @Test
    fun aDesignsQuestionReadsItsTitleAndATapSendsSeenUnderItsKeyAndLandsAtTheQuestion() {
        FakeOrreryServer().use { server ->
            val question = notice({ it.setDesign(DESIGN_ID).setDesignQuestion("Q1") }, "waiting", "tide-alerts · Q1", NOW - 60, read = false)
            serve(server, NoticesListResponse.newBuilder().addNotices(question).build())
            server.respond(
                DESIGNS_LIST,
                DesignsListResponse.newBuilder()
                    .addDesigns(Design.newBuilder().setId(DESIGN_ID).setTitle("tide-alerts").setConversation(SESSION_ID))
                    .build(),
            )
            setScreen(server)
            awaitText("beta tide-alerts · Q1")

            composeRule.onNodeWithText("beta tide-alerts · Q1").performClick()
            composeRule.awaitUntil("the design's question is marked seen") { requestsTo(server, NOTICES_SEEN).isNotEmpty() }
            settle()

            val key = NoticesSeenRequest.parseFrom(requestsTo(server, NOTICES_SEEN).single().body).key
            assertEquals(DESIGN_ID to "Q1", key.design to key.designQuestion)
            assertEquals(listOf("", "", "", ""), listOf(key.pane, key.session, key.epic, key.alert))
            assertEquals(0, opened.size)
            val landing = landed.single() as DesignLanding.Conversation
            assertEquals(SESSION_ID, landing.pane.id)
            assertEquals(AskedQuestion(DESIGN_ID, "Q1"), landing.asked)
        }
    }

    @Test
    fun aTapOnAnAlertRowSendsSeenAndOpensNothing() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("Disk nearly full")

            composeRule.onNodeWithText("Disk nearly full").performClick()
            composeRule.awaitUntil("the alert is marked seen") { requestsTo(server, NOTICES_SEEN).isNotEmpty() }
            settle()

            assertEquals(ALERT_KEY, NoticesSeenRequest.parseFrom(requestsTo(server, NOTICES_SEEN).single().body).key.alert)
            assertEquals(0, opened.size)
        }
    }

    @Test
    fun `an account question notice draws as a limit notice with no control`() {
        val question = NoticesListResponse.newBuilder()
            .addNotices(
                notice({ it.setAccount(ACCOUNT_KEY) }, "waiting", ACCOUNT_TITLE, NOW - 600, read = false, blockKind = "question"),
            )
            .build()
        FakeOrreryServer().use { server ->
            serve(server, question)
            setScreen(server)
            awaitText(ACCOUNT_TITLE)

            // It leads with the clock a limit leads with and says nothing more than its title: no state or question words.
            assertEquals(1, countNodes(hasTestTag("notice-icon:clock")))
            assertEquals(0, countNodes(hasText("waiting on you", substring = true)))
            assertEquals(0, countNodes(hasText("asks you a question", substring = true)))

            // Its one action is the tap a limit takes: Seen for the account, and nothing opened to answer it from.
            composeRule.onNodeWithText(ACCOUNT_TITLE).performClick()
            composeRule.awaitUntil("the account is marked seen") { requestsTo(server, NOTICES_SEEN).isNotEmpty() }
            settle()

            assertEquals(ACCOUNT_KEY, NoticesSeenRequest.parseFrom(requestsTo(server, NOTICES_SEEN).single().body).key.account)
            assertEquals(0, opened.size)
        }
    }

    @Test
    fun markAllReadIsShownWhileARowIsUnreadAndSendsReadAll() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            composeRule.onNodeWithText("Mark all read").performClick()
            composeRule.awaitUntil("ReadAll is sent") { requestsTo(server, NOTICES_READ_ALL).isNotEmpty() }
            settle()

            assertEquals(1, requestsTo(server, NOTICES_READ_ALL).size)
        }
    }

    @Test
    fun markAllReadIsNotShownWhenEveryRowIsRead() {
        FakeOrreryServer().use { server ->
            serve(server, noticesBody(allRead = true))
            setScreen(server)
            awaitText("MONDAY 16 NOVEMBER")

            assertEquals(0, countNodes(hasText("Mark all read")))
        }
    }

    @Test
    fun theListIsReadOnStartAndEverySixtySecondsOnlyWhileStarted() {
        val owner = HandLifecycleOwner()
        owner.lifecycle.currentState = Lifecycle.State.STARTED
        FakeOrreryServer().use { server ->
            serve(server)
            composeRule.mainClock.autoAdvance = false
            setScreen(server, owner = owner)
            // The clock stands still, so no frame draws the rows: the read is awaited on the server, then settled.
            composeRule.awaitUntil("the list is read") { requestsTo(server, NOTICES_LIST).size == 1 }
            settle()
            assertEquals(1, requestsTo(server, NOTICES_LIST).size)

            // Frames would step past the minute, so the clock moves by the exact span.
            composeRule.mainClock.advanceTimeBy(SIXTY_SECONDS - 1, ignoreFrameDuration = true)
            settle()
            assertEquals(1, requestsTo(server, NOTICES_LIST).size)
            composeRule.mainClock.advanceTimeBy(1, ignoreFrameDuration = true)
            composeRule.awaitUntil("the list is read again") { requestsTo(server, NOTICES_LIST).size == 2 }
            settle()

            composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
            composeRule.mainClock.advanceTimeBy(SIXTY_SECONDS * 3, ignoreFrameDuration = true)
            settle()
            assertEquals(2, requestsTo(server, NOTICES_LIST).size)
        }
    }

    @Test
    fun aSeenAndAReadAllReadTheListAgain() {
        FakeOrreryServer().use { server ->
            serve(server)
            setScreen(server)
            awaitText("alpha waiting on you")
            assertEquals(1, requestsTo(server, NOTICES_LIST).size)

            composeRule.onNodeWithText("alpha waiting on you").performClick()
            composeRule.awaitUntil("the list is read after Seen") { requestsTo(server, NOTICES_LIST).size == 2 }
            settle()

            composeRule.onNodeWithText("Mark all read").performClick()
            composeRule.awaitUntil("the list is read after ReadAll") { requestsTo(server, NOTICES_LIST).size == 3 }
            settle()
        }
    }

    @Test
    fun aFailedReadSaysTheNoticesCouldNotBeRead() {
        FakeOrreryServer().use { server ->
            server.fail(NOTICES_LIST, Code.UNAVAILABLE, "synthetic outage")
            setScreen(server)
            awaitText(FAILED)

            assertEquals(0, countNodes(hasText(NO_NOTICES)))
        }
    }

    @Test
    fun anEmptyHistorySaysWhatCollectsThere() {
        FakeOrreryServer().use { server ->
            serve(server, NoticesListResponse.getDefaultInstance())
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
        val withBody = NoticesListResponse.newBuilder()
            .addNotices(
                notice({ it.setPane(PANE_ID) }, "waiting", "$ALPHA · $PANE_ID", NOW - 600, read = false)
                    .toBuilder()
                    .setBody("Which fix should I make?\nThe rest of the question.")
                    .build(),
            )
            .build()
        FakeOrreryServer().use { server ->
            serve(server, withBody)
            setScreen(server)
            awaitText("alpha waiting on you")

            composeRule.onNodeWithTag("notice-body", useUnmergedTree = true).assertTextEquals("Which fix should I make?")
        }
    }
}
