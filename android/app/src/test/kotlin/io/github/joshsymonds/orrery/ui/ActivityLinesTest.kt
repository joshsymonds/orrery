package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.text.TextLayoutResult
import io.github.joshsymonds.orrery.api.BackgroundTask
import io.github.joshsymonds.orrery.api.ConversationItem
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.ui.theme.OrreryMono
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

// The lines above the composer read from invented background tasks at a fixed clock, and the
// running thing a line opens as the phone sheet. Read through the semantics tree alone.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class ActivityLinesTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val now = 1_000_000L

    private fun task(
        id: String,
        description: String,
        started: Long,
        type: String = "agent",
        status: String = "running",
        subagentType: String = "",
        activity: String = "",
        toolUseId: String = "",
    ): BackgroundTask = BackgroundTask(
        id = id,
        type = type,
        status = status,
        description = description,
        toolUseId = toolUseId,
        subagentType = subagentType,
        activity = activity,
        started = started,
        ended = 0L,
    )

    private fun setLines(
        tasks: List<BackgroundTask>,
        open: String? = null,
        onOpen: (String) -> Unit = {},
    ) {
        composeRule.setContent {
            MaterialTheme {
                ActivityLines(lines = activityOf(tasks), now = now, open = open, onOpen = onOpen)
            }
        }
    }

    private fun textsOf(tag: String): List<String> = composeRule.onNodeWithTag(tag)
        .fetchSemanticsNode()
        .config[SemanticsProperties.Text]
        .map { it.text }

    private fun contentDescriptionsOf(tag: String): List<String> = composeRule.onNodeWithTag(tag)
        .fetchSemanticsNode()
        .config[SemanticsProperties.ContentDescription]

    private fun styleOf(text: String, parent: String) = composeRule.onNode(
        hasText(text) and hasAnyAncestor(hasTestTag(parent)),
        useUnmergedTree = true,
    ).fetchSemanticsNode().let { node ->
        composeRule.runOnIdle {
            val found = mutableListOf<TextLayoutResult>()
            requireNotNull(node.config[SemanticsActions.GetTextLayoutResult].action).invoke(found)
            found
        }.single().layoutInput.style
    }

    @Test
    fun drawsNoLinesNodeWhenNothingRuns() {
        setLines(emptyList())

        composeRule.onAllNodesWithTag("activity-lines").assertCountEquals(0)
    }

    @Test
    fun drawsOneLinePerRunningAgentOrShellWithWhoWhatAndClock() {
        setLines(
            listOf(
                task("a1", "Map the rail", now - 125, subagentType = "Explore", activity = "reading files"),
                task("s1", "npm run dev", now - 30, type = "shell", activity = "shell"),
                task("s2", "vite preview", now - 600, type = "shell", activity = "listening on 3000"),
            ),
        )

        composeRule.onAllNodesWithTag("activity-lines").assertCountEquals(1)
        assertEquals(listOf("Explore", "Map the rail", "2:05"), textsOf("activity:a1"))
        assertEquals(listOf("shell", "npm run dev", "0:30"), textsOf("activity:s1"))
        assertEquals(listOf("shell", "vite preview", "10:00"), textsOf("activity:s2"))
        assertEquals(listOf("working"), contentDescriptionsOf("activity:a1"))
        assertEquals(listOf("idle"), contentDescriptionsOf("activity:s1"))
    }

    @Test
    fun anAgentWithNoSubagentTypeIsNamedAgent() {
        setLines(listOf(task("a2", "Check the build", now - 10, activity = "running tests")))

        assertEquals(listOf("agent", "Check the build", "0:10"), textsOf("activity:a2"))
    }

    @Test
    fun aLineNeverDrawsItsDoingWordsOnTouch() {
        setLines(
            listOf(task("a1", "Map the rail", now - 125, subagentType = "Explore", activity = "reading files")),
        )

        composeRule.onAllNodesWithTag("activity:a1").assertCountEquals(1)
        composeRule.onAllNodes(hasText("reading files", substring = true)).assertCountEquals(0)
        composeRule.onAllNodes(hasText("reading files", substring = true), useUnmergedTree = true)
            .assertCountEquals(0)
    }

    @Test
    fun eachLineAndTheMoreLineEndWithAChevron() {
        setLines(
            listOf(
                task("r1", "one", now - 10),
                task("r2", "two", now - 500),
                task("r3", "three", now - 300),
                task("r4", "four", now - 50),
                task("r5", "five", now - 100),
            ),
        )

        composeRule.onAllNodesWithTag("activity-chevron", useUnmergedTree = true).assertCountEquals(4)
        listOf("activity:r2", "activity:r3", "activity:r5", "activity-more").forEach { parent ->
            composeRule.onAllNodes(
                hasTestTag("activity-chevron") and hasAnyAncestor(hasTestTag(parent)),
                useUnmergedTree = true,
            ).assertCountEquals(1)
        }
    }

    @Test
    fun theWhoIsBoldInTheFirstInk() {
        setLines(listOf(task("a1", "Map the rail", now - 125, subagentType = "Explore")))

        val style = styleOf("Explore", "activity:a1")

        assertEquals(OrreryTokens.Font.Weight.bold, style.fontWeight)
        assertEquals(OrreryTokens.Ink.one, style.color)
    }

    @Test
    fun aShellsCommandIsMachineTextAndAnAgentsWhatIsReadingText() {
        setLines(
            listOf(
                task("a1", "Map the rail", now - 125, subagentType = "Explore"),
                task("s1", "npm run dev", now - 30, type = "shell"),
            ),
        )

        assertEquals(OrreryMono, styleOf("npm run dev", "activity:s1").fontFamily)
        assertEquals(OrreryTokens.Type.small.fontFamily, styleOf("Map the rail", "activity:a1").fontFamily)
    }

    @Test
    fun endedFailedAndStoppedTasksHaveNoLine() {
        setLines(
            listOf(
                task("r1", "Map the rail", now - 125),
                task("d1", "Find every caller", now - 300, status = "done"),
                task("f1", "Review the query change", now - 200, status = "failed"),
                task("x1", "pnpm dev", now - 100, type = "shell", status = "stopped"),
            ),
        )

        composeRule.onAllNodesWithTag("activity:r1").assertCountEquals(1)
        composeRule.onAllNodesWithTag("activity:d1").assertCountEquals(0)
        composeRule.onAllNodesWithTag("activity:f1").assertCountEquals(0)
        composeRule.onAllNodesWithTag("activity:x1").assertCountEquals(0)
    }

    @Test
    fun fiveRunningDrawsTheFirstThreeByStartAndAMoreLineForTheRest() {
        setLines(
            listOf(
                task("r1", "one", now - 10),
                task("r2", "two", now - 500),
                task("r3", "three", now - 300),
                task("r4", "four", now - 50),
                task("r5", "five", now - 100),
            ),
        )

        composeRule.onAllNodesWithTag("activity:r2").assertCountEquals(1)
        composeRule.onAllNodesWithTag("activity:r3").assertCountEquals(1)
        composeRule.onAllNodesWithTag("activity:r5").assertCountEquals(1)
        composeRule.onAllNodesWithTag("activity:r1").assertCountEquals(0)
        composeRule.onAllNodesWithTag("activity:r4").assertCountEquals(0)
        composeRule.onNodeWithTag("activity-more").assertTextEquals("and 2 more running")
    }

    // A line opens its running thing as the phone sheet, by its key, and "and N more
    // running" opens the first of the rest the same way.
    @Test
    fun tappingALineOpensItsKeyAndTheMoreLineOpensTheFirstOfTheRest() {
        val tasks = listOf(
            task("r1", "one", now - 10),
            task("r2", "two", now - 500),
            task("r3", "three", now - 300),
            task("r4", "four", now - 50),
            task("r5", "five", now - 100),
        )
        val opened = mutableListOf<String>()
        setLines(tasks, onOpen = { opened += it })

        composeRule.onNodeWithTag("activity:r3")
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.Role, Role.Button))
            .performClick()
        composeRule.onNodeWithTag("activity-more")
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.Role, Role.Button))
            .performClick()

        assertEquals(listOf("r3", "r4"), opened)
    }

    @Test
    fun theOpenThingsLineIsLitAndDrawnEvenPastTheFirstThree() {
        setLines(
            listOf(
                task("r1", "one", now - 10),
                task("r2", "two", now - 500),
                task("r3", "three", now - 300),
                task("r4", "four", now - 50),
                task("r5", "five", now - 100),
            ),
            open = "r1",
        )

        val selected = { tag: String -> composeRule.onNodeWithTag(tag).fetchSemanticsNode().config[SemanticsProperties.Selected] }
        assertEquals(true, selected("activity:r1"))
        assertEquals(false, selected("activity:r2"))
        composeRule.onNodeWithTag("activity-more").assertTextEquals("and 1 more running")
    }

    @Test
    fun anAgentsRunningThingIsBriefedByTheAgentCallThatStartedIt() {
        val line = activityOf(listOf(task("a1", "Map the rail", now - 125, toolUseId = "tu-1"))).single()
        val call = ConversationItem(
            kind = "tool",
            time = 0L,
            text = "",
            tool = "Agent",
            input = "Map every caller of the rail.",
            id = "tu-1",
            error = false,
        )

        val thing = runningThingOf(line, listOf(call))

        assertEquals("running:a1", thing?.key)
        assertEquals("Map every caller of the rail.", thing?.brief)
    }
}
