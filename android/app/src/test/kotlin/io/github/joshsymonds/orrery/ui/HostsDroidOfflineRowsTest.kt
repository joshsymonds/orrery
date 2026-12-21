package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicStep
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry as HostEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStat as HostStatProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.NoticesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * The offline words on Android, on invented hosts and a fixed clock [NOW] that each screen takes as its now parameter. A
 * host heard 180 s before now is offline, one heard 30 s before is live and says nothing of it, and one waiting on its inbox says how many and
 * how old. The hosts view draws each host's words and keeps the meters of a host that is not offline. An inbox on an
 * offline host draws the offline words on the card head and conversation row, without bringing back work rows.
 * After host status lands, check the text, tags, and a state glyph's words and colour through semantics.
 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class HostsDroidOfflineRowsTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val CONTRACTS_LIST = "/orrery.v1.Contracts/List"
        const val DESIGNS_LIST = "/orrery.v1.Designs/List"
        const val NOTICES_LIST = "/orrery.v1.Notices/List"
        const val CONVO_ID = "synthetic-convo"
        const val PANE_ID = "%7"
        const val EPIC_ID = "lighthouse/offline-epic"
        const val STEP_ID = "offline-step"

        // Invented hosts, as the server lists them: the serving host answers, one was heard 30 s ago, one is offline, one is waiting.
        const val SERVING = "example-serving"
        const val RECENT = "example-recent"
        const val OFFLINE_HOST = "example-offline"
        const val WAITING = "example-waiting"

        const val OFFLINE_LAST_HEARD = "offline · last heard 3 min ago"
        const val LAST_HEARD = "last heard"
        const val INBOX_WORDS = "inbox 4 · oldest 2 min"
        const val OFFLINE_GLYPH = "offline"
        const val HOST_OFFLINE = "host-offline"
        const val HOST_INBOX = "host-inbox"
        const val HOST_METERS = "host-meters"
        const val CARD_HEAD = "card-host:$OFFLINE_HOST|/home/user/lighthouse"
        const val CONVO_ROW = "convo:pane:$OFFLINE_HOST:$PANE_ID"
        const val EPIC_ROW = "hung:epic:$EPIC_ID"
        const val STEP_ROW = "step:$STEP_ID"
    }

    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    /** The matcher [matcher] within the row of host [name]. */
    private fun inRow(name: String, matcher: SemanticsMatcher): SemanticsMatcher =
        matcher and hasAnyAncestor(hasTestTag("host-row:$name"))

    /** The nodes under the node tagged [tag] that match [matcher], read from the unmerged tree. */
    private fun under(tag: String, matcher: SemanticsMatcher) =
        composeRule.onAllNodes(matcher and hasAnyAncestor(hasTestTag(tag)), useUnmergedTree = true)

    /** The state colour of each glyph named [word] under the node tagged [tag], on its colour key. */
    private fun glyphColours(tag: String, word: String): List<Color> =
        under(tag, hasContentDescription(word)).fetchSemanticsNodes().mapNotNull { it.config.getOrNull(GlyphColourKey) }

    private fun hostEntry(
        name: String,
        heard: Long,
        inboxQueued: Int = 0,
        inboxOldestAge: Long = 0L,
        waiting: Boolean = false,
        stats: List<HostStatProto> = emptyList(),
    ): HostEntryProto =
        HostEntryProto.newBuilder()
            .setName(name)
            .setLoadPercent(12.0)
            .setMemoryPercent(40.0)
            .setReachable(true)
            .setHeard(heard)
            .setInboxQueued(inboxQueued)
            .setInboxOldestAge(inboxOldestAge)
            .setWaiting(waiting)
            .addAllStats(stats)
            .build()

    /** The Host.Status the server answers: four hosts, in the server's order, heard at their ages before [NOW]. */
    private fun hostStatus(): HostStatusResponse =
        HostStatusResponse.newBuilder()
            .setHost(SERVING)
            .addHosts(hostEntry(SERVING, heard = NOW - 5, stats = listOf(cpu())))
            .addHosts(hostEntry(RECENT, heard = NOW - 30, stats = listOf(cpu())))
            .addHosts(hostEntry(OFFLINE_HOST, heard = NOW - 180))
            .addHosts(
                hostEntry(WAITING, heard = NOW - 5, inboxQueued = 4, inboxOldestAge = 130, waiting = true, stats = listOf(cpu())),
            )
            .build()

    private fun cpu(): HostStatProto =
        HostStatProto.newBuilder().setLabel("cpu").setValue("12%").setPercent(12.0).setLevel("ok").build()

    /** Mounts the hosts view on a client of [server], on the fixed clock. */
    private fun setHosts(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                HostsView(client = client, onBack = {}, now = { NOW })
            }
        }
    }

    @Test
    fun theHostsViewDrawsAHostHeardThreeMinutesAgoAsOfflineWithNoMeters() {
        FakeOrreryServer().use { server ->
            server.respond(HOST_STATUS, hostStatus())
            setHosts(server)
            composeRule.awaitUntil("the hosts are read") { countNodes(hasTestTag("host-row:$WAITING")) == 1 }

            assertEquals(1, countNodes(inRow(OFFLINE_HOST, hasTestTag(HOST_OFFLINE))))
            assertEquals(1, countNodes(inRow(OFFLINE_HOST, hasText(OFFLINE_LAST_HEARD))))
            assertEquals("an offline host shows no meters", 0, countNodes(inRow(OFFLINE_HOST, hasTestTag(HOST_METERS))))
        }
    }

    @Test
    fun theHostsViewDrawsAHostHeardThirtySecondsAgoAsLiveWithNoWordsAndItsMeters() {
        FakeOrreryServer().use { server ->
            server.respond(HOST_STATUS, hostStatus())
            setHosts(server)
            composeRule.awaitUntil("the hosts are read") { countNodes(hasTestTag("host-row:$WAITING")) == 1 }

            assertEquals("a live host says nothing of its hearing", 0, countNodes(inRow(RECENT, hasText(LAST_HEARD, substring = true))))
            assertEquals("a live host is not offline", 0, countNodes(inRow(RECENT, hasTestTag(HOST_OFFLINE))))
            assertEquals("a live host keeps its meters", 1, countNodes(inRow(RECENT, hasTestTag(HOST_METERS))))
            assertEquals("a live host draws the meter its stats carry", 1, countNodes(inRow(RECENT, hasTestTag("meter:cpu"))))
        }
    }

    @Test
    fun theHostsViewDrawsAWaitingHostsInboxWords() {
        FakeOrreryServer().use { server ->
            server.respond(HOST_STATUS, hostStatus())
            setHosts(server)
            composeRule.awaitUntil("the hosts are read") { countNodes(hasTestTag("host-row:$WAITING")) == 1 }

            assertEquals(1, countNodes(inRow(WAITING, hasText(INBOX_WORDS))))
            assertEquals(1, countNodes(inRow(WAITING, hasTestTag(HOST_INBOX))))
            assertEquals("a waiting host that answers keeps its meters", 1, countNodes(inRow(WAITING, hasTestTag(HOST_METERS))))
        }
    }

    /** One working conversation on the offline host, which is not flagged: the host is offline by when it was last heard. */
    private fun offlinePane(): PaneProto =
        PaneProto.newBuilder()
            .setId(PANE_ID)
            .setHost(OFFLINE_HOST)
            .setSession("example-session")
            .setWindow(1)
            .setPane(2)
            .setCwd("/home/user/lighthouse")
            .setCommand("claude")
            .setClaudeSession("synthetic-claude")
            .setOrreryId(CONVO_ID)
            .setState("working")
            .setLabel("Lamp dimmer")
            .setChanged(NOW - 120)
            .setSeen(0L)
            .build()

    /** A live epic on the offline host, with one running step on it, steered by no conversation drawn in the inbox. */
    private fun offlineEpic(): Epic =
        Epic.newBuilder()
            .setId(EPIC_ID)
            .setRepository("lighthouse")
            .setSlug("offline-epic")
            .setChanged(NOW - 30)
            .setLive(true)
            .setSource("orreryd")
            .setHost(OFFLINE_HOST)
            .addRunningSteps(
                EpicStep.newBuilder()
                    .setId(STEP_ID)
                    .setTask("synthetic-task")
                    .setAgent("synthetic-agent")
                    .setStatus("working")
                    .setStarted(NOW - 60)
                    .setDoing("Synthetic work.")
                    .setHost(OFFLINE_HOST)
                    .build(),
            )
            .build()

    /** Draw the row before its host status arrives, then deliver the hosts on the next refresh. */
    private fun showInboxRow(server: FakeOrreryServer, tag: String, host: String = OFFLINE_HOST) {
        val pane = offlinePane().toBuilder().setHost(host)
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(SERVING).build())
        server.respond(PANES_LIST, PanesListResponse.newBuilder().addPanes(pane).build())
        server.respond(LIST_HEADLESS, ListHeadlessResponse.getDefaultInstance())
        server.respond(SESSIONS_LIST, ListResponse.getDefaultInstance())
        server.respond(EPICS_LIST, EpicsListResponse.newBuilder().addEpics(offlineEpic()).build())
        server.respond(CONTRACTS_LIST, ContractsListResponse.getDefaultInstance())
        server.respond(DESIGNS_LIST, DesignsListResponse.getDefaultInstance())
        server.respond(NOTICES_LIST, NoticesListResponse.getDefaultInstance())

        val state = PaneListState()
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme {
                PaneListScreen(
                    client = client,
                    onOpenPane = {},
                    onStartedSession = {},
                    onOpenSettings = {},
                    now = { NOW },
                    state = state,
                )
            }
        }
        composeRule.awaitExactlyOne(hasTestTag(tag))
        composeRule.awaitUntil("the inbox applied the initial host response") { state.held?.host == SERVING }

        server.respond(HOST_STATUS, hostStatus())
        composeRule.mainClock.advanceTimeBy(TICK_MILLIS, ignoreFrameDuration = true)
        composeRule.awaitUntil("the inbox applied status for $host") {
            state.held?.hosts?.any { it.name == host } == true
        }
        composeRule.onAllNodes(hasTestTag(tag)).assertCountEquals(1)
    }

    @Test
    fun aBusyHostsQueueDoesNotCrowdOutTheDirectory() {
        FakeOrreryServer().use { server ->
            showInboxRow(server, "card-host:$WAITING|/home/user/lighthouse", WAITING)
            assertEquals(1, countNodes(hasText("lighthouse")))
            assertEquals(1, countNodes(hasText(WAITING)))
            assertEquals(0, countNodes(hasTestTag(HOST_INBOX)))
        }
    }

    @Test
    fun aCardHeadOnAnOfflineHostDrawsTheOfflineLastHeardWords() {
        FakeOrreryServer().use { server ->
            showInboxRow(server, CARD_HEAD)
            under(CARD_HEAD, hasTestTag(HOST_OFFLINE)).assertCountEquals(1)
            under(CARD_HEAD, hasText(OFFLINE_LAST_HEARD)).assertCountEquals(1)
        }
    }

    @Test
    fun aConversationRowOnAnOfflineHostDrawsOfflineAndTheLastHeardLine() {
        FakeOrreryServer().use { server ->
            showInboxRow(server, CONVO_ROW)
            assertEquals(listOf(OrreryTokens.Ink.three), glyphColours(CONVO_ROW, OFFLINE_GLYPH))
            under(CONVO_ROW, hasContentDescription("stopped")).assertCountEquals(0)
            under(CONVO_ROW, hasText(OFFLINE_LAST_HEARD)).assertCountEquals(1)
        }
    }

    @Test
    fun anOfflineHostDoesNotReintroduceWorkRows() {
        FakeOrreryServer().use { server ->
            showInboxRow(server, CONVO_ROW)
            composeRule.onAllNodes(hasTestTag(EPIC_ROW)).assertCountEquals(0)
            composeRule.onAllNodes(hasTestTag(STEP_ROW)).assertCountEquals(0)
        }
    }
}
