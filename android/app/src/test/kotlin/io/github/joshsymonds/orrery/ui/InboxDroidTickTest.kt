package io.github.joshsymonds.orrery.ui

import android.content.Context
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.api.AlertBook
import io.github.joshsymonds.orrery.api.DeviceIdentity
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.LiveStreams
import io.github.joshsymonds.orrery.api.LocalLiveStreams
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Session as SessionProto
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.push.PushNotifier
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * Invented tmux panes, each bound to a Claude session, served through FakeOrreryServer on a fake clock that stands still:
 * each check moves it by hand. The inbox is started and stopped by hand through HandLifecycleOwner. A tick is TICK_MILLIS
 * of the fake clock. A tick reads Host.Status and no row list; a row list is read again only when the live streams cause
 * it, as the last test does when the app comes to the front. The checks are the calls the server received and Compose
 * semantics: the moving flag on a row and no toast at the foot.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class InboxDroidTickTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val ALPHA = "/home/user/alpha"
        const val BETA = "/home/user/beta"
        const val HOST = "example-host"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
        const val LIST_HEADLESS = "/orrery.v1.Sessions/ListHeadless"
        const val EPICS_LIST = "/orrery.v1.Epics/List"
        const val CONTRACTS_LIST = "/orrery.v1.Contracts/List"
        const val HOST_STATUS = "/orrery.v1.Host/Status"
        const val INBOX_LIST = "/orrery.v1.Inbox/List"
        const val ACCOUNTS_LIST = "/orrery.v1.Accounts/List"
        const val ROUTES_GET = "/orrery.v1.Routes/Get"
        const val USAGE_READINGS = "/orrery.v1.Usage/Readings"
        const val USAGE_SPEND = "/orrery.v1.Usage/Spend"
        const val DEVICE_PREFERENCES = "orrery-device"
        const val ALPHA_TAG = "project:$HOST|$ALPHA"
        const val BETA_TAG = "project:$HOST|$BETA"
        const val MOVING_PANE = "%1"
        const val STAYING_PANE = "%2"
        const val MOVING_ID = "10000000000000000000000000000001"
        const val STAYING_ID = "10000000000000000000000000000002"
        const val MOVING_TAG = "convo:pane:$HOST:$MOVING_PANE"
        const val STAYING_TAG = "convo:pane:$HOST:$STAYING_PANE"
        const val ARCHIVE_TOAST = "archive-toast"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val moving: SemanticsMatcher = SemanticsMatcher.expectValue(Moving, true)

    private fun tmuxPane(id: String, orreryId: String, cwd: String): PaneProto = PaneProto.newBuilder()
        .setId(id)
        .setHost(HOST)
        .setSession("example-session")
        .setWindow(1)
        .setPane(0)
        .setCwd(cwd)
        .setCommand("claude")
        .setState("working")
        .setSummary("Synthetic summary.")
        .setLabel("label-$id")
        .setChanged(NOW - 60)
        .setSeen(NOW - 60)
        .setQuestion("")
        .setQuestionHash("")
        .setNewestReply(NOW - 60)
        .setOrreryId(orreryId)
        .setClaudeSession("synthetic-claude-$id")
        .build()

    /**
     * The moving pane in [movingCwd] and the staying pane in alpha, with their sessions unarchived and unended. The
     * session list answers seq NOW, the seq the live streams resume their events from.
     */
    private fun serve(server: FakeOrreryServer, movingCwd: String) {
        server.respond(HOST_STATUS, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.respond(EPICS_LIST, EpicsListResponse.getDefaultInstance())
        server.respond(CONTRACTS_LIST, ContractsListResponse.getDefaultInstance())
        server.respond(LIST_HEADLESS, ListHeadlessResponse.getDefaultInstance())
        server.respond(
            PANES_LIST,
            PanesListResponse.newBuilder()
                .addPanes(tmuxPane(MOVING_PANE, MOVING_ID, movingCwd))
                .addPanes(tmuxPane(STAYING_PANE, STAYING_ID, ALPHA))
                .build(),
        )
        server.respond(
            SESSIONS_LIST,
            ListResponse.newBuilder()
                .addSessions(SessionProto.newBuilder().setId(MOVING_ID))
                .addSessions(SessionProto.newBuilder().setId(STAYING_ID))
                .setSeq(NOW)
                .build(),
        )
    }

    /** A lifecycle the test starts, already at started, as the activity's is while the inbox shows. */
    private fun startedOwner(): HandLifecycleOwner =
        HandLifecycleOwner().also { it.lifecycle.currentState = Lifecycle.State.STARTED }

    /**
     * Shows the inbox of [client] under [owner], made once outside the composition so a recomposition reads with the same
     * client. With [streams], they are provided, and run while [owner] is started, as the activity runs them.
     */
    private fun setScreen(client: OrreryClient, owner: LifecycleOwner, streams: LiveStreams?) {
        composeRule.setContent {
            CompositionLocalProvider(LocalLifecycleOwner provides owner, LocalLiveStreams provides streams) {
                if (streams != null) {
                    LaunchedEffect(streams, owner) {
                        owner.lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) { streams.run() }
                    }
                }
                PaneListScreen(
                    client = client,
                    onOpenPane = {},
                    onStartedSession = {},
                    onOpenSettings = {},
                    now = { NOW },
                )
            }
        }
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    /**
     * Every call the inbox has made so far, by procedure path. The live streams read the open alerts each time Inbox.Take
     * opens, and the usage band reads the accounts, the routes, the readings and the spend on its own minute while
     * started, so those reads are left out: the inbox's own reads are the rest.
     */
    private fun readsOf(server: FakeOrreryServer): Map<String, Int> =
        server.requests.filter { it.rawPath !in otherReads }.groupingBy { it.rawPath }.eachCount()

    /** The reads the streams and the usage band make on their own, which are not the inbox's row reads. */
    private val otherReads = setOf(INBOX_LIST, ACCOUNTS_LIST, ROUTES_GET, USAGE_READINGS, USAGE_SPEND)

    /** The calls made since [before], by path, leaving out the paths that were not called. */
    private fun readsSince(server: FakeOrreryServer, before: Map<String, Int>): Map<String, Int> {
        val now = readsOf(server)
        return (now.keys + before.keys).associateWith { now.getOrDefault(it, 0) - before.getOrDefault(it, 0) }
            .filterValues { it != 0 }
    }

    /** Lets the main thread and every request it started finish, so the screen has applied what it read. */
    private fun settle() {
        Quiescence.awaitUntil("the screen's work settles", step = { composeRule.waitForIdle() }) {
            Quiescence.inFlight() == null
        }
    }

    /** Applies what the screen has written, then draws one frame, so the composition shows it. */
    private fun drawFrame() {
        Snapshot.sendApplyNotifications()
        composeRule.mainClock.advanceTimeByFrame()
        composeRule.waitForIdle()
    }

    /** Waits until [condition] holds on the drawn screen. The clock stands still, so each check draws a frame first. */
    private fun awaitDrawn(description: String, condition: () -> Boolean) {
        composeRule.awaitUntil(description) {
            drawFrame()
            condition()
        }
    }

    /**
     * Serves the reads, then shows the inbox of [client] under [owner], and waits until the first answer draws the moving
     * row in alpha.
     */
    private fun showFirstAnswer(
        server: FakeOrreryServer,
        owner: LifecycleOwner,
        client: OrreryClient = OrreryClient(server.baseUrl),
        streams: LiveStreams? = null,
    ) {
        serve(server, movingCwd = ALPHA)
        setScreen(client, owner, streams)
        awaitDrawn("the first answer draws the moving row in alpha") {
            countNodes(hasTestTag(MOVING_TAG) and hasAnyAncestor(hasTestTag(ALPHA_TAG))) == 1
        }
        settle()
    }

    @Test
    fun whileStartedOneTickReadsOnlyHostStatus() {
        FakeOrreryServer().use { server ->
            composeRule.mainClock.autoAdvance = false
            showFirstAnswer(server, startedOwner())
            val before = readsOf(server)

            composeRule.mainClock.advanceTimeBy(TICK_MILLIS, ignoreFrameDuration = true)
            composeRule.awaitUntil("the tick reads Host.Status") {
                readsOf(server).getOrDefault(HOST_STATUS, 0) > before.getOrDefault(HOST_STATUS, 0)
            }
            settle()

            assertEquals(
                "one tick reads Host.Status once and no row list",
                mapOf(HOST_STATUS to 1),
                readsSince(server, before),
            )
        }
    }

    @Test
    fun aRowThatMovesOnAHolderReadShowsTheMovingFlagAndNoToast() {
        FakeOrreryServer().use { server ->
            composeRule.mainClock.autoAdvance = false
            // The streams are served and stay open, so the only read after the first answer is the one the holder causes.
            FakeInbox(server)
            val identity = identity()
            val client = OrreryClient(server.baseUrl, device = identity)
            val owner = startedOwner()
            val context: Context = ApplicationProvider.getApplicationContext()
            val streams = LiveStreams(client, identity, AlertBook(context) { NOW }, PushNotifier(context))
            showFirstAnswer(server, owner, client, streams)

            // The move comes with no tick: the app coming to the front reads the lists again, through the streams.
            serve(server, movingCwd = BETA)
            composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
            composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.STARTED }
            awaitDrawn("the moved row is drawn in beta") {
                countNodes(hasTestTag(MOVING_TAG) and hasAnyAncestor(hasTestTag(BETA_TAG))) == 1
            }

            assertEquals("the moved row carries the moving flag", 1, countNodes(hasTestTag(MOVING_TAG) and moving))
            assertEquals("the row that stayed carries no moving flag", 0, countNodes(hasTestTag(STAYING_TAG) and moving))
            assertEquals("the move drew a toast", 0, countNodes(hasTestTag(ARCHIVE_TOAST)))
            stopped(owner)
        }
    }

    @Test
    fun onceStoppedTheTickStopsAndNoHostStatusIsReadAgain() {
        FakeOrreryServer().use { server ->
            composeRule.mainClock.autoAdvance = false
            val owner = startedOwner()
            showFirstAnswer(server, owner)

            // While started, a tick reads Host.Status, so the quiet that follows a stop is the stop's doing.
            composeRule.mainClock.advanceTimeBy(TICK_MILLIS, ignoreFrameDuration = true)
            composeRule.awaitUntil("the tick reads Host.Status while started") {
                readsOf(server).getOrDefault(HOST_STATUS, 0) == 2
            }
            settle()

            composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
            settle()
            val before = readsOf(server)
            composeRule.mainClock.advanceTimeBy(TICK_MILLIS * 3, ignoreFrameDuration = true)
            settle()

            assertEquals("no Host.Status is read while the inbox is stopped", emptyMap<String, Int>(), readsSince(server, before))
        }
    }

    @Test
    fun theTickStartsAgainWhenTheInboxIsStartedAgain() {
        FakeOrreryServer().use { server ->
            composeRule.mainClock.autoAdvance = false
            val owner = startedOwner()
            showFirstAnswer(server, owner)
            composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
            settle()
            val before = readsOf(server)

            composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.STARTED }
            settle()
            assertEquals("starting again reads nothing at once", emptyMap<String, Int>(), readsSince(server, before))

            composeRule.mainClock.advanceTimeBy(TICK_MILLIS, ignoreFrameDuration = true)
            composeRule.awaitUntil("the tick reads Host.Status again") {
                readsOf(server).getOrDefault(HOST_STATUS, 0) > before.getOrDefault(HOST_STATUS, 0)
            }
            settle()

            assertEquals(
                "the tick reads Host.Status once and no row list",
                mapOf(HOST_STATUS to 1),
                readsSince(server, before),
            )
        }
    }

    /** A device identity of its own, with the preferences cleared, so no test sees another's take cursor. */
    private fun identity(): DeviceIdentity {
        val context: Context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences(DEVICE_PREFERENCES, Context.MODE_PRIVATE).edit().clear().commit()
        return DeviceIdentity(context)
    }

    /** Stops the owner, so the streams it runs close, and waits until the work they started has finished. */
    private fun stopped(owner: HandLifecycleOwner) {
        composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
        composeRule.mainClock.autoAdvance = true
        settle()
    }
}
