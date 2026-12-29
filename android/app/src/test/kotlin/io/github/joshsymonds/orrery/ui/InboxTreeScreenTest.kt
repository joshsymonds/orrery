package io.github.joshsymonds.orrery.ui

import androidx.activity.OnBackPressedDispatcherOwner
import androidx.activity.compose.LocalOnBackPressedDispatcherOwner
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.SchedulerHostStatus
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Session as SessionProto
import io.github.joshsymonds.orrery.mainThreadComposeRule
import java.io.File
import java.util.concurrent.CountDownLatch
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class InboxTreeScreenTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val ALPHA = "/home/user/alpha"
        const val BETA = "/home/user/beta"
        const val HOST = "example-host"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
        const val ALPHA_SESSION = "00000000000000000000000000000001"
        const val BETA_SESSION = "00000000000000000000000000000002"
        const val IDLE_SESSION = "00000000000000000000000000000003"
        const val ENDED_SESSION = "00000000000000000000000000000004"
        const val ALPHA_KEY = "$HOST|$ALPHA"
        const val EMPTY_HINT = "Start a session in a directory and it shows here, grouped by that directory."
        const val SEARCH_LABEL = "Search conversations"
        const val SEARCH_LOOKS_AT = "Search looks at titles, directories, hosts, and states."
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private var openedPane: Pane? = null
    private var backOwner: OnBackPressedDispatcherOwner? = null

    private fun projectTag(dir: String): String = "project:$HOST|$dir"

    private fun convoTag(paneId: String): String = "convo:pane:$HOST:$paneId"

    private fun sessionTag(sessionId: String): String = "convo:session:$sessionId"

    private fun pane(
        id: String,
        cwd: String,
        state: String,
        changed: Long,
        seen: Long,
        newestReply: Long,
        orreryId: String = "",
        question: String = "",
    ): PaneProto = PaneProto.newBuilder()
        .setId(id)
        .setHost(HOST)
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd(cwd)
        .setCommand("claude")
        .setClaudeSession("synthetic-claude")
        .setState(state)
        .setSummary("Synthetic summary.")
        .setLabel("label-$id")
        .setChanged(changed)
        .setSeen(seen)
        .setQuestion(question)
        .setQuestionHash("")
        .setNewestReply(newestReply)
        .setOrreryId(orreryId)
        .build()

    private fun panesOf(vararg panes: PaneProto): PanesListResponse =
        PanesListResponse.newBuilder().addAllPanes(panes.toList()).build()

    private fun headless(
        id: String,
        dir: String,
        state: String,
        changed: Long,
        seen: Long,
        ended: Boolean = false,
    ): HeadlessSession =
        HeadlessSession.newBuilder()
            .setId(id)
            .setDir(dir)
            .setLabel("synthetic-$state")
            .setState(state)
            .setChanged(changed)
            .setSeen(seen)
            .setSummary("Synthetic $state session.")
            .setNewestReply(changed)
            .setEnded(ended)
            .build()

    /** The host the panes come from is the serving host, unless a test says otherwise. */
    private fun serveDefaults(server: FakeOrreryServer) {
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
    }

    /** Whether the screen is in the composition: a test takes it out and puts it back to leave the screen and return. */
    private var screenShown by mutableStateOf(true)

    private fun setScreen(
        server: FakeOrreryServer,
        state: PaneListState = PaneListState(),
        cache: File? = null,
    ) {
        // Made once, outside the composition, so a recomposition does not hand the screen a client it has not read with.
        val client = OrreryClient(server.baseUrl, cacheDir = cache)
        composeRule.setContent {
            backOwner = LocalOnBackPressedDispatcherOwner.current
            if (screenShown) {
                PaneListScreen(
                    client = client,
                    onOpenPane = { openedPane = it },
                    onStartedSession = {},
                    onOpenSettings = {},
                    now = { NOW },
                    state = state,
                )
            }
        }
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun awaitNode(matcher: SemanticsMatcher) {
        composeRule.awaitUntil { countNodes(matcher) > 0 }
    }

    private fun awaitText(text: String) {
        awaitNode(hasText(text))
    }

    private fun requestsTo(server: FakeOrreryServer, path: String): Int = server.requests.count { it.rawPath == path }

    /**
     * Two projects. In alpha, %1 waits on a question and is unseen. In beta, %2 and %3 are read and
     * do not wait.
     */
    private fun servePanes(server: FakeOrreryServer) {
        serveDefaults(server)
        server.respond(
            PANES_LIST,
            panesOf(
                pane("%1", ALPHA, "waiting", NOW - 60, NOW - 120, NOW - 60, ALPHA_SESSION, "Ship the build?"),
                pane("%2", BETA, "working", NOW - 90, NOW - 90, NOW - 90, BETA_SESSION),
                pane("%3", BETA, "idle", NOW - 7_200, NOW - 7_200, NOW - 7_200, IDLE_SESSION),
            ),
        )
    }

    @Test
    fun roleRowsUseServerIdentityAcrossCheckoutsAndReopenWithCurrentState() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            fun terminal(id: String, repo: String) = pane(id, "/remote/$repo", "idle", NOW, NOW, NOW)
                .toBuilder().setRepositoryId(repo).build()
            server.respond(PANES_LIST, panesOf(terminal("%1", "left"), terminal("%2", "right")))
            fun list(status: String) {
                fun row(id: String, dir: String, repo: String, role: String, detail: String) =
                    headless(id, dir, "idle", NOW, NOW).toBuilder()
                        .setHost(HOST).setRepositoryId(repo).setServiceRole(role).setRoleStatus(detail)
                server.respond(LIST_HEADLESS, ListHeadlessResponse.newBuilder()
                    .addSessions(row(IDLE_SESSION, "/home/other/alpha", "right", "shipper", "Release queue idle"))
                    .addSessions(row("worktree", "$ALPHA.worktrees/demo", "third", "shipper", "Unconfigured"))
                    .addSessions(row(BETA_SESSION, "/clone/alpha", "left", "", "").setStarted(NOW))
                    .addSessions(row(ALPHA_SESSION, ALPHA, "left", "shipper", status))
                    .addSessions(row(ENDED_SESSION, "", "", "scheduler", "Fleet ready")
                        .addSchedulerHosts(SchedulerHostStatus.newBuilder().setName(HOST)
                            .setStatus(if (status == "Held") "Gaming" else "Available"))).build())
            }
            list("Held")
            setScreen(server)
            awaitNode(hasTestTag(sessionTag(ALPHA_SESSION)))
            fun top(id: String) = composeRule.onNodeWithTag(sessionTag(id)).fetchSemanticsNode().boundsInRoot.top
            check(top(ENDED_SESSION) < top(ALPHA_SESSION))
            check(top(ALPHA_SESSION) < top(BETA_SESSION))
            assertEquals(1, countNodes(hasText("Gaming")))
            assertEquals(3, countNodes(hasText("Shipper")))
            assertEquals(1, countNodes(hasText("Scheduler")))
            assertEquals(1, countNodes(hasText("Held")))
            assertEquals(1, countNodes(hasText("Unconfigured")))
            fun inProject(repo: String, node: SemanticsMatcher) {
                assertEquals(1, countNodes(node and hasAnyAncestor(hasTestTag("project:repo:$repo"))))
            }
            inProject("left", hasTestTag(sessionTag(BETA_SESSION)))
            inProject("left", hasTestTag(sessionTag(ALPHA_SESSION)))
            inProject("right", hasTestTag(sessionTag(IDLE_SESSION)))
            inProject("third", hasTestTag(sessionTag("worktree")))
            // Mixed checkout on the left, terminal only on the right.
            inProject("left", hasTestTag(convoTag("%1")))
            inProject("right", hasTestTag(convoTag("%2")))
            inProject("left", hasText("$ALPHA · $HOST"))
            inProject("right", hasText("/home/other/alpha · $HOST"))
            inProject("third", hasText("$ALPHA.worktrees/demo · $HOST"))
            composeRule.onNodeWithTag(sessionTag(ALPHA_SESSION)).performClick()
            assertEquals(ALPHA_SESSION, openedPane?.id)
            composeRule.runOnIdle { screenShown = false }
            list("Idle")
            composeRule.runOnIdle { screenShown = true }
            awaitText("Available")
            inProject("left", hasText("Idle"))
            inProject("right", hasText("Idle"))
            assertEquals(0, countNodes(hasText("Held")))
            composeRule.onNodeWithTag(sessionTag(IDLE_SESSION)).performClick()
            assertEquals(IDLE_SESSION, openedPane?.id)
        }
    }

    @Test
    fun projectsDrawAsCardsWithTheirConversations() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(
                PANES_LIST,
                panesOf(
                    pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30),
                    pane("%2", BETA, "idle", NOW - 7_200, NOW - 7_200, NOW - 7_200),
                ),
            )
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%1")))

            assertEquals(1, countNodes(hasTestTag(projectTag(ALPHA))))
            assertEquals(1, countNodes(hasTestTag(projectTag(BETA))))
            assertEquals(1, countNodes(hasText("~/alpha") and hasAnyAncestor(hasTestTag(projectTag(ALPHA)))))
            assertEquals(1, countNodes(hasTestTag(convoTag("%1")) and hasAnyAncestor(hasTestTag(projectTag(ALPHA)))))
            assertEquals(1, countNodes(hasTestTag(convoTag("%2")) and hasAnyAncestor(hasTestTag(projectTag(BETA)))))
            assertEquals(0, countNodes(hasTestTag(convoTag("%2")) and hasAnyAncestor(hasTestTag(projectTag(ALPHA)))))
        }
    }

    @Test
    fun aTapOnAConversationOpensItsPane() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, panesOf(pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30, ALPHA_SESSION)))
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%1")))
            composeRule.onNodeWithTag(convoTag("%1")).performClick()
            assertEquals("%1", openedPane?.id)
        }
    }

    @Test
    fun chipsCountWhatWaitsAndWhatIsNew() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)

            // Only %1 waits, and only %1 is unseen.
            awaitText("1 waits on you")
            awaitText("1 new")
        }
    }

    @Test
    fun waitingChipNarrowsTheTreeAndPressingItAgainReturnsIt() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%3")))

            composeRule.onNodeWithText("1 waits on you").performClick()

            assertEquals("the idle conversation leaves the tree", 0, countNodes(hasTestTag(convoTag("%3"))))
            assertEquals(1, countNodes(hasTestTag(convoTag("%1"))))
            assertEquals(0, countNodes(hasTestTag(convoTag("%2"))))

            composeRule.onNodeWithText("1 waits on you").performClick()

            assertEquals(1, countNodes(hasTestTag(convoTag("%3"))))
        }
    }

    @Test
    fun newChipNarrowsToUnseenRows() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%2")))

            composeRule.onNodeWithText("1 new").performClick()

            assertEquals(1, countNodes(hasTestTag(convoTag("%1"))))
            assertEquals("a read row leaves the tree", 0, countNodes(hasTestTag(convoTag("%2"))))

            composeRule.onNodeWithText("1 new").performClick()

            assertEquals(1, countNodes(hasTestTag(convoTag("%2"))))
        }
    }

    @Test
    fun foldingAProjectHidesItsRowsAndItsHeadCountsWhatWaits() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(
                PANES_LIST,
                panesOf(
                    pane("%1", ALPHA, "waiting", NOW - 60, NOW - 120, NOW - 60, ALPHA_SESSION, "Ship the build?"),
                    pane("%2", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30, BETA_SESSION),
                ),
            )
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%1")))

            composeRule.onNodeWithTag("fold:$HOST|$ALPHA").performClick()

            assertEquals(0, countNodes(hasTestTag(convoTag("%1"))))
            assertEquals(0, countNodes(hasTestTag(convoTag("%2"))))
            assertEquals(1, countNodes(hasText("1 waiting")))

            composeRule.onNodeWithTag("fold:$HOST|$ALPHA").performClick()

            assertEquals(1, countNodes(hasTestTag(convoTag("%1"))))
            assertEquals(0, countNodes(hasText("1 waiting")))
        }
    }

    @Test
    fun endedLineOpensToTheEndedConversations() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(
                PANES_LIST,
                panesOf(pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30)),
            )
            server.respond(
                LIST_HEADLESS,
                ListHeadlessResponse.newBuilder()
                    .addSessions(headless(ENDED_SESSION, ALPHA, "stopped", NOW - 900, 0, ended = true))
                    .build(),
            )
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%1")))

            // The headless row takes its host from the separate host response.
            // The pane can already be visible while the ended line still has an empty host.
            awaitNode(hasTestTag("ended:$ALPHA_KEY"))
            assertEquals(1, countNodes(hasText("1 ended")))
            assertEquals(0, countNodes(hasTestTag(sessionTag(ENDED_SESSION))))

            composeRule.onNodeWithTag("ended:$ALPHA_KEY").performClick()

            assertEquals(1, countNodes(hasTestTag(sessionTag(ENDED_SESSION))))

            composeRule.onNodeWithTag("ended:$ALPHA_KEY").performClick()

            assertEquals(0, countNodes(hasTestTag(sessionTag(ENDED_SESSION))))
        }
    }

    @Test
    fun loadingShowsBeforeTheFirstAnswer() {
        FakeOrreryServer().use { server ->
            val gate = CountDownLatch(1)
            try {
                serveDefaults(server)
                server.route(PANES_LIST) {
                    gate.await()
                    Reply.Message(panesOf(pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30)), 0L)
                }
                setScreen(server)

                composeRule.waitForIdle()
                composeRule.onNodeWithText("loading…").assertExists()
                assertEquals(0, countNodes(hasTestTag(convoTag("%1"))))
            } finally {
                gate.countDown()
            }

            awaitNode(hasTestTag(convoTag("%1")))
            assertEquals(0, countNodes(hasText("loading…")))
        }
    }

    @Test
    fun emptyTreeSaysNothingIsRunningAndNewOpensThePicker() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
            setScreen(server)

            awaitText("Nothing is running.")
            composeRule.onNodeWithText(EMPTY_HINT).assertExists()
            composeRule.onNodeWithTag("empty-new").performClick()

            awaitNode(hasTestTag("picker-text"))
        }
    }

    @Test
    fun failedPanesReadShowsTheServerDidNotAnswerAndTryNowReadsAgain() {
        FakeOrreryServer().use { server ->
            composeRule.mainClock.autoAdvance = false
            serveDefaults(server)
            server.fail(PANES_LIST, Code.INTERNAL_ERROR, "boom")
            setScreen(server)
            awaitFailedRead(server, PANES_LIST)
            composeRule.mainClock.advanceTimeByFrame()

            composeRule.onNodeWithText("The server did not answer.").assertExists()
            composeRule.onNodeWithText("Trying again…").assertExists()
            assertEquals(0, countNodes(hasTestTag(convoTag("%1"))))

            server.respond(PANES_LIST, panesOf(pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30)))
            composeRule.onNodeWithText("Try now").performClick()
            composeRule.mainClock.advanceTimeByFrame()

            // The clock has moved only by frames, so the fixed delay has not run: the read is Try now's own.
            composeRule.awaitUntil("the read Try now asked for") {
                Quiescence.inFlight() == null && requestsTo(server, PANES_LIST) == 2
            }
            composeRule.mainClock.advanceTimeByFrame()
            awaitNode(hasTestTag(convoTag("%1")))
            assertEquals(0, countNodes(hasText("The server did not answer.")))
        }
    }

    @Test
    fun aColdStartShowsTheSavedInboxUntilAFreshCompleteListArrives() {
        FakeOrreryServer().use { server ->
            val cache = androidx.test.core.app.ApplicationProvider.getApplicationContext<android.content.Context>().cacheDir
            serveDefaults(server)
            server.respond(PANES_LIST, panesOf(pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30)))
            runBlocking { OrreryClient(server.baseUrl, cacheDir = cache).inboxRows() }
            server.fail(PANES_LIST, Code.UNAVAILABLE, "restarting")
            setScreen(server, cache = cache)
            awaitNode(hasTestTag(convoTag("%1")))
            awaitText("Inbox refresh failed · retrying…")
            server.respond(PANES_LIST, panesOf(pane("%2", BETA, "working", NOW - 30, NOW - 10, NOW - 30)))
            composeRule.mainClock.advanceTimeBy(RETRY_DELAY_MILLIS)
            awaitNode(hasTestTag(convoTag("%2")))
            assertEquals(0, countNodes(hasTestTag(convoTag("%1"))))
            assertEquals(0, countNodes(hasText("Inbox refresh failed · retrying…")))
        }
    }

    @Test
    fun returningToTheInboxReadsThePanesAgain() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%1")))
            composeRule.runOnIdle { screenShown = false }
            composeRule.runOnIdle { screenShown = true }
            composeRule.awaitUntil { requestsTo(server, PANES_LIST) == 2 }
            awaitNode(hasTestTag(convoTag("%1")))
        }
    }

    @Test
    fun aFailedHeadlessRefreshKeepsTheLastCompleteList() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%1")))
            composeRule.runOnIdle { screenShown = false }
            server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
            server.fail(LIST_HEADLESS, Code.UNAVAILABLE, "restarting")
            composeRule.runOnIdle { screenShown = true }
            composeRule.awaitUntil { requestsTo(server, LIST_HEADLESS) >= 2 && Quiescence.inFlight() == null }
            composeRule.onNodeWithTag(convoTag("%1")).assertExists()
        }
    }

    @Test
    fun aHeldHostSurvivesComingBackWhileHostStatusFails() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, panesOf(pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30, ALPHA_SESSION)))
            val state = PaneListState()
            setScreen(server, state)
            awaitNode(hasTestTag(projectTag(ALPHA)))

            composeRule.runOnIdle { screenShown = false }
            server.fail(HOST_STATUS, Code.INTERNAL_ERROR, "boom")
            composeRule.runOnIdle { screenShown = true }

            awaitNode(hasTestTag(convoTag("%1")))
            assertEquals(1, countNodes(hasTestTag(projectTag(ALPHA))))
        }
    }

    @Test
    fun failedReadTriesAgainOnlyAfterTheDelay() {
        FakeOrreryServer().use { server ->
            composeRule.mainClock.autoAdvance = false
            serveDefaults(server)
            server.fail(PANES_LIST, Code.INTERNAL_ERROR, "boom")
            setScreen(server)
            awaitFailedRead(server, PANES_LIST)

            server.respond(PANES_LIST, panesOf(pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30)))
            composeRule.mainClock.advanceTimeBy(RETRY_DELAY_MILLIS - 1, ignoreFrameDuration = true)
            composeRule.waitForIdle()
            // A read the retry started is in flight until it is answered, so once nothing is in flight, a read that
            // had begun would have been counted.
            composeRule.awaitUntil("the screen is quiet") { Quiescence.inFlight() == null }
            assertEquals("no read before the delay", 1, requestsTo(server, PANES_LIST))

            composeRule.mainClock.advanceTimeBy(1L, ignoreFrameDuration = true)
            composeRule.mainClock.advanceTimeByFrame()
            composeRule.awaitUntil("the retry reads") { Quiescence.inFlight() == null && requestsTo(server, PANES_LIST) == 2 }
            composeRule.mainClock.advanceTimeByFrame()
            awaitNode(hasTestTag(convoTag("%1")))
        }
    }

    /** Waits until the first read has failed and its failure has been handled, with the clock stopped. */
    private fun awaitFailedRead(server: FakeOrreryServer, path: String) {
        composeRule.awaitUntil("the first read failed") {
            composeRule.waitForIdle()
            Quiescence.inFlight() == null && requestsTo(server, path) == 1
        }
        // The answer's continuation is queued on the main thread once the read finishes; running it writes the failure.
        composeRule.waitForIdle()
    }

    @Test
    fun headIsTheVadaMarkSearchTheBellSettingsAndNewWithNoFilter() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, panesOf(pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30)))
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%1")))

            assertEquals(1, countNodes(hasTestTag("title-mark")))
            assertEquals(1, countNodes(hasContentDescription("Vada")))
            assertEquals(1, countNodes(hasContentDescription(SEARCH_LABEL) and hasTestTag("open-search")))
            assertEquals(1, countNodes(hasContentDescription("Notices") and hasTestTag("open-notices")))
            assertEquals(1, countNodes(hasText("New") and hasAnyAncestor(hasTestTag("picker-new"))))
            // Settings is in the bar, or in More when the bar folded it.
            if (countNodes(hasTestTag("inbox-more")) == 1) composeRule.onNodeWithTag("inbox-more").performClick()
            assertEquals(1, countNodes(hasTestTag("open-settings")))
            for (tag in listOf("filter-all", "filter-new", "filter-waiting")) {
                assertEquals("$tag is gone", 0, countNodes(hasTestTag(tag)))
            }
            assertEquals(0, countNodes(hasText("Needs you")))
        }
    }

    private fun openSearch() {
        composeRule.onNodeWithTag("open-search").performClick()
    }

    private fun typeSearch(words: String) {
        composeRule.onNodeWithTag("search-field").performTextInput(words)
    }

    @Test
    fun theSearchControlOpensTheFieldUnderTheHead() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%3")))
            assertEquals(0, countNodes(hasTestTag("search-field")))

            openSearch()

            assertEquals(1, countNodes(hasTestTag("search-field") and hasContentDescription(SEARCH_LABEL)))
            assertEquals(1, countNodes(hasText(SEARCH_LABEL)))
        }
    }

    @Test
    fun typingAProjectsWordsKeepsItsRowsAndDropsTheRest() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%3")))

            openSearch()
            typeSearch("alpha")

            assertEquals(1, countNodes(hasTestTag(projectTag(ALPHA))))
            assertEquals(1, countNodes(hasTestTag(convoTag("%1"))))
            assertEquals(0, countNodes(hasTestTag(convoTag("%2"))))
            assertEquals(0, countNodes(hasTestTag(convoTag("%3"))))
            assertEquals(0, countNodes(hasTestTag(projectTag(BETA))))
        }
    }

    @Test
    fun noMatchDrawsTheWordsAndWhatSearchLooksAt() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%3")))

            openSearch()
            typeSearch("zzz")

            assertEquals(1, countNodes(hasText("Nothing matches “zzz”.")))
            assertEquals(1, countNodes(hasText(SEARCH_LOOKS_AT)))
            assertEquals(0, countNodes(hasTestTag(convoTag("%1"))))
            assertEquals(0, countNodes(hasText("Nothing is running.")))
        }
    }

    @Test
    fun theClearControlClearsTheWordsAndClosesTheField() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%3")))

            openSearch()
            typeSearch("alpha")
            assertEquals(0, countNodes(hasTestTag(convoTag("%2"))))

            composeRule.onNodeWithTag("clear-search").performClick()

            assertEquals(0, countNodes(hasTestTag("search-field")))
            assertEquals(1, countNodes(hasTestTag(convoTag("%2"))))
            assertEquals(1, countNodes(hasTestTag(convoTag("%3"))))
        }
    }

    @Test
    fun theSystemBackClearsTheWordsAndClosesTheField() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%3")))

            openSearch()
            typeSearch("alpha")
            assertEquals(0, countNodes(hasTestTag(convoTag("%2"))))

            composeRule.runOnIdle { checkNotNull(backOwner).onBackPressedDispatcher.onBackPressed() }

            assertEquals(0, countNodes(hasTestTag("search-field")))
            assertEquals(1, countNodes(hasTestTag(convoTag("%2"))))
        }
    }

    @Test
    fun theSearchWordsSurviveLeavingTheScreenAndComingBack() {
        FakeOrreryServer().use { server ->
            servePanes(server)
            val state = PaneListState()
            setScreen(server, state)
            awaitNode(hasTestTag(convoTag("%3")))

            openSearch()
            typeSearch("alpha")

            composeRule.runOnIdle { screenShown = false }
            composeRule.runOnIdle { screenShown = true }

            awaitNode(hasTestTag(convoTag("%1")))
            composeRule.onNodeWithTag("search-field", useUnmergedTree = true).assertTextEquals("alpha")
            assertEquals(0, countNodes(hasTestTag(convoTag("%2"))))
        }
    }

    /** Two conversations: %1 is archived and %2 is not. */
    private fun serveArchivedAndListed(server: FakeOrreryServer) {
        serveDefaults(server)
        server.respond(
            PANES_LIST,
            panesOf(
                pane("%1", ALPHA, "working", NOW - 30, NOW - 10, NOW - 30, ALPHA_SESSION),
                pane("%2", BETA, "working", NOW - 40, NOW - 10, NOW - 40, BETA_SESSION),
            ),
        )
        server.respond(
            SESSIONS_LIST,
            ListResponse.newBuilder().addSessions(SessionProto.newBuilder().setId(ALPHA_SESSION).setArchived(true)).build(),
        )
    }

    @Test
    fun theArchivedViewShowsTheArchivedConversationAndBackReturnsToTheInbox() {
        FakeOrreryServer().use { server ->
            serveArchivedAndListed(server)
            setScreen(server)
            awaitNode(hasTestTag(convoTag("%2")))
            assertEquals(0, countNodes(hasTestTag(convoTag("%1"))))

            composeRule.onNodeWithTag("open-archived").performClick()

            awaitNode(hasTestTag(convoTag("%1")))
            assertEquals(0, countNodes(hasTestTag(convoTag("%2"))))

            composeRule.onNodeWithTag("back-to-inbox").performClick()

            awaitNode(hasTestTag(convoTag("%2")))
            assertEquals(0, countNodes(hasTestTag(convoTag("%1"))))
        }
    }

    @Test
    fun theArchivedViewSurvivesLeavingTheScreen() {
        FakeOrreryServer().use { server ->
            serveArchivedAndListed(server)
            setScreen(server, PaneListState())
            awaitNode(hasTestTag(convoTag("%2")))
            composeRule.onNodeWithTag("open-archived").performClick()
            awaitNode(hasTestTag("back-to-inbox"))

            composeRule.runOnIdle { screenShown = false }
            composeRule.runOnIdle { screenShown = true }

            awaitNode(hasTestTag(convoTag("%1")))
            assertEquals(0, countNodes(hasTestTag(convoTag("%2"))))
            assertEquals(1, countNodes(hasTestTag("back-to-inbox")))
        }
    }
}
