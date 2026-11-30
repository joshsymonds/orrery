package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.MutableState
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsArchiveResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsUnarchiveResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.OpenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.SeenResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchConversationResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// A conversation is named by its stored title on every surface that names it: its row, its page head, its long-press
// sheet, the archive toast and the inbox filter. Each test changes the summary, or serves a later one, and the title
// stays.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class RowTitleTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HOST = "example-host"
        const val ALPHA = "/home/user/lighthouse"
        const val DIRECTORY = "lighthouse"
        const val TMUX_PANE = "%1"
        const val TMUX_SESSION = "00000000000000000000000000000001"
        const val HEADLESS = "0123456789abcdef0123456789abcdef"
        const val TITLE = "Lamp"
        const val REQUEST = "synthetic-request"
        const val SUMMARY = "Synthetic summary."
        const val LATER_SUMMARY = "A later synthetic summary."
        const val TRANSCRIPT = "synthetic-transcript"
        const val SEQ = 1L
        const val TWO_DAYS_SECONDS = 2L * 24 * 60 * 60
        const val BASH_QUESTION = """{"tool":"Bash","input":{"command":"echo synthetic"}}"""
        const val PANE_WATCH = "/orrery.v1.Panes/WatchConversation"
        const val PANE_CONVERSATION = "/orrery.v1.Panes/Conversation"
        const val SESSION_WATCH = "/orrery.v1.Sessions/WatchConversation"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val MARK_SEEN = "/orrery.v1.Panes/MarkSeen"
        const val CONTROL_SEEN = "/orrery.v1.Control/Seen"
        const val EPICS_ARCHIVE = "/orrery.v1.Epics/Archive"
        const val EPICS_UNARCHIVE = "/orrery.v1.Epics/Unarchive"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    /** A row or sheet's pane: a tmux pane, or a headless session when [headless]. */
    private fun rowPane(label: String, summary: String, headless: Boolean = false) = Pane(
        id = if (headless) HEADLESS else TMUX_PANE,
        host = HOST,
        session = "",
        window = 0,
        pane = 0,
        cwd = ALPHA,
        command = "",
        state = "working",
        summary = summary,
        label = label,
        changed = NOW - 120,
        seen = NOW - 10,
        question = "",
        questionHash = "",
        newestReply = NOW - 60,
        headless = headless,
        orreryId = if (headless) HEADLESS else TMUX_SESSION,
    )

    private fun convo(pane: Pane) = Convo(key = "row:${pane.id}", pane = pane, hung = emptyList(), folded = emptyList())

    private fun setRow(label: String, summary: MutableState<String>, headless: Boolean = false) {
        composeRule.setContent {
            ConvoRowItem(
                convo = convo(rowPane(label, summary.value, headless)),
                now = NOW,
                foldOpen = false,
                onFold = {},
                onOpen = {},
                onLongPress = {},
            )
        }
    }

    private fun countText(text: String): Int =
        composeRule.onAllNodes(hasText(text), useUnmergedTree = true).fetchSemanticsNodes().size

    private fun countNodes(tag: String): Int =
        composeRule.onAllNodes(hasTestTag(tag), useUnmergedTree = true).fetchSemanticsNodes().size

    private fun pagePane(
        label: String,
        summary: String,
        state: String = "working",
        changed: Long = NOW - 60,
        question: String = "",
    ): PaneProto = PaneProto.newBuilder()
        .setId(TMUX_PANE)
        .setHost(HOST)
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd(ALPHA)
        .setCommand("claude")
        .setState(state)
        .setSummary(summary)
        .setLabel(label)
        .setChanged(changed)
        .setSeen(NOW - 10)
        .setQuestion(question)
        .setQuestionHash(if (question.isEmpty()) "" else "abc123")
        .setNewestReply(NOW - 60)
        .setOrreryId(TMUX_SESSION)
        .build()

    /** A pane's watch delta: its state, which carries the pane, at the transcript and seq the stream is at. */
    private fun paneDelta(pane: PaneProto): WatchConversationResponse = WatchConversationResponse.newBuilder()
        .setTranscript(TRANSCRIPT)
        .setSeq(SEQ)
        .setState(ConversationState.newBuilder().setOrigin("synthetic origin").setPane(pane))
        .build()

    private fun sessionDelta(summary: String): SessionsWatchConversationResponse {
        val session = HeadlessSession.newBuilder()
            .setId(HEADLESS)
            .setDir(ALPHA)
            .setLabel(TITLE)
            .setSummary(summary)
            .setState("working")
            .setChanged(NOW - 60)
            .setSeen(NOW - 10)
            .build()
        return SessionsWatchConversationResponse.newBuilder()
            .setTranscript(HEADLESS)
            .setSeq(SEQ)
            .setState(ConversationState.newBuilder().setOrigin("synthetic origin").setSession(session))
            .build()
    }

    /** A headless session stale since two days ago, waiting on an open question, with [summary] as its summary. */
    private fun staleSessionDelta(summary: String): SessionsWatchConversationResponse {
        val session = HeadlessSession.newBuilder()
            .setId(HEADLESS)
            .setDir(ALPHA)
            .setLabel(TITLE)
            .setSummary(summary)
            .setState("waiting")
            .setChanged(NOW - TWO_DAYS_SECONDS)
            .setSeen(NOW - TWO_DAYS_SECONDS)
            .build()
        val request = OpenRequest.newBuilder()
            .setId(REQUEST)
            .setKind("question")
            .setQuestion("Pick a synthetic option?")
            .addAllOptions(listOf("Synthetic one", "Synthetic two"))
            .build()
        return SessionsWatchConversationResponse.newBuilder()
            .setTranscript(HEADLESS)
            .setSeq(SEQ)
            .setState(
                ConversationState.newBuilder()
                    .setOrigin("synthetic origin")
                    .setSession(session)
                    .setRequest(request),
            )
            .build()
    }

    /** The host, the empty lists and the seen writes a page or the inbox reads while it is open. */
    private fun serveDefaults(server: FakeOrreryServer) {
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.respond(EPICS_LIST, EpicsListResponse.getDefaultInstance())
        server.respond(LIST_HEADLESS, ListHeadlessResponse.getDefaultInstance())
        server.respond(MARK_SEEN, MarkSeenResponse.getDefaultInstance())
        server.respond(CONTROL_SEEN, SeenResponse.getDefaultInstance())
    }

    /** The pane's stream: its first delta, then a later one that carries [later]'s summary. */
    private fun servePane(server: FakeOrreryServer, first: PaneProto, later: PaneProto) {
        serveDefaults(server)
        server.respond(PANE_CONVERSATION, ConversationResponse.newBuilder().setOrigin("synthetic origin").build())
        server.route(PANE_WATCH) { Reply.Stream(listOf(paneDelta(first), paneDelta(later)), StreamEnd.Open) }
        server.respond(EPICS_ARCHIVE, EpicsArchiveResponse.getDefaultInstance())
        server.respond(EPICS_UNARCHIVE, EpicsUnarchiveResponse.getDefaultInstance())
    }

    /** The headless session's stream: its first delta, then a later one whose summary is [later]. */
    private fun serveSession(server: FakeOrreryServer, first: String, later: String) {
        serveDefaults(server)
        server.route(SESSION_WATCH) { Reply.Stream(listOf(sessionDelta(first), sessionDelta(later)), StreamEnd.Open) }
        server.respond(EPICS_ARCHIVE, EpicsArchiveResponse.getDefaultInstance())
        server.respond(EPICS_UNARCHIVE, EpicsUnarchiveResponse.getDefaultInstance())
    }

    @Test
    fun aPaneRowIsNamedByItsStoredTitleWhateverItsSummary() {
        val summary = mutableStateOf(SUMMARY)
        setRow(label = TITLE, summary = summary)
        assertEquals(1, countText(TITLE))

        composeRule.runOnIdle { summary.value = LATER_SUMMARY }
        composeRule.waitForIdle()

        assertEquals(1, countText(TITLE))
        assertEquals(0, countText(LATER_SUMMARY))
    }

    @Test
    fun aHeadlessRowIsNamedByItsStoredTitleWhateverItsSummary() {
        val summary = mutableStateOf(SUMMARY)
        setRow(label = TITLE, summary = summary, headless = true)
        assertEquals(1, countText(TITLE))

        composeRule.runOnIdle { summary.value = LATER_SUMMARY }
        composeRule.waitForIdle()

        assertEquals(1, countText(TITLE))
    }

    @Test
    fun aPaneRowWithNoTitleDrawsItsDirectoryAndNotItsSummary() {
        setRow(label = "", summary = mutableStateOf(SUMMARY))

        assertEquals(1, countText(DIRECTORY))
        assertEquals(0, countText(SUMMARY))
    }

    /** The sheet a long press opens for [label] and [summary], rendered as the inbox renders it. */
    private fun setSheet(label: String, summary: MutableState<String>, headless: Boolean = false) {
        val client = OrreryClient("http://localhost")
        composeRule.setContent {
            InboxSheet(
                row = SheetRow.Conversation(rowPane(label, summary.value, headless)),
                client = client,
                onArchived = { _, _, _ -> },
                onLanded = {},
                onClose = {},
            )
        }
    }

    @Test
    fun theLongPressSheetIsTitledByTheStoredTitleWhateverItsSummary() {
        val summary = mutableStateOf(SUMMARY)
        setSheet(label = TITLE, summary = summary)
        composeRule.onNodeWithTag("sheet-title").assertTextEquals(TITLE)

        composeRule.runOnIdle { summary.value = LATER_SUMMARY }
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("sheet-title").assertTextEquals(TITLE)
    }

    @Test
    fun theLongPressSheetOfAHeadlessRowIsTitledByTheStoredTitleWhateverItsSummary() {
        val summary = mutableStateOf(SUMMARY)
        setSheet(label = TITLE, summary = summary, headless = true)
        composeRule.onNodeWithTag("sheet-title").assertTextEquals(TITLE)

        composeRule.runOnIdle { summary.value = LATER_SUMMARY }
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("sheet-title").assertTextEquals(TITLE)
    }

    @Test
    fun theLongPressSheetOfAPaneWithNoTitleIsTitledByItsDirectory() {
        setSheet(label = "", summary = mutableStateOf(SUMMARY))

        composeRule.onNodeWithTag("sheet-title").assertTextEquals(DIRECTORY)
    }

    @Test
    fun thePaneHeadIsNamedByTheStoredTitleWhateverItsSummary() {
        FakeOrreryServer().use { server ->
            servePane(
                server,
                first = pagePane(label = TITLE, summary = SUMMARY),
                later = pagePane(label = TITLE, summary = LATER_SUMMARY),
            )
            val client = OrreryClient(server.baseUrl)
            composeRule.setContent { PaneScreen(TMUX_PANE, host = "", client = client, clock = { NOW }) }

            composeRule.awaitUntil { countNodes("head-text") > 0 }
            composeRule.onNodeWithTag("head-text").assertTextEquals(TITLE)
        }
    }

    @Test
    fun theSessionHeadIsNamedByTheStoredTitleWhateverItsSummary() {
        FakeOrreryServer().use { server ->
            serveSession(server, first = SUMMARY, later = LATER_SUMMARY)
            val client = OrreryClient(server.baseUrl)
            composeRule.setContent { SessionScreen(HEADLESS, client, clock = { NOW }) }

            composeRule.awaitUntil { countNodes("head-text") > 0 }
            composeRule.onNodeWithTag("head-text").assertTextEquals(TITLE)
        }
    }

    @Test
    fun theArchiveToastOnAPaneIsNamedByTheStoredTitleWhateverItsSummary() {
        FakeOrreryServer().use { server ->
            val stale = { summary: String ->
                pagePane(
                    label = TITLE,
                    summary = summary,
                    state = "waiting",
                    changed = NOW - TWO_DAYS_SECONDS,
                    question = BASH_QUESTION,
                )
            }
            servePane(server, first = stale(SUMMARY), later = stale(LATER_SUMMARY))
            val client = OrreryClient(server.baseUrl)
            composeRule.setContent { PaneScreen(TMUX_PANE, host = "", client = client, clock = { NOW }) }

            composeRule.awaitUntil { countNodes("ask-archive") > 0 }
            composeRule.onNodeWithTag("ask-archive").performClick()

            composeRule.awaitUntil { countNodes("archive-toast-line") > 0 }
            composeRule.onNodeWithTag("archive-toast-line").assertTextEquals("Archived “$TITLE”.")
        }
    }

    @Test
    fun theArchiveToastOnASessionIsNamedByTheStoredTitleWhateverItsSummary() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.route(SESSION_WATCH) {
                Reply.Stream(
                    listOf(staleSessionDelta(SUMMARY), staleSessionDelta(LATER_SUMMARY)),
                    StreamEnd.Open,
                )
            }
            server.respond(EPICS_ARCHIVE, EpicsArchiveResponse.getDefaultInstance())
            server.respond(EPICS_UNARCHIVE, EpicsUnarchiveResponse.getDefaultInstance())
            val client = OrreryClient(server.baseUrl)
            composeRule.setContent { SessionScreen(HEADLESS, client, clock = { NOW }) }

            composeRule.awaitUntil { countNodes("ask-archive") > 0 }
            composeRule.onNodeWithTag("ask-archive").performClick()

            composeRule.awaitUntil { countNodes("archive-toast-line") > 0 }
            composeRule.onNodeWithTag("archive-toast-line").assertTextEquals("Archived “$TITLE”.")
        }
    }

    @Test
    fun theInboxFilterMatchesTheStoredTitleAndNotTheSummary() {
        val untitled = convo(rowPane(label = "", summary = "Refactor parser"))
        val titled = convo(rowPane(label = TITLE, summary = "Refactor parser", headless = true))
        val project = Project(
            key = "$HOST|$ALPHA",
            dir = DIRECTORY,
            name = DIRECTORY,
            path = ALPHA,
            host = HOST,
            convos = listOf(untitled, titled),
            ended = emptyList(),
        )

        assertTrue(search(listOf(project), "parser").isEmpty())
        assertEquals(listOf(titled.key), search(listOf(project), "lamp").single().convos.map { it.key })
    }
}
