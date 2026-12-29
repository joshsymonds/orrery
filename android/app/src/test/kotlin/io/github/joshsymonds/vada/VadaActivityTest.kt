package io.github.joshsymonds.vada

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTextReplacement
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.vada.api.FakeVadaServer
import io.github.joshsymonds.vada.api.RecordedRequest
import io.github.joshsymonds.vada.api.Reply
import io.github.joshsymonds.vada.api.StreamEnd
import io.github.joshsymonds.vada.gen.vada.v1.ConversationState
import io.github.joshsymonds.vada.gen.vada.v1.HeadlessSession
import io.github.joshsymonds.vada.gen.vada.v1.HostStatusResponse
import io.github.joshsymonds.vada.gen.vada.v1.ListHeadlessResponse
import io.github.joshsymonds.vada.gen.vada.v1.MarkSeenResponse
import io.github.joshsymonds.vada.gen.vada.v1.Pane as PaneProto
import io.github.joshsymonds.vada.gen.vada.v1.PanesListResponse
import io.github.joshsymonds.vada.gen.vada.v1.SessionsWatchConversationRequest
import io.github.joshsymonds.vada.gen.vada.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.vada.gen.vada.v1.StartRequest
import io.github.joshsymonds.vada.gen.vada.v1.StartResponse
import io.github.joshsymonds.vada.push.VadaPushService
import io.github.joshsymonds.vada.push.PushNotifier
import io.github.joshsymonds.vada.ui.PrimaryAction
import io.github.joshsymonds.vada.push.PushPreferences
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.android.controller.ActivityController
import java.nio.ByteBuffer

