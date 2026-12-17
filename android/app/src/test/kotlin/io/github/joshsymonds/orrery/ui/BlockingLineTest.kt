package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.BlockingCall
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
 * A conversation's blocking call, as the phone shows it (R5): the call's line among the activity lines while the call is
 * open, its card open on a tap, and the blocked line a blocked item draws in the transcript. Read through the semantics
 * tree at a fixed clock, from invented state.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class BlockingLineTest {
    private companion object {
        // 14:20 UTC, and two minutes and five seconds later.
        const val STARTED = 1_700_058_000L
        const val NOW = STARTED + 125L
        const val LABEL = "go test ./internal/rota -count=1"
        const val CALL_LINE = "activity:call:toolu_bash"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val call = BlockingCall(
        toolUseId = "toolu_bash",
        tool = "Bash",
        label = LABEL,
        start = STARTED,
        seconds = 125L,
    )

    // The conversation's blocking call, which a test clears while the screen is up.
    private val blocking = mutableStateOf<BlockingCall?>(call)

    // The conversation's activity lines and its phone sheet, as a conversation's screen holds them: a tap on a line opens
    // its card, and the card's body is the running thing's.
    private fun setScreen() {
        composeRule.setContent {
            MaterialTheme {
                var sheet by remember { mutableStateOf<SheetSubject?>(null) }
                val lines = activityOf(emptyList(), emptyMap(), blocking.value)
                ActivityLines(
                    lines = lines,
                    now = NOW,
                    open = (sheet as? SheetSubject.Running)?.id,
                    onOpen = { sheet = runningSheetAfter(sheet, it, lines) },
                )
                val subject = sheet as? SheetSubject.Running
                val thing = subject?.let { open ->
                    runningThingOf(lines.firstOrNull { it.key == open.id }, null, emptyList())
                }
                PhoneSheet(
                    view = if (subject != null && thing != null) {
                        SheetView(subject, runningHeadOf(thing, NOW, subject.key), null)
                    } else {
                        null
                    },
                    animated = false,
                    onClose = { sheet = null },
                    onUp = {},
                ) { if (thing != null) RunningThingBody(thing, NOW, ZoneOffset.UTC) }
            }
        }
    }

    private fun textsOf(tag: String): List<String> = composeRule.onNodeWithTag(tag)
        .fetchSemanticsNode()
        .config[SemanticsProperties.Text]
        .map { it.text }

    @Test
    fun theCallLineIsAmongTheActivityLinesWhileTheCallBlocksAndIsGoneAfterItIsUnset() {
        setScreen()

        composeRule.onNodeWithTag(CALL_LINE).assertExists()
        assertEquals(listOf("Shell", LABEL, "2:05"), textsOf(CALL_LINE))

        composeRule.runOnIdle { blocking.value = null }

        composeRule.onAllNodesWithTag(CALL_LINE).assertCountEquals(0)
        composeRule.onAllNodesWithTag("activity-lines").assertCountEquals(0)
    }

    @Test
    fun aTapOnTheCallLineOpensItsCardWithTheToolTheLabelInFullAndTheTimeItHasRun() {
        setScreen()
        composeRule.onAllNodesWithTag(RUNNING_BRIEF_TAG).assertCountEquals(0)

        composeRule.onNodeWithTag(CALL_LINE).performClick()

        composeRule.onNodeWithTag(SHEET_NAME_TAG, useUnmergedTree = true).assertTextEquals("Shell · $LABEL")
        composeRule.onNodeWithTag(RUNNING_BRIEF_TAG).assertTextEquals(LABEL)
        composeRule.onNodeWithTag(SHEET_PILL_TAG_PREFIX + "0", useUnmergedTree = true).assertTextEquals("running · 2:05")
        composeRule.onNode(
            hasText("running for 2:05") and hasAnyAncestor(hasTestTag(RUNNING_DOING_TAG)),
            useUnmergedTree = true,
        ).assertExists()
    }

    @Test
    fun aBlockedItemDrawsItsTurnsBlockedTimeThenItsLongestCallInOneLine() {
        val item = ConversationItem(
            kind = "blocked",
            time = NOW,
            text = "",
            tool = "Bash",
            input = LABEL,
            id = "toolu_bash",
            error = false,
            seconds = 125L,
            blockedSeconds = 130L,
        )
        val entries = foldConversation(listOf(item), now = NOW, zone = ZoneOffset.UTC)
        assertEquals(listOf(ConvoEntry.Blocked("Bash", LABEL, 125L, 130L, NOW)), entries)

        composeRule.setContent { MaterialTheme { ConversationView(entries = entries) } }

        composeRule.onAllNodesWithTag("blocked-line").assertCountEquals(1)
        assertEquals(listOf("blocked", "2:10", "Shell", LABEL, "2:05"), textsOf("blocked-line"))
    }
}
