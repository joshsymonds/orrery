package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsNotSelected
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.BackgroundTask
import io.github.joshsymonds.orrery.api.ConversationItem
import io.github.joshsymonds.orrery.mainThreadComposeRule
import java.time.ZoneOffset
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/**
 * A running thing's sheet (round 8, D11, activityPage on touch; audit 1 S10): its head, what it is for, what it is doing,
 * and its line above the composer lit while it is open, read through the semantics tree at a fixed clock.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class RunningSheetTest {
    private companion object {
        // 14:20 UTC, and two minutes and eleven seconds later.
        const val STARTED = 1_700_058_000L
        const val NOW = STARTED + 131L
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val agent = BackgroundTask(
        id = "task-1",
        type = "agent",
        status = "running",
        description = "Find every caller of keeperFor",
        toolUseId = "toolu_1",
        subagentType = "Explore",
        activity = "Grep keeperFor\\(",
        started = STARTED,
    )

    private fun call(id: String, input: String) = ConversationItem(
        kind = "tool",
        time = STARTED,
        text = "",
        tool = "Agent",
        input = input,
        id = id,
        error = false,
    )

    @Test
    fun aRunningThingIsWhoAndWhatItIsForBriefedByTheCallThatStartedIt() {
        val brief = "Find every caller of keeperFor in internal/ and say which pass a week and which a day."

        val thing = runningThingOf(agent, listOf(call("toolu_0", "another call"), call("toolu_1", brief)))

        assertEquals(RunningThing("task-1", "agent", "Explore", "Find every caller of keeperFor", brief, STARTED, "Grep keeperFor\\("), thing)
        assertEquals(HeldPill("running · 2:11", WordTone.LIVE), runningPill(thing, NOW))
        assertEquals("Started by this conversation’s turn at 14:20.", startedWords(thing, ZoneOffset.UTC))
    }

    @Test
    fun withNoCallInTheTranscriptTheBriefIsWhatTheLineSaysAndAShellIsLeftRunning() {
        val shell = agent.copy(type = "shell", subagentType = "", toolUseId = "", description = "go test ./alerts -count=20")

        val thing = runningThingOf(shell, emptyList())

        assertEquals("shell", thing.who)
        assertEquals("go test ./alerts -count=20", thing.brief)
        assertEquals("Left running by this conversation’s turn at 14:20.", startedWords(thing, ZoneOffset.UTC))
    }

    private var closes = 0

    private fun setSheet(thing: RunningThing) {
        composeRule.setContent {
            MaterialTheme { RunningSheet(thing = thing, now = NOW, onClose = { closes++ }, zone = ZoneOffset.UTC) }
        }
    }

    @Test
    fun theSheetsHeadNamesWhoAndWhatAndItsPillRunsWithTheClock() {
        setSheet(runningThingOf(agent, emptyList()))

        composeRule.onNodeWithTag("running-name", useUnmergedTree = true).assertTextEquals("Explore · Find every caller of keeperFor")
        composeRule.onNode(hasText("RUNNING") and hasAnyAncestor(hasTestTag("running-head")), useUnmergedTree = true).assertExists()
        composeRule.onNodeWithTag("running-pill", useUnmergedTree = true)
            .assertTextEquals("running · 2:11")
            .assert(SemanticsMatcher.expectValue(ChipToneKey, ChipTone.Live))
    }

    @Test
    fun theBodySaysWhatItIsForWhatItIsDoingAndThatItsLineGoesWhenItEnds() {
        setSheet(runningThingOf(agent, emptyList()))

        composeRule.onNode(hasText("WHAT IT IS FOR"), useUnmergedTree = true).assertExists()
        composeRule.onNodeWithTag("running-brief", useUnmergedTree = true).assertTextEquals("Find every caller of keeperFor")
        composeRule.onNodeWithTag("running-started", useUnmergedTree = true).assertTextEquals("Started by this conversation’s turn at 14:20.")
        composeRule.onNode(hasText("WHAT IT IS DOING"), useUnmergedTree = true).assertExists()
        composeRule.onNode(hasText("Grep") and hasAnyAncestor(hasTestTag("running-doing")), useUnmergedTree = true).assertExists()
        composeRule.onNode(hasText("keeperFor\\(") and hasAnyAncestor(hasTestTag("running-doing")), useUnmergedTree = true).assertExists()
        composeRule.onNode(hasText(RUNNING_END_WORDS), useUnmergedTree = true).assertExists()
    }

    @Test
    fun aThingThatHasReportedNothingSaysItRunsWithItsClock() {
        setSheet(runningThingOf(agent.copy(activity = ""), emptyList()))

        composeRule.onNode(hasText("running for 2:11") and hasAnyAncestor(hasTestTag("running-doing")), useUnmergedTree = true)
            .assertExists()
    }

    @Test
    fun theCloseControlAndTheScrimCallOnClose() {
        setSheet(runningThingOf(agent, emptyList()))

        composeRule.onNodeWithTag(RUNNING_CLOSE_TAG).performClick()
        composeRule.onNodeWithTag("running-scrim").performClick()

        assertEquals(2, closes)
    }

    // Round 8 (S10, design.css .act.on): the line of the thing whose sheet is open is lit; the others are not.
    @Test
    fun theOpenThingsLineIsLit() {
        val shell = agent.copy(id = "task-2", type = "shell", subagentType = "", started = STARTED + 5)
        composeRule.setContent {
            MaterialTheme { ActivityLines(tasks = listOf(agent, shell), now = NOW, onOpen = {}, onMore = {}, lit = "task-1") }
        }

        composeRule.onNodeWithTag("activity:task-1").assertIsSelected()
        composeRule.onNodeWithTag("activity:task-2").assertIsNotSelected()
    }
}
