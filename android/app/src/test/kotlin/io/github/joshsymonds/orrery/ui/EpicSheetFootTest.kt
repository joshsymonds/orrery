package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performSemanticsAction
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * An epic's foot on the phone sheet (round 8, epic.js epicPage on touch; audit 1 S8): its commands directly, Pause or
 * Resume and Stop…, which asks first; no Talk, since the conversation that steers it is under the sheet.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
class EpicSheetFootTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val detail = EpicDetail(
        epic = EpicRow(
            id = "lighthouse/tide-epic",
            repository = "lighthouse",
            slug = "tide-epic",
            outcome = "built",
            changed = 0L,
            live = true,
            runningSteps = emptyList(),
            endedSteps = 0,
            steering = "conv-1",
        ),
        steps = emptyList(),
    )

    private var pauses = 0
    private var resumes = 0
    private var stops = 0

    private fun setFoot(canPause: Boolean = true, canResume: Boolean = false, canStop: Boolean = true) {
        composeRule.setContent {
            MaterialTheme {
                EpicSheetFoot(
                    detail = detail,
                    canPause = canPause,
                    canResume = canResume,
                    canStop = canStop,
                    onPause = { pauses++ },
                    onResume = { resumes++ },
                    onStop = { stops++ },
                )
            }
        }
    }

    @Test
    fun theFootIsPauseAndStopAndNoTalk() {
        setFoot()

        composeRule.onNodeWithTag("epic-foot-pause").assertTextEquals("Pause")
        composeRule.onNodeWithTag("epic-foot-stop").assertTextEquals("Stop…")
        composeRule.onAllNodesWithTag("epic-talk-bar").assertCountEquals(0)
        composeRule.onAllNodesWithTag("epic-more").assertCountEquals(0)
        composeRule.onAllNodesWithTag("epic-foot-resume").assertCountEquals(0)
    }

    @Test
    fun aPausedEpicsFootIsResumeAndStop() {
        setFoot(canPause = false, canResume = true)

        composeRule.onNodeWithTag("epic-foot-resume").performClick()

        assertEquals(1, resumes)
        composeRule.onAllNodesWithTag("epic-foot-pause").assertCountEquals(0)
    }

    @Test
    fun pauseCallsOnPauseOnce() {
        setFoot()

        composeRule.onNodeWithTag("epic-foot-pause").performClick()

        assertEquals(1, pauses)
    }

    // A control in a bottom sheet is pressed through its click action, as the epic's own foot tests press theirs.
    private fun tap(tag: String) {
        composeRule.onNodeWithTag(tag).performSemanticsAction(SemanticsActions.OnClick)
    }

    // Waits until the confirm has left the tree: a closed sheet animates out before it is removed.
    private fun awaitConfirmGone() {
        composeRule.awaitUntil { composeRule.onAllNodesWithTag("epic-stop-title").fetchSemanticsNodes().isEmpty() }
    }

    @Test
    fun stopAsksFirstAndKeepStopsNothing() {
        setFoot()

        tap("epic-foot-stop")
        composeRule.onNodeWithTag("epic-stop-title").assertTextEquals("Stop tide-epic?")
        assertEquals(0, stops)
        tap("epic-stop-keep")
        awaitConfirmGone()

        assertEquals(0, stops)
    }

    @Test
    fun stopsConfirmStopsOnce() {
        setFoot()

        tap("epic-foot-stop")
        tap("epic-stop-confirm")
        awaitConfirmGone()

        assertEquals(1, stops)
    }

    @Test
    fun anEpicThatOffersNoCommandHasNoFoot() {
        setFoot(canPause = false, canResume = false, canStop = false)

        composeRule.onAllNodesWithTag("epic-sheet-foot").assertCountEquals(0)
        composeRule.onAllNodes(hasText("Stop…")).assertCountEquals(0)
    }
}
