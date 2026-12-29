package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performImeAction
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTextReplacement
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.api.RecordedRequest
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.StartRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StartResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.concurrent.CountDownLatch
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class PickerPanelTest {
    private companion object {
        const val PROPOSE_PATH = "/orrery.v1.Picker/Propose"
        const val START_PATH = "/orrery.v1.Control/Start"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val FULL_FOLDER = "/home/user/projects/synthetic-workspace/nested/deeper/folder-that-is-long"
        const val OTHER_FOLDER = "/home/user/projects/synthetic-workspace/another-folder"
        const val ANSWERED_ID = "fedcba9876543210fedcba9876543210"
        const val START_FAILED = "server text"
        const val PROMPT = "fix the test"
        val ID_FORM = Regex("^[0-9a-f]{32}$")
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val started = AtomicReference<String?>(null)
    private val closed = AtomicInteger(0)

    private fun setPanel(server: FakeOrreryServer) {
        composeRule.setContent {
            PickerPanel(
                client = OrreryClient(server.baseUrl),
                onStarted = { started.set(it) },
                onClose = { closed.incrementAndGet() },
            )
        }
    }

    private fun fieldText(tag: String): String =
        composeRule.onNodeWithTag(tag).fetchSemanticsNode().config[SemanticsProperties.EditableText].text

    private fun fill() {
        composeRule.onNodeWithTag("start-dir").performTextInput(FULL_FOLDER)
        composeRule.onNodeWithTag("picker-text").performTextInput(PROMPT)
        composeRule.awaitUntil { composeRule.onNodeWithTag("start-submit").fetchSemanticsNode()
            .config.contains(SemanticsProperties.Disabled).not() }
    }

    private fun fillPanel(server: FakeOrreryServer) {
        server.respond("/orrery.v1.Host/Status", HostStatusResponse.newBuilder().setHost("halyard").build())
        setPanel(server)
        fill()
    }

    private fun startDirectly(server: FakeOrreryServer) {
        fillPanel(server)
        tap("start-submit")
    }

    /**
     * Taps [tag] through its click action. A touch injected into the sheet's window does not reach the sheet's content
     * under Robolectric, so a tap inside the sheet is sent as the accessibility click that the same tap runs.
     */
    private fun tap(tag: String) {
        composeRule.onNodeWithTag(tag).performSemanticsAction(SemanticsActions.OnClick)
    }

    private fun dismissSheet() {
        composeRule.onNode(SemanticsMatcher.keyIsDefined(SemanticsActions.Dismiss))
            .performSemanticsAction(SemanticsActions.Dismiss)
    }

    private fun countTagged(tag: String): Int = composeRule.onAllNodesWithTag(tag).fetchSemanticsNodes().size

    private fun postsTo(server: FakeOrreryServer, path: String): List<RecordedRequest> =
        server.requests.filter { it.method == "POST" && it.rawPath == path }

    private fun startIds(server: FakeOrreryServer): List<String> =
        postsTo(server, START_PATH).map { StartRequest.parseFrom(it.body).id }

    private fun errorShown(): Boolean =
        composeRule.onAllNodesWithTag("picker-error").fetchSemanticsNodes().isNotEmpty()

    @Test
    fun formOpensImmediatelyAndDoesNotSearchWithThePrompt() {
        FakeOrreryServer().use { server ->
            setPanel(server)
            composeRule.onNodeWithTag("start-dir").assertExists()
            composeRule.onNodeWithTag("picker-text").performTextInput("  ")
            composeRule.onNodeWithTag("picker-text").performImeAction()
            composeRule.onNodeWithTag("start-submit").assertIsNotEnabled()
            assertTrue(postsTo(server, PROPOSE_PATH).isEmpty())
            assertTrue(postsTo(server, START_PATH).isEmpty())
        }
    }

    @Test
    fun newInPaneListScreensHeadOpensTheSheet() {
        FakeOrreryServer().use { server ->
            server.respond(PANES_LIST, PanesListResponse.getDefaultInstance())
            server.respond(LIST_HEADLESS, ListHeadlessResponse.getDefaultInstance())
            composeRule.setContent {
                PaneListScreen(
                    client = OrreryClient(server.baseUrl),
                    onOpenPane = {},
                    onStartedSession = {},
                    onOpenSettings = {},
                )
            }

            composeRule.onNodeWithTag("picker-new").performClick()

            composeRule.onNodeWithTag("picker-title").assertTextEquals("Start a session")
            composeRule.onNodeWithTag("picker-text").assertExists()
        }
    }

    @Test
    fun startingShowsWhileAStartRuns() {
        FakeOrreryServer().use { server ->
            val release = CountDownLatch(1)
            server.route(START_PATH) {
                release.await()
                Reply.Message(StartResponse.newBuilder().setId(ANSWERED_ID).build(), 0L)
            }
            try {
                startDirectly(server)
                composeRule.onNodeWithTag("start-starting", useUnmergedTree = true).assertTextEquals("starting…")
                composeRule.onNodeWithTag("start-submit").assertIsNotEnabled()
                composeRule.onNodeWithTag("start-harness").assertIsNotEnabled()
                composeRule.onNodeWithTag("start-model").assertIsNotEnabled()
            } finally {
                release.countDown()
            }
            composeRule.awaitUntil { started.get() != null }
            composeRule.onNodeWithTag("start-starting", useUnmergedTree = true).assertDoesNotExist()
        }
    }

    @Test
    fun blankOrWhitespaceFolderDisablesStart() {
        FakeOrreryServer().use { server ->
            setPanel(server)
            composeRule.onNodeWithTag("picker-text").performTextInput(PROMPT)
            composeRule.onNodeWithTag("start-submit").assertIsNotEnabled()

            composeRule.onNodeWithTag("start-dir").performTextReplacement("   ")
            composeRule.onNodeWithTag("start-submit").assertIsNotEnabled()

            composeRule.onNodeWithTag("start-dir").performTextReplacement(OTHER_FOLDER)
            composeRule.onNodeWithTag("start-submit").assertIsEnabled()
        }
    }

    @Test
    fun failedStatusRetryLetsTheServerAdmitTheExplicitHostAndFullPath() {
        FakeOrreryServer().use { server ->
            val statusPath = "/orrery.v1.Host/Status"
            server.respond(statusPath, HostStatusResponse.newBuilder().setHost("A")
                .addHosts(HostEntry.newBuilder().setName("B").setReachable(false)).build())
            composeRule.setContent {
                PickerPanel(OrreryClient(server.baseUrl), { started.set(it) }, {}, startIn = "/work", startHost = "B")
            }
            composeRule.onNodeWithTag("picker-text").performTextInput(PROMPT)
            composeRule.awaitUntil { composeRule.onAllNodesWithText("Retry").fetchSemanticsNodes().isNotEmpty() }
            composeRule.onNodeWithTag("start-submit").assertIsNotEnabled()

            server.fail(statusPath, Code.UNAVAILABLE, "status unavailable")
            server.respond(START_PATH, StartResponse.newBuilder().setId(ANSWERED_ID).build())
            composeRule.onNodeWithText("Retry").performSemanticsAction(SemanticsActions.OnClick)
            composeRule.awaitUntil {
                composeRule.onAllNodesWithText("Machine list unavailable", substring = true).fetchSemanticsNodes().isNotEmpty()
            }
            composeRule.onNodeWithTag("start-submit").assertIsEnabled()
            tap("start-submit")
            composeRule.awaitUntil { started.get() == ANSWERED_ID }

            val request = StartRequest.parseFrom(postsTo(server, START_PATH).single().body)
            assertEquals("B", request.host)
            assertEquals("/work", request.dir)
            assertEquals(PROMPT, request.prompt)
        }
    }

    @Test
    fun directStartPostsFolderPromptAndIdThenReportsTheAnsweredId() {
        FakeOrreryServer().use { server ->
            server.respond(START_PATH, StartResponse.newBuilder().setId(ANSWERED_ID).build())
            startDirectly(server)
            composeRule.awaitUntil { started.get() != null }

            val starts = postsTo(server, START_PATH)
            assertEquals(1, starts.size)
            val request = StartRequest.parseFrom(starts.single().body)
            assertEquals(FULL_FOLDER, request.dir)
            assertEquals("", request.host)
            assertEquals(PROMPT, request.prompt)
            assertEquals("", request.harness)
            assertEquals("", request.model)
            assertTrue(ID_FORM.matches(request.id))
            assertEquals(ANSWERED_ID, started.get())
        }
    }

    @Test
    fun aRefusedStartShowsItsSentenceAndKeepsThePromptAndTheFolder() {
        FakeOrreryServer().use { server ->
            server.fail(START_PATH, Code.FAILED_PRECONDITION, "server text")
            startDirectly(server)
            composeRule.awaitUntil { errorShown() }

            composeRule.onNodeWithTag("picker-error").assertTextEquals(START_FAILED)
            assertEquals(PROMPT, fieldText("picker-text"))
            assertEquals(FULL_FOLDER, fieldText("start-dir"))
            assertEquals(null, started.get())
        }
    }

    @Test
    fun aRefusedStartRetriedPostsTheSameId() {
        FakeOrreryServer().use { server ->
            server.fail(START_PATH, Code.FAILED_PRECONDITION, "the folder is not stamped")
            startDirectly(server)
            composeRule.awaitUntil { errorShown() }
            tap("start-submit")
            composeRule.awaitUntil { startIds(server).size == 2 }

            val ids = startIds(server)
            assertTrue(ID_FORM.matches(ids[0]))
            assertEquals(ids[0], ids[1])
        }
    }

    @Test
    fun aDroppedStartRetriedPostsTheSameId() {
        FakeOrreryServer().use { server ->
            val answers = AtomicInteger(0)
            server.route(START_PATH) {
                if (answers.incrementAndGet() == 1) {
                    Reply.Drop
                } else {
                    Reply.Message(StartResponse.newBuilder().setId(ANSWERED_ID).build(), 0L)
                }
            }
            startDirectly(server)
            composeRule.awaitUntil { errorShown() }
            tap("start-submit")
            composeRule.awaitUntil { started.get() != null }

            val ids = startIds(server)
            assertEquals(2, ids.size)
            assertTrue(ID_FORM.matches(ids[0]))
            assertEquals(ids[0], ids[1])
        }
    }

    @Test
    fun aStartAfterAnEditedPromptKeepsTheFormsId() {
        FakeOrreryServer().use { server ->
            server.fail(START_PATH, Code.FAILED_PRECONDITION, "the folder is not stamped")
            startDirectly(server)
            composeRule.awaitUntil { errorShown() }
            composeRule.onNodeWithTag("picker-text").performTextInput(" now")
            tap("start-submit")
            composeRule.awaitUntil { startIds(server).size == 2 }

            val starts = postsTo(server, START_PATH).map { StartRequest.parseFrom(it.body) }
            assertEquals("$PROMPT now", starts[1].prompt)
            assertTrue(ID_FORM.matches(starts[1].id))
            assertEquals(starts[0].id, starts[1].id)
        }
    }

    @Test
    fun aNewFormGetsANewId() {
        FakeOrreryServer().use { server ->
            server.respond(START_PATH, StartResponse.newBuilder().setId(ANSWERED_ID).build())
            val open = mutableStateOf(true)
            composeRule.setContent {
                if (open.value) {
                    PickerPanel(
                        client = OrreryClient(server.baseUrl),
                        onStarted = {
                            started.set(it)
                            open.value = false
                        },
                        onClose = {},
                    )
                }
            }
            fill()
            tap("start-submit")
            composeRule.awaitUntil { started.get() != null }

            open.value = true
            composeRule.awaitUntil { countTagged("picker-text") == 1 }
            fill()
            tap("start-submit")
            composeRule.awaitUntil { startIds(server).size == 2 }

            val ids = startIds(server)
            assertTrue(ID_FORM.matches(ids[0]))
            assertTrue(ID_FORM.matches(ids[1]))
            assertNotEquals(ids[0], ids[1])
        }
    }

    @Test
    fun solDaybreakStartsOnlyOnSubmitAndKeepsItsChoiceOnRefusal() {
        FakeOrreryServer().use { server ->
            server.fail(START_PATH, Code.INVALID_ARGUMENT, "unsupported model")
            fillPanel(server)
            tap("start-sol-daybreak")
            composeRule.onNodeWithText("Codex").assertExists()
            assertEquals("gpt-6-sol+daybreak", fieldText("start-model"))
            assertTrue(postsTo(server, START_PATH).isEmpty())
            tap("start-submit")
            composeRule.awaitUntil { errorShown() }
            val request = StartRequest.parseFrom(postsTo(server, START_PATH).single().body)
            assertEquals("codex", request.harness)
            assertEquals("gpt-6-sol+daybreak", request.model)
            assertEquals(request.model, fieldText("start-model"))
            tap("start-harness")
            tap("start-harness:claude")
            assertEquals("", fieldText("start-model"))
            assertEquals(1, startIds(server).size)
        }
    }

    @Test
    fun aStartForAnotherFolderAfterARefusedStartKeepsTheFormsId() {
        FakeOrreryServer().use { server ->
            server.fail(START_PATH, Code.FAILED_PRECONDITION, "the folder is not stamped")
            fillPanel(server)
            composeRule.onNodeWithText("Default").assertExists()
            tap("start-harness")
            tap("start-harness:codex")
            composeRule.onNodeWithTag("start-model").performTextInput("  example-native  ")
            tap("start-submit")
            composeRule.awaitUntil { errorShown() }

            composeRule.onNodeWithText("Codex").assertExists()
            assertEquals("  example-native  ", fieldText("start-model"))
            composeRule.onNodeWithTag("start-dir").performTextReplacement(OTHER_FOLDER)
            tap("start-harness")
            tap("start-harness:claude")
            composeRule.onNodeWithTag("start-model").performTextReplacement(" ")
            tap("start-submit")
            composeRule.awaitUntil { startIds(server).size == 2 }

            val starts = postsTo(server, START_PATH).map { StartRequest.parseFrom(it.body) }
            assertEquals(FULL_FOLDER, starts[0].dir)
            assertEquals("codex", starts[0].harness)
            assertEquals("example-native", starts[0].model)
            assertEquals(OTHER_FOLDER, starts[1].dir)
            assertEquals("claude", starts[1].harness)
            assertEquals("", starts[1].model)
            assertEquals(starts[0].id, starts[1].id)
        }
    }

    @Test
    fun dismissingTheSheetClosesIt() {
        FakeOrreryServer().use { server ->
            setPanel(server)

            dismissSheet()
            composeRule.awaitUntil { closed.get() == 1 }

            assertEquals(1, closed.get())
        }
    }
}
