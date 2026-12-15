package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.test.performTouchInput
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesRenameRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesRenameResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RenameRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.RenameResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.concurrent.atomic.AtomicReference

// Rename in the long-press sheet of a conversation: where it is offered, the field it opens on the current title, and
// the call Save makes with the row's own kind and id. The fake server records the requests, and its list answers with
// the title the rename stored, so the row's new title is drawn by what the server now holds.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class RenameConversationTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HOST = "example-host"
        const val ALPHA = "/home/user/alpha"
        const val TMUX_PANE = "%1"
        const val TMUX_SESSION = "00000000000000000000000000000001"
        const val HEADLESS_SESSION = "00000000000000000000000000000005"
        const val TITLE = "First title"
        const val NEW_TITLE = "Second title"
        const val RENAME_FAILED = "could not rename"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val PANES_RENAME = "/orrery.v1.Panes/Rename"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val CONTROL_RENAME = "/orrery.v1.Control/Rename"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun convoTag(paneId: String): String = "convo:pane:$HOST:$paneId"

    private fun sessionTag(sessionId: String): String = "convo:session:$sessionId"

    /** A tmux pane with the title [label] and the orrery_id [orreryId], which is "" for a pane with none. */
    private fun paneProto(label: String, orreryId: String): PaneProto = PaneProto.newBuilder()
        .setId(TMUX_PANE)
        .setHost(HOST)
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd(ALPHA)
        .setCommand("claude")
        .setClaudeSession("synthetic-claude")
        .setState("working")
        .setSummary("Synthetic summary.")
        .setLabel(label)
        .setChanged(NOW - 60)
        .setSeen(NOW - 10)
        .setQuestion("")
        .setQuestionHash("")
        .setNewestReply(NOW - 60)
        .setOrreryId(orreryId)
        .build()

    private fun headlessProto(label: String): HeadlessSession = HeadlessSession.newBuilder()
        .setId(HEADLESS_SESSION)
        .setDir(ALPHA)
        .setLabel(label)
        .setState("working")
        .setChanged(NOW - 60)
        .setSeen(NOW - 10)
        .setSummary("Synthetic working session.")
        .setNewestReply(NOW - 60)
        .build()

    /** The host and the empty epic list, which every inbox read asks for. */
    private fun serveDefaults(server: FakeOrreryServer) {
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.respond(EPICS_LIST, EpicsListResponse.getDefaultInstance())
    }

    private fun setScreen(server: FakeOrreryServer) {
        // Made once, outside the composition, so a recomposition does not hand the screen a client it has not read with.
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            PaneListScreen(
                client = client,
                onOpenPane = {},
                onStartedSession = {},
                onOpenSettings = {},
                now = { NOW },
            )
        }
    }

    private fun countNodes(tag: String): Int =
        composeRule.onAllNodes(hasTestTag(tag), useUnmergedTree = true).fetchSemanticsNodes().size

    private fun countText(text: String): Int =
        composeRule.onAllNodes(hasText(text), useUnmergedTree = true).fetchSemanticsNodes().size

    private fun awaitTag(tag: String) {
        composeRule.awaitUntil { countNodes(tag) > 0 }
    }

    private fun requestsTo(server: FakeOrreryServer, path: String): Int = server.requests.count { it.rawPath == path }

    /** Opens the sheet of the row [tag] with a long press on it. */
    private fun longPress(tag: String) {
        // Rows can now arrive before the band above them. Let it settle before targeting screen coordinates.
        composeRule.awaitUntil { Quiescence.inFlight() == null }
        composeRule.onNodeWithTag(tag, useUnmergedTree = true).performTouchInput { longClick() }
    }

    /**
     * Taps a sheet item through its click action. A touch injected into the sheet's window does not reach the sheet's
     * content under Robolectric, so a tap inside the sheet is sent as the accessibility click that the same tap runs.
     */
    private fun tapSheet(tag: String) {
        composeRule.onNodeWithTag(tag, useUnmergedTree = true).performSemanticsAction(SemanticsActions.OnClick)
    }

    /** Opens the rename field of the tmux pane's sheet, with its title as the field holds it. */
    private fun openRenameOfPane(server: FakeOrreryServer) {
        setScreen(server)
        awaitTag(convoTag(TMUX_PANE))
        longPress(convoTag(TMUX_PANE))
        awaitTag("sheet:RENAME")
        tapSheet("sheet:RENAME")
        awaitTag("rename-field")
    }

    @Test
    fun aPaneWithAnOrreryIdOffersRenameInItsLongPressSheet() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, PanesListResponse.newBuilder().addPanes(paneProto(TITLE, TMUX_SESSION)).build())
            setScreen(server)
            awaitTag(convoTag(TMUX_PANE))

            longPress(convoTag(TMUX_PANE))

            awaitTag("sheet-title")
            assertEquals(1, countNodes("sheet:RENAME"))
        }
    }

    @Test
    fun aHeadlessRowOffersRenameInItsLongPressSheet() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
            server.respond(
                LIST_HEADLESS,
                ListHeadlessResponse.newBuilder().addSessions(headlessProto(TITLE)).build(),
            )
            setScreen(server)
            awaitTag(sessionTag(HEADLESS_SESSION))

            longPress(sessionTag(HEADLESS_SESSION))

            awaitTag("sheet-title")
            assertEquals(1, countNodes("sheet:RENAME"))
        }
    }

    @Test
    fun aPaneWithNoOrreryIdOffersNoRename() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, PanesListResponse.newBuilder().addPanes(paneProto(TITLE, "")).build())
            setScreen(server)
            awaitTag(convoTag(TMUX_PANE))

            longPress(convoTag(TMUX_PANE))

            awaitTag("sheet-title")
            assertEquals(0, countNodes("sheet:RENAME"))
        }
    }

    @Test
    fun renameOpensTheFieldHoldingTheCurrentTitle() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, PanesListResponse.newBuilder().addPanes(paneProto(TITLE, TMUX_SESSION)).build())

            openRenameOfPane(server)

            composeRule.onNodeWithTag("rename-field").assertTextEquals(TITLE)
            assertEquals(1, countNodes("rename-save"))
            assertEquals(1, countNodes("rename-cancel"))
            assertEquals(0, countNodes("sheet:ARCHIVE"))
        }
    }

    @Test
    fun savingARenameSendsPanesRenameWithThePaneHostAndTheNewTitleAndTheRowDrawsIt() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            val stored = AtomicReference(TITLE)
            server.route(PANES_LIST) {
                Reply.Message(PanesListResponse.newBuilder().addPanes(paneProto(stored.get(), TMUX_SESSION)).build(), 0L)
            }
            server.route(PANES_RENAME) { request ->
                stored.set(PanesRenameRequest.parseFrom(request.body).title)
                Reply.Message(PanesRenameResponse.getDefaultInstance(), 0L)
            }
            openRenameOfPane(server)
            composeRule.onNodeWithTag("rename-field").performTextReplacement(NEW_TITLE)

            tapSheet("rename-save")

            composeRule.awaitUntil { requestsTo(server, PANES_LIST) == 2 }
            val sent = server.requests.filter { it.rawPath == PANES_RENAME }.map { PanesRenameRequest.parseFrom(it.body) }
            assertEquals(listOf(Triple(TMUX_PANE, HOST, NEW_TITLE)), sent.map { Triple(it.pane, it.host, it.title) })
            composeRule.awaitUntil { countText(NEW_TITLE) == 1 }
            assertEquals(0, countNodes("sheet-title"))
        }
    }

    @Test
    fun savingARenameOfAHeadlessRowSendsControlRenameWithItsIdAndTheNewTitle() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
            val stored = AtomicReference(TITLE)
            server.route(LIST_HEADLESS) {
                Reply.Message(ListHeadlessResponse.newBuilder().addSessions(headlessProto(stored.get())).build(), 0L)
            }
            server.route(CONTROL_RENAME) { request ->
                stored.set(RenameRequest.parseFrom(request.body).title)
                Reply.Message(RenameResponse.getDefaultInstance(), 0L)
            }
            setScreen(server)
            awaitTag(sessionTag(HEADLESS_SESSION))
            longPress(sessionTag(HEADLESS_SESSION))
            awaitTag("sheet:RENAME")
            tapSheet("sheet:RENAME")
            awaitTag("rename-field")
            composeRule.onNodeWithTag("rename-field").performTextReplacement(NEW_TITLE)

            tapSheet("rename-save")

            composeRule.awaitUntil { requestsTo(server, LIST_HEADLESS) == 2 }
            val sent = server.requests.filter { it.rawPath == CONTROL_RENAME }.map { RenameRequest.parseFrom(it.body) }
            assertEquals(listOf(HEADLESS_SESSION to NEW_TITLE), sent.map { it.id to it.title })
            assertEquals(0, requestsTo(server, PANES_RENAME))
            composeRule.awaitUntil { countText(NEW_TITLE) == 1 }
        }
    }

    @Test
    fun aRefusedRenameShowsItsReasonAndKeepsTheField() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, PanesListResponse.newBuilder().addPanes(paneProto(TITLE, TMUX_SESSION)).build())
            server.fail(PANES_RENAME, Code.FAILED_PRECONDITION, "pane is gone")
            openRenameOfPane(server)
            composeRule.onNodeWithTag("rename-field").performTextReplacement(NEW_TITLE)

            tapSheet("rename-save")

            awaitTag("sheet-failed")
            composeRule.onNodeWithTag("sheet-failed").assertTextEquals("$RENAME_FAILED: pane is gone")
            composeRule.onNodeWithTag("rename-field").assertTextEquals(NEW_TITLE)
            assertEquals(1, requestsTo(server, PANES_LIST))
        }
    }

    @Test
    fun aBlankTitleCannotBeSaved() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, PanesListResponse.newBuilder().addPanes(paneProto(TITLE, TMUX_SESSION)).build())
            openRenameOfPane(server)

            composeRule.onNodeWithTag("rename-field").performTextReplacement("   ")

            composeRule.onNodeWithTag("rename-save").assertIsNotEnabled()
            assertEquals(0, requestsTo(server, PANES_RENAME))
        }
    }

    @Test
    fun cancelReturnsTheSheetToItsItemsAndRenamesNothing() {
        FakeOrreryServer().use { server ->
            serveDefaults(server)
            server.respond(PANES_LIST, PanesListResponse.newBuilder().addPanes(paneProto(TITLE, TMUX_SESSION)).build())
            openRenameOfPane(server)

            tapSheet("rename-cancel")

            awaitTag("sheet:RENAME")
            assertEquals(0, countNodes("rename-field"))
            assertEquals(0, requestsTo(server, PANES_RENAME))
        }
    }
}
