package io.github.joshsymonds.orrery

import android.content.Context
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolMemberStatus
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolStatus
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolsStatusResponse
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.android.controller.ActivityController

private const val NOW = 1_700_000_000L
private const val PANES_PATH = "/orrery.v1.Panes/List"
private const val EPICS_LIST_PATH = "/orrery.v1.Epics/List"
private const val POOLS_STATUS_PATH = "/orrery.v1.Pools/Status"
private const val POOL = "example-pool"
private const val POOL_HOST = "example-host"
private const val MEMBER = "example-member-1"

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class MainActivityPoolsTest {
    @get:Rule
    val composeRule = mainThreadEmptyComposeRule()

    private lateinit var context: Context
    private lateinit var server: FakeOrreryServer

    /** Every activity a test launched, destroyed after it so no screen keeps composing into the next test. */
    private val launched = mutableListOf<ActivityController<MainActivity>>()

    @Before
    fun pointSettingsAtFakeServer() {
        context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences("orrery-settings", Context.MODE_PRIVATE).edit().clear().commit()
        server = FakeOrreryServer()
        ServerSettings(context).saveServerUrl(server.baseUrl)
        server.respond(
            PANES_PATH,
            PanesListResponse.newBuilder().addPanes(paneProto("%1", "alpha-build")).build(),
        )
        server.respond(EPICS_LIST_PATH, EpicsListResponse.getDefaultInstance())
        server.respond(
            POOLS_STATUS_PATH,
            PoolsStatusResponse.newBuilder()
                .addPools(
                    PoolStatus.newBuilder()
                        .setName(POOL)
                        .setHost(POOL_HOST)
                        .setCap(1)
                        .addMembers(PoolMemberStatus.newBuilder().setName(MEMBER).setState("awake")),
                )
                .build(),
        )
    }

    @After
    fun closeServer() {
        launched.forEach { it.pause().stop().destroy() }
        server.close()
    }

    private fun paneProto(id: String, label: String): PaneProto = PaneProto.newBuilder()
        .setId(id)
        .setHost("example-host")
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd("/home/user/alpha")
        .setCommand("claude")
        .setClaudeSession("synthetic-claude")
        .setState("working")
        .setSummary("Synthetic summary.")
        .setLabel(label)
        .setChanged(NOW - 30)
        .setSeen(NOW - 10)
        .setQuestion("")
        .setQuestionHash("")
        .build()

    private fun launch(): ActivityController<MainActivity> =
        Robolectric.buildActivity(MainActivity::class.java).setup().also { launched += it }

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

    private fun openPools() {
        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        composeRule.tapInboxAction("open-pools")
        awaitNode(hasTestTag("pool:$POOL_HOST:$POOL"))
    }

    @Test
    fun tappingPoolsShowsThePoolsScreen() {
        launch()

        openPools()

        assertEquals(1, server.requests.count { it.rawPath == POOLS_STATUS_PATH })
        assertAbsent(hasTestTag("convo:pane:example-host:%1"))
    }

    @Test
    fun systemBackReturnsFromPoolsToTheList() {
        val controller = launch()
        openPools()

        controller.get().onBackPressedDispatcher.onBackPressed()

        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        assertAbsent(hasTestTag("pool:$POOL_HOST:$POOL"))
    }

    @Test
    fun poolsBackButtonReturnsToTheList() {
        launch()
        openPools()

        composeRule.onNodeWithTag("title-back").performClick()

        awaitNode(hasTestTag("convo:pane:example-host:%1"))
        assertAbsent(hasTestTag("pool:$POOL_HOST:$POOL"))
    }
}
