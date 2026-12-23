package io.github.joshsymonds.orrery.ui

import android.content.Context
import android.provider.Settings
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsNode
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performSemanticsAction
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.StreamEnd
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.BackgroundTask as BackgroundTaskProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchConversationResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

// The motion of the phone sheet on a pane: it unfolds down from the band under the head, folds back up into it on
// close, switches its body in place, and swaps at once with the animator duration scale at 0. Read through the semantics
// tree alone, on the virtual clock, with the pane invented here.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class PaneMotionTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val PANE_ID = "%7"
        const val TASK_ID = "synthetic-task"
        const val TASK_DESCRIPTION = "Map the synthetic rail"
        const val LINE_TAG = "activity:$TASK_ID"
        const val BODY_TAG = "sheet-body:$TASK_ID"
        const val OTHER_TASK_ID = "synthetic-other-task"
        const val OTHER_LINE_TAG = "activity:$OTHER_TASK_ID"
        const val OTHER_BODY_TAG = "sheet-body:$OTHER_TASK_ID"
        const val REPOSITORY = "/home/user/lighthouse"
        const val PANE_WATCH_PATH = "/orrery.v1.Panes/WatchConversation"
        const val PANES_PATH = "/orrery.v1.Panes/List"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val context: Context = ApplicationProvider.getApplicationContext()

    /** Sets the system's animator duration scale, which the phone sheet reads when the pane is composed. */
    private fun setAnimatorDurationScale(scale: Float) {
        Settings.Global.putFloat(context.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, scale)
    }

    private fun setPane(server: FakeOrreryServer) {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            MaterialTheme { PaneScreen(PANE_ID, host = "", client = client, clock = { NOW }) }
        }
    }

    /** Serves the pane [PANE_ID], streaming a conversation with [tasks] running. */
    private fun servePane(server: FakeOrreryServer, vararg tasks: BackgroundTaskProto = arrayOf(runningTask())) {
        val pane = PaneProto.newBuilder()
            .setId(PANE_ID)
            .setHost("example-host")
            .setCwd(REPOSITORY)
            .setCommand("claude")
            .setState("waiting")
            .setLabel("synthetic pane")
            .setChanged(NOW - 30)
            .setSeen(NOW - 10)
            .build()
        server.respond(PANES_PATH, PanesListResponse.newBuilder().addPanes(pane).build())
        val delta = WatchConversationResponse.newBuilder()
            .setTranscript("synthetic-transcript")
            .setSeq(1L)
            .setState(ConversationState.newBuilder().setOrigin("synthetic origin").setPane(pane).addAllBackground(tasks.toList()))
            .build()
        server.route(PANE_WATCH_PATH) { Reply.Stream(listOf(delta), StreamEnd.Open) }
    }

    /** A sub-agent the conversation has running, which its activity line opens the phone sheet of. */
    private fun runningTask(id: String = TASK_ID): BackgroundTaskProto = BackgroundTaskProto.newBuilder()
        .setId(id)
        .setType("agent")
        .setSubagentType("Explore")
        .setDescription(TASK_DESCRIPTION)
        .setStatus("running")
        .setStarted(NOW - 60)
        .build()

    private fun awaitTag(tag: String) {
        composeRule.awaitUntil("the node tagged $tag") {
            composeRule.onAllNodesWithTag(tag, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
    }

    /**
     * Opens the running task's sheet from its activity line once the line is drawn, then stops the clock: from here on the test
     * moves time only by the virtual clock, and the tap's first frame is the start of the motion.
     */
    private fun openSheetFromItsLine() {
        awaitTag(LINE_TAG)
        composeRule.mainClock.autoAdvance = false
        composeRule.onNodeWithTag(LINE_TAG).performClick()
    }

    /** Advances the clock past the sheet's rise, its delay included, so a rise that began at the last tap has ended. */
    private fun settleSheet() {
        composeRule.mainClock.advanceTimeBy((OrreryTokens.Motion.Delay.rise + Move.RISE.millis).toLong() * 2)
    }

    /** The node tagged [tag] in the unmerged tree, as it is drawn now. */
    private fun node(tag: String): SemanticsNode =
        composeRule.onNodeWithTag(tag, useUnmergedTree = true).fetchSemanticsNode()

    /** The pose the phone sheet's node is at now. */
    private fun sheetPose(): SheetPose = node(PHONE_SHEET_TAG).config[SheetPoseKey]

    /** The alpha the node tagged [tag] is at now: the band's, or a body's. */
    private fun sheetFade(tag: String): Float = node(tag).config[SheetFadeKey]

    /** The virtual clock's time now, in milliseconds. */
    private fun clockNow(): Long = composeRule.mainClock.currentTime

    /** Whether the phone sheet is drawn now. */
    private fun sheetDrawn(): Boolean =
        composeRule.onAllNodesWithTag(PHONE_SHEET_TAG, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()

    /**
     * Advances the virtual clock one frame at a time until it reads [until] or later, calling [atFrame] with the time of each
     * frame that falls before [until]. The frames are the test clock's, and no wall clock is read.
     */
    private fun stepFramesUntil(until: Long, atFrame: (Long) -> Unit = {}) {
        while (clockNow() < until) {
            composeRule.mainClock.advanceTimeByFrame()
            if (clockNow() < until) atFrame(clockNow())
        }
    }

    /**
     * Steps the clock frame by frame from the tap at [opened] until the sheet's alpha leaves 0, and returns the clock's time at
     * that frame. Each frame before it holds the sheet at [SheetPose.FOLDED], transparent, and it must show by the end of its rise.
     */
    private fun stepUntilSheetShows(opened: Long): Long {
        val deadline = opened + OrreryTokens.Motion.Delay.rise + Move.RISE.millis
        var shown = -1L
        while (shown < 0) {
            composeRule.mainClock.advanceTimeByFrame()
            val pose = sheetPose()
            if (pose.alpha > 0f) {
                shown = clockNow()
            } else {
                assertEquals("the sheet is held folded ${clockNow() - opened} ms after the tap", SheetPose.FOLDED, pose)
                assertTrue("the sheet shows by the end of its rise", clockNow() < deadline)
            }
        }
        return shown
    }

    @Test
    fun paneMotionUnfoldsTheSheetDownFromTheBandAndRestsAtFullHeight() {
        setAnimatorDurationScale(1f)
        FakeOrreryServer().use { server ->
            servePane(server)
            setPane(server)
            openSheetFromItsLine()

            composeRule.mainClock.advanceTimeBy(OrreryTokens.Motion.Delay.rise + Move.RISE.millis.toLong() / 2)

            val midway = sheetPose()
            assertTrue("the sheet is part way down its unfold", midway.scaleY > 0.5f && midway.scaleY < 1f)
            assertTrue(
                "the sheet is part way up from its rest place",
                midway.offsetY > SheetPose.FOLDED.offsetY && midway.offsetY < SheetPose.REST.offsetY,
            )
            assertTrue(
                "the sheet's top lies at or below the band's bottom",
                node(PHONE_SHEET_TAG).boundsInRoot.top >= node(SHEET_BAND_TAG).boundsInRoot.bottom,
            )

            composeRule.mainClock.advanceTimeBy(Move.RISE.millis.toLong() + OrreryTokens.Motion.Delay.rise)

            assertEquals("the sheet rests at full height", SheetPose.REST, sheetPose())
            assertEquals("the band is opaque at rest", 1f, sheetFade(SHEET_BAND_TAG), 0f)
        }
    }

    @Test
    fun paneMotionFoldsTheSheetUpIntoTheBandOnClose() {
        setAnimatorDurationScale(1f)
        FakeOrreryServer().use { server ->
            servePane(server)
            setPane(server)
            openSheetFromItsLine()
            settleSheet()
            assertEquals("the sheet rests before it closes", SheetPose.REST, sheetPose())

            composeRule.onNodeWithTag(SHEET_CLOSE_TAG, useUnmergedTree = true).performClick()
            composeRule.mainClock.advanceTimeBy(Move.FOLD.millis.toLong() / 2)

            val midway = sheetPose()
            assertTrue("the sheet is part way folded", midway.scaleY > 0.5f && midway.scaleY < 1f)
            assertEquals("the sheet is still solid half way through its fold", 1f, midway.alpha, 0f)

            composeRule.mainClock.advanceTimeBy(Move.FOLD.millis.toLong())

            composeRule.onAllNodesWithTag(PHONE_SHEET_TAG, useUnmergedTree = true).assertCountEquals(0)
            composeRule.onAllNodesWithTag(SHEET_BAND_TAG, useUnmergedTree = true).assertCountEquals(0)
        }
    }

    @Test
    fun paneMotionSwitchFadesOneBodyIntoAnotherWhileTheSheetStays() {
        setAnimatorDurationScale(1f)
        FakeOrreryServer().use { server ->
            servePane(server, runningTask(), runningTask(OTHER_TASK_ID))
            setPane(server)
            awaitTag(LINE_TAG)
            composeRule.onNodeWithTag(LINE_TAG).performClick()
            awaitTag(BODY_TAG)
            composeRule.mainClock.autoAdvance = false
            settleSheet()

            // The open sheet covers the lines, so the other line is pressed through its click action.
            composeRule.onNodeWithTag(OTHER_LINE_TAG).performSemanticsAction(SemanticsActions.OnClick)
            // The clock is stopped, so the press's write is applied here: the recomposer sees it before the clock moves.
            Snapshot.sendApplyNotifications()
            composeRule.mainClock.advanceTimeBy(Move.LEAVE.millis.toLong() / 2)

            composeRule.onNodeWithTag(BODY_TAG, useUnmergedTree = true).assertExists()
            composeRule.onNodeWithTag(OTHER_BODY_TAG, useUnmergedTree = true).assertExists()
            assertTrue("the first task's body is fading out", sheetFade(BODY_TAG) < 1f)
            assertTrue("the other task's body is fading in", sheetFade(OTHER_BODY_TAG) > 0f)
            assertEquals("the sheet stays at rest through the switch", SheetPose.REST, sheetPose())

            composeRule.mainClock.advanceTimeBy(Move.LEAVE.millis.toLong())

            composeRule.onAllNodesWithTag(BODY_TAG, useUnmergedTree = true).assertCountEquals(0)
            composeRule.onNodeWithTag(OTHER_BODY_TAG, useUnmergedTree = true).assertExists()
            assertEquals("the other task's body is opaque after the fade", 1f, sheetFade(OTHER_BODY_TAG), 0f)
        }
    }

    @Test
    fun paneMotionReducedMotionSwapsTheSheetWithNoIntermediateFrame() {
        setAnimatorDurationScale(0f)
        FakeOrreryServer().use { server ->
            servePane(server)
            setPane(server)
            openSheetFromItsLine()

            composeRule.mainClock.advanceTimeByFrame()

            assertEquals("the sheet is at rest one frame after the tap", SheetPose.REST, sheetPose())
            assertEquals("the band is opaque one frame after the tap", 1f, sheetFade(SHEET_BAND_TAG), 0f)

            composeRule.onNodeWithTag(SHEET_CLOSE_TAG, useUnmergedTree = true).performClick()
            composeRule.mainClock.advanceTimeByFrame()

            composeRule.onAllNodesWithTag(PHONE_SHEET_TAG, useUnmergedTree = true).assertCountEquals(0)
        }
    }

    @Test
    fun paneMotionRiseBolderSheetHoldsFoldedThroughTheRiseDelay() {
        setAnimatorDurationScale(1f)
        FakeOrreryServer().use { server ->
            servePane(server)
            setPane(server)
            openSheetFromItsLine()
            val opened = clockNow()

            assertEquals("the folded sheet is 0.15 of its height", 0.15f, SheetPose.FOLDED.scaleY, 0f)
            assertEquals("the folded sheet is one rise up", -OrreryTokens.Motion.Distance.rise, SheetPose.FOLDED.offsetY)
            assertEquals("the folded sheet is transparent", 0f, SheetPose.FOLDED.alpha, 0f)

            // Every frame from the tap is held folded and transparent until the sheet shows, which is past the rise delay.
            val shown = stepUntilSheetShows(opened)
            assertTrue("the sheet shows only once the rise delay has passed", shown - opened > OrreryTokens.Motion.Delay.rise)
        }
    }

    @Test
    fun paneMotionRiseBolderSheetUnfoldsOverTheRiseAndIsSolidBy30PercentOfIt() {
        setAnimatorDurationScale(1f)
        FakeOrreryServer().use { server ->
            servePane(server)
            setPane(server)
            openSheetFromItsLine()
            val shown = stepUntilSheetShows(clockNow())

            // The fade is counted from the frame the sheet first shows, which is the rise delay's end within a frame.
            stepFramesUntil(shown + Move.RISE.millis * 3 / 10)
            assertEquals("the sheet is solid 30% of its rise on", 1f, sheetPose().alpha, 0f)

            stepFramesUntil(shown + Move.RISE.millis / 2)
            val midway = sheetPose()
            assertTrue("the sheet is part way down its rise", midway.scaleY > 0.15f && midway.scaleY < 1f)
            assertTrue(
                "the sheet is part way up from its folded place",
                midway.offsetY > SheetPose.FOLDED.offsetY && midway.offsetY < SheetPose.REST.offsetY,
            )

            settleSheet()
            assertEquals("the sheet rests at full height", SheetPose.REST, sheetPose())
        }
    }

    @Test
    fun paneMotionRiseBolderSheetFoldsOverTheFoldAndStaysSolidUntil70PercentOfIt() {
        setAnimatorDurationScale(1f)
        FakeOrreryServer().use { server ->
            servePane(server)
            setPane(server)
            openSheetFromItsLine()
            settleSheet()
            assertEquals("the sheet rests before it closes", SheetPose.REST, sheetPose())

            composeRule.onNodeWithTag(SHEET_CLOSE_TAG, useUnmergedTree = true).performClick()
            val closed = clockNow()

            // Until 70% of the fold, the sheet is solid at every frame.
            stepFramesUntil(closed + Move.FOLD.millis * 7 / 10) {
                assertEquals("the sheet is solid ${it - closed} ms into its fold", 1f, sheetPose().alpha, 0f)
            }

            // Then it fades as it folds, and it is drawn until the fold is done.
            stepFramesUntil(closed + Move.FOLD.millis * 9 / 10) {
                assertTrue("the sheet is drawn ${it - closed} ms into its fold", sheetDrawn())
            }
            val fading = sheetPose()
            assertTrue("the sheet is part way transparent", fading.alpha > 0f && fading.alpha < 1f)
            assertTrue("the sheet is part way folded", fading.scaleY < 1f)

            stepFramesUntil(closed + Move.FOLD.millis) {
                assertTrue("the sheet is drawn ${it - closed} ms into its fold", sheetDrawn())
            }
            stepFramesUntil(closed + Move.FOLD.millis * 2L)
            assertFalse("the sheet is gone once its fold is done", sheetDrawn())
        }
    }

    @Test
    fun paneMotionRiseBolderReducedMotionHasNoIntermediateFrameAtEitherEnd() {
        setAnimatorDurationScale(0f)
        FakeOrreryServer().use { server ->
            servePane(server)
            setPane(server)
            openSheetFromItsLine()
            val opened = clockNow()

            // Through the window the rise would take, the sheet is at rest and opaque in every frame: the open is one step.
            stepFramesUntil(opened + OrreryTokens.Motion.Delay.rise + Move.RISE.millis) {
                assertEquals("the sheet is at rest ${it - opened} ms after the tap", SheetPose.REST, sheetPose())
            }

            composeRule.onNodeWithTag(SHEET_CLOSE_TAG, useUnmergedTree = true).performClick()
            val closed = clockNow()

            // The close is one step as well: no frame of the fold is drawn at any pose in between.
            stepFramesUntil(closed + Move.FOLD.millis) {
                assertFalse("the sheet is gone ${it - closed} ms after the close", sheetDrawn())
            }
        }
    }
}
