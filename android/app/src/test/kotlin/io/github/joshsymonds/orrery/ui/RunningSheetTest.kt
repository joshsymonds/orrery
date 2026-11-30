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
 * A running thing's sheet (round 8, D11, activityPage on touch; audit 1 S10): the phone sheet on a running subject, with
 * its head, what it is for, what it is doing, and its line above the composer lit while it is open, read through the
 * semantics tree at a fixed clock.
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

    private fun child(id: String, tool: String, input: String, parent: String) = ConversationItem(
        kind = "tool",
        time = STARTED,
        text = "",
        tool = tool,
        input = input,
        id = id,
        error = false,
        parent = parent,
    )

    // The running thing of a task, as its line above the composer reads it.
    private fun thingOf(task: BackgroundTask, items: List<ConversationItem> = emptyList()): RunningThing =
        requireNotNull(runningThingOf(activityOf(listOf(task), emptyMap()).single(), null, items))

    @Test
    fun aRunningThingIsWhoAndWhatItIsForBriefedByTheCallThatStartedIt() {
        val brief = "Find every caller of keeperFor in internal/ and say which pass a week and which a day."

        val thing = thingOf(agent, listOf(call("toolu_0", "another call"), call("toolu_1", brief)))

        assertEquals(
            RunningThing(
                key = "${RUNNING_KEY_PREFIX}task-1",
                kind = RunKind.AGENT,
                who = "Explore",
                what = "Find every caller of keeperFor",
                brief = brief,
                started = STARTED,
                doing = "Grep keeperFor\\(",
                starter = "this conversation’s turn",
                design = "",
            ),
            thing,
        )
        assertEquals(HeldPill("running · 2:11", WordTone.LIVE), runningPill(thing, NOW))
        assertEquals("Started by this conversation’s turn at 14:20.", startedWords(thing, ZoneOffset.UTC))
    }

    @Test
    fun withNoCallInTheTranscriptTheBriefIsWhatTheLineSaysAndAShellIsLeftRunning() {
        val shell = agent.copy(type = "shell", subagentType = "", toolUseId = "", description = "go test ./alerts -count=20")

        val thing = thingOf(shell)

        assertEquals("shell", thing.who)
        assertEquals("go test ./alerts -count=20", thing.brief)
        assertEquals("Left running by this conversation’s turn at 14:20.", startedWords(thing, ZoneOffset.UTC))
    }

    private var closes = 0

    // The phone sheet open on [thing], as a conversation's screen opens it from its line, with animations off.
    private fun setSheet(thing: RunningThing) {
        val subject = SheetSubject.Running("task-1")
        composeRule.setContent {
            MaterialTheme {
                PhoneSheet(
                    view = SheetView(subject, runningHeadOf(thing, NOW, subject.key), null),
                    animated = false,
                    onClose = { closes++ },
                    onUp = {},
                ) { RunningThingBody(thing, NOW, ZoneOffset.UTC) }
            }
        }
    }

    @Test
    fun theSheetsHeadNamesWhoAndWhatAndItsPillRunsWithTheClock() {
        setSheet(thingOf(agent))

        composeRule.onNodeWithTag(SHEET_NAME_TAG, useUnmergedTree = true).assertTextEquals("Explore · Find every caller of keeperFor")
        composeRule.onNode(hasText("RUNNING") and hasAnyAncestor(hasTestTag(SHEET_HEAD_TAG)), useUnmergedTree = true).assertExists()
        composeRule.onNodeWithTag(SHEET_PILL_TAG_PREFIX + "0", useUnmergedTree = true)
            .assertTextEquals("running · 2:11")
            .assert(SemanticsMatcher.expectValue(ChipToneKey, ChipTone.Live))
    }

    @Test
    fun theBodySaysWhatItIsForWhatItIsDoingAndThatItsLineGoesWhenItEnds() {
        setSheet(thingOf(agent))

        composeRule.onNode(hasText("WHAT IT IS FOR"), useUnmergedTree = true).assertExists()
        composeRule.onNodeWithTag(RUNNING_BRIEF_TAG).assertTextEquals("Find every caller of keeperFor")
        composeRule.onNodeWithTag(RUNNING_STARTER_TAG, useUnmergedTree = true).assertTextEquals("Started by this conversation’s turn at 14:20.")
        composeRule.onNode(hasText("WHAT IT IS DOING"), useUnmergedTree = true).assertExists()
        composeRule.onNode(hasText("Grep") and hasAnyAncestor(hasTestTag("running-doing")), useUnmergedTree = true).assertExists()
        composeRule.onNode(hasText("keeperFor\\(") and hasAnyAncestor(hasTestTag("running-doing")), useUnmergedTree = true).assertExists()
        composeRule.onNode(hasText(RUNNING_NOTE), useUnmergedTree = true).assertExists()
    }

    // Round 8 (audit 1 S11, I6; web/src/runningcard.tsx): the sub-agent's own tool lines, the tool items whose parent is
    // the tool use that started it, are what it is doing, oldest first.
    @Test
    fun aSubAgentsOwnCallsAreItsCallsOldestFirst() {
        val items = listOf(
            call("toolu_1", "Find every caller"),
            child("toolu_c1", "Grep", "keeperFor\\(", parent = "toolu_1"),
            child("toolu_other", "Read", "elsewhere.go", parent = "toolu_9"),
            child("toolu_c2", "Read", "internal/keeper.go", parent = "toolu_1"),
        )

        val thing = thingOf(agent, items)

        assertEquals(listOf("toolu_c1", "toolu_c2"), thing.calls.map { it.id })
        assertEquals(listOf("Grep", "Read"), thing.calls.map { it.name })
        assertEquals(listOf("keeperFor\\(", "internal/keeper.go"), thing.calls.map { it.input })
    }

    @Test
    fun aShellAndAnAgentWithNoCallsHeldHaveNone() {
        val shell = agent.copy(type = "shell", subagentType = "", toolUseId = "")

        assertEquals(emptyList<ToolCall>(), thingOf(shell, listOf(child("toolu_c1", "Grep", "x", parent = "toolu_1"))).calls)
        assertEquals(emptyList<ToolCall>(), thingOf(agent).calls)
    }

    @Test
    fun whatItIsDoingListsTheSubAgentsCallsAndTheLastRunsWithTheClock() {
        val items = listOf(
            child("toolu_c1", "Grep", "keeperFor", parent = "toolu_1"),
            child("toolu_c2", "Read", "internal/keeper.go", parent = "toolu_1"),
        )
        setSheet(thingOf(agent, items))

        val inCalls = hasAnyAncestor(hasTestTag(RUNNING_CALLS_TAG))
        composeRule.onNode(hasText("Grep") and inCalls, useUnmergedTree = true).assertExists()
        composeRule.onNode(hasText("keeperFor") and inCalls, useUnmergedTree = true).assertExists()
        composeRule.onNode(hasText("internal/keeper.go") and inCalls, useUnmergedTree = true).assertExists()
        assertEquals(1, composeRule.onAllNodes(hasText("running") and inCalls, useUnmergedTree = true).fetchSemanticsNodes().size)
        composeRule.onNode(hasText("2:11") and inCalls, useUnmergedTree = true).assertExists()
        assertEquals(0, composeRule.onAllNodes(hasTestTag(RUNNING_DOING_TAG), useUnmergedTree = true).fetchSemanticsNodes().size)
    }

    @Test
    fun aThingThatHasReportedNothingSaysItRunsWithItsClock() {
        setSheet(thingOf(agent.copy(activity = "")))

        composeRule.onNode(hasText("running for 2:11") and hasAnyAncestor(hasTestTag("running-doing")), useUnmergedTree = true)
            .assertExists()
    }

    @Test
    fun theCloseControlAndTheScrimCallOnClose() {
        setSheet(thingOf(agent))

        composeRule.onNodeWithTag(SHEET_CLOSE_TAG).performClick()
        composeRule.onNodeWithTag(RUNNING_SCRIM_TAG).performClick()

        assertEquals(2, closes)
    }

    // Round 8 (S10, design.css .act.on): the line of the thing whose sheet is open is lit; the others are not.
    @Test
    fun theOpenThingsLineIsLit() {
        val shell = agent.copy(id = "task-2", type = "shell", subagentType = "", started = STARTED + 5)
        composeRule.setContent {
            MaterialTheme { ActivityLines(lines = activityOf(listOf(agent, shell), emptyMap()), now = NOW, open = "task-1", onOpen = {}) }
        }

        composeRule.onNodeWithTag("activity:task-1").assertIsSelected()
        composeRule.onNodeWithTag("activity:task-2").assertIsNotSelected()
    }
}