private const val NOW = 1_700_000_000L
private const val PANES_PATH = "/vada.v1.Panes/List"
private const val SEEN_PATH = "/vada.v1.Panes/MarkSeen"
private const val HEADLESS_PATH = "/vada.v1.Sessions/ListHeadless"
private const val WATCH_PATH = "/vada.v1.Sessions/WatchConversation"
private const val PROPOSE_PATH = "/vada.v1.Picker/Propose"
private const val START_PATH = "/vada.v1.Control/Start"
private const val PUSH_EVENT_ACTION = "org.unifiedpush.android.connector.PUSH_EVENT"
private const val SESSION_ALPHA = "0123456789abcdef0123456789abcdef"
private const val SESSION_BETA = "fedcba9876543210fedcba9876543210"
private const val SESSION_STARTED = "aabbccddeeff00112233445566778899"
private const val SESSION_ENDED = "11111111111111111111111111111111"
private const val HOST_STATUS = "/vada.v1.Host/Status"
private const val WELCOME_QUESTION = "Which Vada server should this phone talk to?"
private const val ADDRESS_PLACEHOLDER = "https://host.your-tailnet.ts.net"
private const val NO_ANSWER = "No answer from that address. Nothing was changed."
private val ID_FORM = Regex("^[0-9a-f]{32}$")
private const val ENVELOPE_HEADER_BYTES = 5

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class VadaActivityTest {
    @get:Rule
    val composeRule = mainThreadEmptyComposeRule()

    private lateinit var context: Context
    private lateinit var server: FakeVadaServer

    /** Every activity a test launched, destroyed after it so no screen keeps composing into the next test. */
    private val launched = mutableListOf<ActivityController<VadaActivity>>()

    @Before
    fun pointSettingsAtFakeServer() {
        context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences("vada-settings", Context.MODE_PRIVATE).edit().clear().commit()
        server = FakeVadaServer()
        ServerSettings(context).saveServerUrl(server.baseUrl)
        server.respond(PANES_PATH, panesProto("%1" to "alpha-build", "%2" to "alpha-review"))
        server.respond(SEEN_PATH, MarkSeenResponse.getDefaultInstance())
    }

    @After
    fun closeServer() {
        launched.forEach { it.pause().stop().destroy() }
        server.close()
    }

    private fun paneProto(
        id: String,
        label: String,
        cwd: String = "/home/user/alpha",
        state: String = "working",
    ): PaneProto = PaneProto.newBuilder()
        .setId(id)
        .setHost("example-host")
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd(cwd)
        .setCommand("claude")
        .setClaudeSession("synthetic-claude")
        .setState(state)
        .setSummary("Synthetic summary.")
        .setLabel(label)
        .setChanged(NOW - 30)
        .setSeen(NOW - 10)
        .setQuestion("")
        .setQuestionHash("")
        .build()

    private fun panesOf(vararg panes: PaneProto): PanesListResponse =
        PanesListResponse.newBuilder().addAllPanes(panes.toList()).build()

    private fun panesProto(vararg panes: Pair<String, String>): PanesListResponse =
        panesOf(*panes.map { (id, label) -> paneProto(id, label) }.toTypedArray())

    /** The header of the open pane, by its label. */
    private fun titled(label: String): SemanticsMatcher = hasTestTag("head-text").and(hasText(label))

    /** A headless session as the list and the watch stream report it. */
    private fun headlessSession(id: String, label: String, state: String = "working", ended: Boolean = false): HeadlessSession =
        HeadlessSession.newBuilder()
            .setId(id)
            .setDir("/home/user/alpha")
            .setLabel(label)
            .setState(state)
            .setChanged(NOW - 30)
            .setSeen(NOW - 10)
            .setEnded(ended)
            .build()

    /** Lists [sessions] as the headless sessions, and streams each one's state when its screen opens. */
    private fun serveSessions(vararg sessions: HeadlessSession) {
        server.respond(
            HEADLESS_PATH,
            ListHeadlessResponse.newBuilder().addAllSessions(sessions.toList()).build(),
        )
        server.route(WATCH_PATH) { request ->
            val session = sessions.firstOrNull { it.id == watchedId(request) }
            if (session == null) {
                Reply.Failure(Code.NOT_FOUND, "", 0L)
            } else {
                Reply.Stream(listOf(stateDelta(session)), StreamEnd.Open)
            }
        }
    }

    private fun stateDelta(session: HeadlessSession): SessionsWatchConversationResponse =
        SessionsWatchConversationResponse.newBuilder()
            .setTranscript(session.id)
            .setSeq(1L)
            .setState(
                ConversationState.newBuilder()
                    .setOrigin("synthetic origin")
                    .setSession(session),
            )
            .build()

    /** The id a watch request names: its enveloped body, one flag byte, a big-endian length, then the payload. */
    private fun watchedId(request: RecordedRequest): String {
        val length = ByteBuffer.wrap(request.body, 1, 4).int
        return SessionsWatchConversationRequest.parseFrom(
            request.body.copyOfRange(ENVELOPE_HEADER_BYTES, ENVELOPE_HEADER_BYTES + length),
        ).id
    }

    private fun launch(extraPane: String? = null, extraSession: String? = null): ActivityController<VadaActivity> {
        val intent = Intent(context, VadaActivity::class.java)
        if (extraPane != null) {
            intent.putExtra(PushNotifier.EXTRA_PANE, extraPane)
        }
        if (extraSession != null) {
            intent.putExtra(PushNotifier.EXTRA_SESSION, extraSession)
        }
        return Robolectric.buildActivity(VadaActivity::class.java, intent).setup().also { launched += it }
    }

    private fun awaitNode(matcher: SemanticsMatcher) {
        composeRule.awaitUntil {
            composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
    }

    private fun assertAbsent(matcher: SemanticsMatcher) {
        assertTrue(
            "expected no node matching $matcher",
            composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().isEmpty(),
        )
    }

    @Test
    fun launchListsTheFakePanes() {
        launch()

        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.onNodeWithText("alpha-build").assertExists()
        composeRule.onNodeWithText("alpha-review").assertExists()
    }

    @Test
    fun tappingARowShowsThatPanesScreen() {
        launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))

        composeRule.onNodeWithTag("convo:pane:example-host:%1").performClick()

        awaitNode(titled("alpha-build"))
        assertAbsent(hasTestTag("convo:pane:example-host:%2"))
    }

    @Test
    fun backReturnsFromAPaneToTheList() {
        val controller = launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.onNodeWithTag("convo:pane:example-host:%1").performClick()
        awaitNode(titled("alpha-build"))

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag("convo:pane:example-host:%2"))
        assertAbsent(hasTestTag("head-text"))
    }

    @Test
    fun backArrowReturnsFromAPaneToTheList() {
        launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.onNodeWithTag("convo:pane:example-host:%1").performClick()
        awaitNode(hasTestTag("head-back"))

        composeRule.onNodeWithTag("head-back").performClick()

        awaitNode(hasTestTag("convo:pane:example-host:%2"))
        assertAbsent(hasTestTag("head-text"))
    }

    @Test
    fun theChosenChipSurvivesOpeningAConversation() {
        server.respond(
            PANES_PATH,
            panesOf(paneProto("%1", "alpha-build", state = "waiting"), paneProto("%2", "alpha-review")),
        )
        val controller = launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.onNodeWithTag("chip-waiting").performClick()
        assertAbsent(hasTestTag("convo:pane:example-host:%2"))
        composeRule.onNodeWithTag("convo:pane:example-host:%1").performClick()
        awaitNode(titled("alpha-build"))

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        assertAbsent(hasTestTag("convo:pane:example-host:%2"))
    }

    @Test
    fun foldedProjectSurvivesOpeningAConversation() {
        server.respond(
            PANES_PATH,
            panesOf(paneProto("%1", "alpha-build"), paneProto("%2", "beta-deploy", cwd = "/home/user/beta")),
        )
        val controller = launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.onNodeWithTag("fold:example-host|/home/user/alpha").performClick()
        assertAbsent(hasTestTag("convo:pane:example-host:%1"))
        composeRule.onNodeWithTag("convo:pane:example-host:%2").performClick()
        awaitNode(titled("beta-deploy"))

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag("convo:pane:example-host:%2"))
        assertAbsent(hasTestTag("convo:pane:example-host:%1"))
    }

    @Test
    fun theOpenedEndedLineSurvivesOpeningAConversation() {
        serveSessions(headlessSession(SESSION_ENDED, "ended-build", state = "stopped", ended = true))
        val controller = launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.onNodeWithTag("ended:|/home/user/alpha").performClick()
        awaitNode(hasTestTag("convo:session:$SESSION_ENDED"))
        composeRule.onNodeWithTag("convo:pane:example-host:%1").performClick()
        awaitNode(titled("alpha-build"))

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        awaitNode(hasTestTag("convo:session:$SESSION_ENDED"))
    }

    /** The Welcome page's title row: its one crumb, Welcome, and no Back. */
    private val welcomeTitle: SemanticsMatcher = hasTestTag("crumb:0").and(hasText("Welcome"))

    /** Forgets the saved address, so the app has none, as on a first run. */
    private fun forgetTheServer() {
        context.getSharedPreferences("vada-settings", Context.MODE_PRIVATE).edit().clear().commit()
    }

    @Test
    fun firstRunShowsOnlyTheWelcomePageAndConnectWaitsForAnAddress() {
        forgetTheServer()
        launch()

        awaitNode(welcomeTitle)
        assertAbsent(hasTestTag("title-back"))
        awaitNode(hasText(WELCOME_QUESTION))
        awaitNode(hasText(ADDRESS_PLACEHOLDER))
        composeRule.onNodeWithText("Connect").assertIsNotEnabled()
        composeRule.onNodeWithText("Connect").assert(SemanticsMatcher.expectValue(PrimaryAction, true))
        assertAbsent(hasText("Settings"))
        assertAbsent(hasTestTag("convo:pane:example-host:%1"))
        assertEquals(0, server.requests.size)

        composeRule.onNodeWithTag("server-address").performTextReplacement(server.baseUrl)

        composeRule.onNodeWithText("Connect").assertIsEnabled()
    }

    @Test
    fun systemBackLeavesTheAppOnWelcome() {
        forgetTheServer()
        val controller = launch()
        awaitNode(hasText(WELCOME_QUESTION))

        controller.get().onBackPressedDispatcher.onBackPressed()

        assertTrue(controller.get().isFinishing)
    }

    @Test
    fun connectSavesAnAnsweringAddressStartsPushSetupAndOpensThePanes() {
        forgetTheServer()
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost("halyard").build())
        launch()
        awaitNode(hasText(WELCOME_QUESTION))
        // Launch's push setup records that no distributor answers; clear that, so only Connect's setup sets it again.
        PushPreferences(context).distributorMissing = false

        composeRule.onNodeWithTag("server-address").performTextReplacement(server.baseUrl)
        composeRule.onNodeWithText("Connect").performClick()

        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        assertAbsent(hasText(WELCOME_QUESTION))
        assertEquals(server.baseUrl, ServerSettings(context).serverUrl)
        assertTrue(PushPreferences(context).distributorMissing)
    }

    @Test
    fun connectWithAnAddressThatDoesNotAnswerStaysOnWelcomeAndSaysSo() {
        forgetTheServer()
        server.fail(HOST_STATUS, Code.UNAVAILABLE)
        launch()
        awaitNode(hasText(WELCOME_QUESTION))

        composeRule.onNodeWithTag("server-address").performTextReplacement(server.baseUrl)
        composeRule.onNodeWithText("Connect").performClick()

        awaitNode(hasText(NO_ANSWER))
        awaitNode(hasTestTag("server-address").and(SemanticsMatcher.keyIsDefined(SemanticsProperties.Error)))
        awaitNode(hasText(WELCOME_QUESTION))
        assertFalse(ServerSettings(context).hasServer)
        assertAbsent(hasTestTag("convo:pane:example-host:%1"))
    }

    @Test
    fun connectWithNoServerAndAPaneExtraOpensThatPaneOnceAnAddressAnswers() {
        forgetTheServer()
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost("halyard").build())
        launch(extraPane = "%2")

        awaitNode(hasText(WELCOME_QUESTION))
        composeRule.onNodeWithTag("server-address").performTextReplacement(server.baseUrl)
        composeRule.onNodeWithText("Connect").performClick()

        awaitNode(titled("alpha-review"))
        assertAbsent(hasText(WELCOME_QUESTION))
    }

    @Test
    fun launchWithPaneExtraOpensThatPane() {
        launch(extraPane = "%2")

        awaitNode(titled("alpha-review"))
    }

    @Test
    fun newIntentWithAnotherPaneSwitchesToIt() {
        val controller = launch(extraPane = "%1")
        awaitNode(titled("alpha-build"))

        val next = Intent(context, VadaActivity::class.java).putExtra(PushNotifier.EXTRA_PANE, "%2")
        controller.newIntent(next)

        awaitNode(titled("alpha-review"))
        assertAbsent(titled("alpha-build"))
    }

    @Test
    fun launchWithSessionExtraOpensThatSession() {
        serveSessions(headlessSession(SESSION_ALPHA, "alpha-session"))

        launch(extraSession = SESSION_ALPHA)

        awaitNode(titled("alpha-session"))
    }

    @Test
    fun newIntentWithAnotherSessionSwitchesToIt() {
        serveSessions(
            headlessSession(SESSION_ALPHA, "alpha-session"),
            headlessSession(SESSION_BETA, "beta-session"),
        )
        val controller = launch(extraSession = SESSION_ALPHA)
        awaitNode(titled("alpha-session"))

        val next = Intent(context, VadaActivity::class.java).putExtra(PushNotifier.EXTRA_SESSION, SESSION_BETA)
        controller.newIntent(next)

        awaitNode(titled("beta-session"))
        assertAbsent(titled("alpha-session"))
    }

    @Test
    fun switchingShippersUsesTheSelectedThreadAndBackReturnsToTheInbox() {
        server.respond(PANES_PATH, panesProto())
        fun shipper(id: String, dir: String, repo: String, status: String) =
            headlessSession(id, "Same label", "idle").toBuilder().setServiceRole("shipper")
                .setHost("machine").setDir(dir).setRepositoryId(repo).setRoleStatus(status).build()
        serveSessions(shipper(SESSION_ALPHA, "/a/project", "left", "Held"),
            shipper(SESSION_BETA, "/b/project", "right", "Idle"))
        val activity = launch()
        awaitNode(hasTestTag("convo:session:$SESSION_ALPHA"))
        composeRule.onNodeWithTag("convo:session:$SESSION_ALPHA").performClick()
        awaitNode(hasText("/a/project · machine"))
        composeRule.onNodeWithTag("switch-repo").performClick()
        composeRule.onNodeWithTag("switch:$SESSION_BETA").performSemanticsAction(SemanticsActions.OnClick)
        awaitNode(hasText("/b/project · machine"))
        awaitNode(hasText("Idle"))
        assertAbsent(hasText("Held"))
        assertEquals("Shipper · /b/project · machine · Vada", activity.get().title)
        assertEquals(listOf(SESSION_ALPHA, SESSION_BETA), server.requests.filter { it.rawPath == WATCH_PATH }.map(::watchedId))
        composeRule.onNodeWithTag("head-back").performClick()
        awaitNode(hasTestTag("convo:session:$SESSION_ALPHA"))
    }

    @Test
    fun tappingAHeadlessRowOpensItsSession() {
        serveSessions(headlessSession(SESSION_ALPHA, "alpha-session"))
        launch()
        awaitNode(hasTestTag("convo:session:$SESSION_ALPHA"))

        composeRule.onNodeWithTag("convo:session:$SESSION_ALPHA").performClick()

        awaitNode(titled("alpha-session"))
        assertAbsent(hasTestTag("convo:pane:example-host:%1"))
    }

    @Test
    fun startingFromTheStarterOpensTheSessionItStarts() {
        serveSessions(headlessSession(SESSION_STARTED, "started-session").toBuilder()
            .setHost("other-host").setPlacementReason("Configured default").build())
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost("example-host").build())
        server.respond(START_PATH, StartResponse.newBuilder().setId(SESSION_STARTED).build())
        launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))

        composeRule.onNodeWithTag("picker-new").performClick()
        composeRule.onNodeWithTag("picker-text").performTextInput("fix the test")
        composeRule.onNodeWithTag("start-dir").performTextInput("/home/user/alpha")
        composeRule.onNodeWithTag("start-submit").performSemanticsAction(SemanticsActions.OnClick)

        awaitNode(titled("started-session"))
        awaitNode(hasText("other-host · Configured default"))
        assertTrue(server.requests.none { it.rawPath == PROPOSE_PATH })
        assertTrue(server.requests.any { it.rawPath == WATCH_PATH && watchedId(it) == SESSION_STARTED })
        val starts = server.requests.filter { it.rawPath == START_PATH }
        assertEquals(1, starts.size)
        val request = StartRequest.parseFrom(starts.single().body)
        assertEquals("", request.host)
        assertEquals("/home/user/alpha", request.dir)
        assertTrue(ID_FORM.matches(request.id))
    }

    @Test
    fun recreatingTheActivityKeepsTheChosenSessionAndWindowTitle() {
        serveSessions(headlessSession(SESSION_ALPHA, "alpha-session"))
        val controller = launch()
        awaitNode(hasTestTag("convo:session:$SESSION_ALPHA"))
        composeRule.onNodeWithTag("convo:session:$SESSION_ALPHA").performClick()
        awaitNode(titled("alpha-session"))
        assertEquals("alpha-session · Vada", controller.get().title)

        controller.recreate()

        awaitNode(titled("alpha-session"))
        assertEquals("alpha-session · Vada", controller.get().title)
        controller.get().onBackPressedDispatcher.onBackPressed()
        awaitNode(hasTestTag("convo:session:$SESSION_ALPHA"))
        composeRule.awaitUntil { controller.get().title == context.getString(R.string.app_name) }
    }

    @Test
    fun rotatingKeepsTheOpenSession() {
        serveSessions(headlessSession(SESSION_ALPHA, "alpha-session"))
        val controller = launch()
        awaitNode(hasTestTag("convo:session:$SESSION_ALPHA"))
        composeRule.onNodeWithTag("convo:session:$SESSION_ALPHA").performClick()
        awaitNode(titled("alpha-session"))
        val activity = controller.get()

        for (orientation in listOf(Configuration.ORIENTATION_LANDSCAPE, Configuration.ORIENTATION_PORTRAIT)) {
            val turned = Configuration(activity.resources.configuration).apply {
                this.orientation = orientation
                val width = screenWidthDp
                screenWidthDp = screenHeightDp
                screenHeightDp = width
            }
            controller.configurationChange(turned)

            assertSame(activity, controller.get())
            awaitNode(titled("alpha-session"))
            assertAbsent(hasTestTag("convo:pane:example-host:%1"))
        }
    }

    @Test
    fun backReturnsFromASessionToTheList() {
        serveSessions(headlessSession(SESSION_ALPHA, "alpha-session"))
        val controller = launch()
        awaitNode(hasTestTag("convo:session:$SESSION_ALPHA"))
        composeRule.onNodeWithTag("convo:session:$SESSION_ALPHA").performClick()
        awaitNode(titled("alpha-session"))

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        assertAbsent(hasTestTag("head-text"))
    }

    @Test
    fun settingsBackReturnsToTheListWithoutSaving() {
        val controller = launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.tapInboxAction("open-settings")
        awaitNode(hasTestTag("server-address"))

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag("convo:pane:example-host:%1"))
    }

    @Test
    fun settingsTitleBackReturnsToTheListWithoutSaving() {
        launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.tapInboxAction("open-settings")
        awaitNode(hasTestTag("server-address"))

        composeRule.onNodeWithTag("title-back").performClick()

        awaitNode(hasTestTag("convo:pane:example-host:%1"))
    }

    @Test
    fun settingsFontLicenceBackReturnsToSettingsNotTheList() {
        val controller = launch()
        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.tapInboxAction("open-settings")
        awaitNode(hasTestTag("server-address"))
        composeRule.onNodeWithText("Font licence").performClick()
        awaitNode(hasText("Copyright (c) 2022, subframe7536", substring = true))

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag("server-address"))
        assertAbsent(hasTestTag("convo:pane:example-host:%1"))
    }

    @Test
    fun settingsSaveReloadsTheListFromTheNewAddress() {
        val second = FakeVadaServer()
        try {
            second.respond(PANES_PATH, panesProto("%9" to "beta-deploy"))
            launch()
            awaitNode(hasTestTag("convo:pane:example-host:%1"))

            composeRule.tapInboxAction("open-settings")
            awaitNode(hasTestTag("server-address"))
            composeRule.onNodeWithTag("server-address").performTextReplacement(second.baseUrl)
            composeRule.onNodeWithText("Save").performClick()

            awaitNode(hasTestTag("convo:pane:example-host:%9"))
            assertAbsent(hasTestTag("convo:pane:example-host:%1"))
            assertEquals(1, second.requests.count { it.rawPath == PANES_PATH })
            assertEquals(ServerSettings(context).serverUrl, second.baseUrl)
        } finally {
            second.close()
        }
    }

    @Test
    fun launchRequestsPostNotifications() {
        val controller = launch()

        val request = shadowOf(controller.get()).lastRequestedPermission
        assertNotNull("expected a permission request at launch", request)
        assertEquals(listOf(Manifest.permission.POST_NOTIFICATIONS), request.requestedPermissions.toList())
    }

    @Test
    fun pushEventResolvesToTheNonExportedPushService() {
        val packageManager = context.packageManager
        val intent = Intent(PUSH_EVENT_ACTION).setPackage(context.packageName)

        val services = packageManager.queryIntentServices(intent, 0)

        assertEquals(1, services.size)
        val service = services.single().serviceInfo
        assertEquals(VadaPushService::class.java.name, service.name)
        assertFalse(service.exported)
    }

    @Test
    fun vadaLaunchesDirectlyIntoTheSingleTopActivity() {
        assertEquals("io.github.joshsymonds.vada", context.packageName)
        val launcher = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER).setPackage(context.packageName)
        val info = context.packageManager.queryIntentActivities(launcher, 0).single().activityInfo

        assertEquals(VadaActivity::class.java.name, info.name)
        assertTrue(info.exported)
        assertEquals(ActivityInfo.LAUNCH_SINGLE_TOP, info.launchMode)
    }
}
