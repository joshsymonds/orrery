package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.focusable
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.layout.Box
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.geometry.Offset
import androidx.compose.runtime.setValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.getValue
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.neverEqualPolicy
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performKeyInput
import androidx.compose.ui.test.pressKey
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToIndex
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.api.StepCheckRow
import io.github.joshsymonds.orrery.api.WaitingItem
import io.github.joshsymonds.orrery.mainThreadComposeRule
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.TimeZone

// Unix seconds; the zone is UTC wherever a test says so.
private const val NOV_14_2213_UTC = 1_700_000_000L
private const val NOV_14_0800_UTC = 1_699_948_800L
private const val NOV_14_2330_UTC = 1_700_004_600L
private const val NOV_15_0010_UTC = 1_700_007_000L
private const val NOV_9_1030_UTC = 1_699_525_800L

// Made-up unix seconds for the new divider: the seen time sits between the two.
private const val EARLIER_TIME = 1_000L
private const val SEEN_TIME = 2_000L
private const val LATER_TIME = 3_000L
private const val NEW_LABEL = "new"

private fun inUtc() = TimeZone.setDefault(TimeZone.getTimeZone("UTC"))

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class ConversationViewTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val originalZone: TimeZone = TimeZone.getDefault()

    @After
    fun restoreZone() {
        TimeZone.setDefault(originalZone)
    }

    private fun call(
        id: String,
        name: String = "Read",
        input: String = "synthetic input",
        result: String? = null,
        error: Boolean = false,
        time: Long = 0L,
    ) = ToolCall(id, name, input, result, error, time)

    private fun setList(
        entries: List<ConvoEntry>,
        footer: (@Composable () -> Unit)? = null,
        waiting: List<WaitingItem> = emptyList(),
    ) {
        composeRule.setContent {
            MaterialTheme {
                ConversationView(entries = entries, footer = footer, waiting = waiting)
            }
        }
    }

    @Test
    fun promptShowsYouLabelAndTextAndReplyShowsText() {
        setList(listOf(ConvoEntry.Prompt("synthetic prompt"), ConvoEntry.Reply("synthetic reply")))

        composeRule.onNodeWithText("YOU").assertIsDisplayed()
        composeRule.onNodeWithText("synthetic prompt").assertIsDisplayed()
        composeRule.onNodeWithText("synthetic reply").assertIsDisplayed()
    }

    @Test
    fun replyInlineMarkupShowsItsWordsWithoutMarkers() {
        val raw = "**synthetic bold** and `synthetic code`"
        setList(listOf(ConvoEntry.Reply(raw)))

        composeRule.onNodeWithText("synthetic bold and synthetic code").assertIsDisplayed()
        composeRule.onAllNodesWithText(raw).assertCountEquals(0)
        composeRule.onAllNodesWithText("**", substring = true).assertCountEquals(0)
        composeRule.onAllNodesWithText("`", substring = true).assertCountEquals(0)
    }

    @Test
    fun replyBulletListShowsBulletMarkersAndItemText() {
        setList(listOf(ConvoEntry.Reply("- synthetic one\n- synthetic two")))

        composeRule.onNodeWithText("synthetic one").assertIsDisplayed()
        composeRule.onNodeWithText("synthetic two").assertIsDisplayed()
        composeRule.onAllNodesWithText("•", substring = true).assertCountEquals(2)
        composeRule.onAllNodesWithText("- synthetic", substring = true).assertCountEquals(0)
    }

    @Test
    fun replyFencedCodeShowsItsBodyAndNoFenceLine() {
        setList(listOf(ConvoEntry.Reply("```\nsynthetic code line\n```")))

        composeRule.onNodeWithText("synthetic code line").assertIsDisplayed()
        composeRule.onAllNodesWithText("```", substring = true).assertCountEquals(0)
    }

    @Test
    fun replyTableShowsEachCellAndNoDelimiterRow() {
        setList(
            listOf(
                ConvoEntry.Reply(
                    "| synthetic head | synthetic other |\n|---|---|\n| synthetic cell | synthetic value |",
                ),
            ),
        )

        composeRule.onNodeWithText("synthetic head").assertIsDisplayed()
        composeRule.onNodeWithText("synthetic other").assertIsDisplayed()
        composeRule.onNodeWithText("synthetic cell").assertIsDisplayed()
        composeRule.onNodeWithText("synthetic value").assertIsDisplayed()
        composeRule.onAllNodesWithText("|---", substring = true).assertCountEquals(0)
    }

    @Test
    fun promptDrawsItsTextAsMarkdown() {
        setList(listOf(ConvoEntry.Prompt("**synthetic bold** and `synthetic code`")))

        composeRule.onNodeWithText("synthetic bold and synthetic code").assertIsDisplayed()
        composeRule.onAllNodesWithText("**", substring = true).assertCountEquals(0)
    }

    @Test
    fun promptShowsItsClockTimeInTheDeviceZone() {
        inUtc()
        setList(listOf(ConvoEntry.Prompt("synthetic prompt", NOV_14_2213_UTC)))

        composeRule.onNodeWithTag("at").assertTextEquals("22:13")
    }

    @Test
    fun toolLineShowsNameAndInputAndResultOnlyAfterTapsToggleIt() {
        setList(
            listOf(
                ConvoEntry.Tool(call("tool-1", name = "Bash", input = "synthetic command", result = "synthetic output line")),
            ),
        )

        composeRule.onNodeWithTag("line:tool").assertTextContains("Shell").assertTextContains("synthetic command")
        composeRule.onAllNodesWithText("synthetic output line", useUnmergedTree = true).assertCountEquals(0)

        composeRule.onNodeWithTag("line:tool").performClick()
        composeRule.onNodeWithText("synthetic output line", useUnmergedTree = true).assertIsDisplayed()

        composeRule.onNodeWithTag("line:tool").performClick()
        composeRule.onAllNodesWithText("synthetic output line", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun doneLineShowsTickAndFailedLineShowsCross() {
        setList(
            listOf(
                ConvoEntry.Tool(call("done-1", result = "synthetic output")),
                ConvoEntry.Tool(call("err-1", result = "synthetic failure", error = true)),
            ),
        )

        composeRule.onAllNodesWithTag("line:tool")[0].assertTextContains("✓")
        composeRule.onAllNodesWithTag("line:tool")[1].assertTextContains("✗")
    }

    @Test
    fun openingTheFirstResultPinsItsLiveGroupAndKeepsTheOriginalSearchable() {
        val first = call("a", "commandExecution", "clipped", "line one", time = 10L)
            .copy(command = "/bin/sh -c 'git status'", added = 3, removed = 1, ended = 15L)
        val live = ConvoEntry.Group(listOf(first), title = "Checking the tree", live = true)
        val entries = mutableStateOf<List<ConvoEntry>>(listOf(live))
        composeRule.setContent { ConversationView(entries.value) }
        composeRule.onNodeWithTag("line:run").assertTextContains(live.title).assertTextContains("1 tool call")
            .assertTextContains("+3").assertTextContains("−1").assertTextContains("0:05")
        composeRule.onNodeWithTag("line:tool").assertTextContains("git status").performClick()
        composeRule.runOnIdle { entries.value = listOf(live.copy(live = false), ConvoEntry.Reply("Ready")) }
        composeRule.onNodeWithText("line one", useUnmergedTree = true).assertIsDisplayed()
        composeRule.onNodeWithText(first.command, useUnmergedTree = true).assertIsDisplayed()
        assertEquals(listOf(live.title, first.command, first.result), findParts(live, MarkdownCache()))
        composeRule.onNodeWithTag("line:tool").performClick()
        composeRule.onNodeWithTag("line:tool").assertTextContains("git status")
        composeRule.onAllNodesWithText("line one", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun liveGroupPreviewsTheLastFourAndEarlierRunningCallsThenFolds() {
        val calls = (1..6).map { call("a$it", input = "input$it", result = if (it == 1) null else "ok") }
        val group = ConvoEntry.Group(calls, live = true)
        val entries = mutableStateOf<List<ConvoEntry>>(listOf(group))
        composeRule.setContent { ConversationView(entries.value) }
        composeRule.onAllNodesWithTag("line:tool", useUnmergedTree = true).assertCountEquals(5)
        composeRule.onNodeWithText("input1", useUnmergedTree = true).assertIsDisplayed()
        composeRule.onNodeWithText("1 earlier operation").assertIsDisplayed()
        composeRule.runOnIdle { entries.value = listOf(group.copy(live = false), ConvoEntry.Reply("Done")) }
        composeRule.onAllNodesWithTag("line:tool", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun groupOfThreeShowsCountAndHidesItsCallsUntilTapped() {
        setList(
            listOf(
                ConvoEntry.Group(
                    listOf(
                        call("g-a", name = "Read"),
                        call("g-b", name = "Grep"),
                        call("g-c", name = "Read"),
                    ),
                ),
            ),
        )

        composeRule.onNodeWithTag("line:run").assertTextContains("3 tool calls").assertTextContains("Read ×2, Grep")
        composeRule.onAllNodesWithTag("line:tool", useUnmergedTree = true).assertCountEquals(0)

        composeRule.onNodeWithTag("line:run").performClick()
        composeRule.onAllNodesWithTag("line:tool", useUnmergedTree = true).assertCountEquals(3)
    }

    @Test
    fun runDrawsOneDotPerCall() {
        setList(
            listOf(
                ConvoEntry.Group(
                    listOf(
                        call("d-a", result = "synthetic output"),
                        call("d-b", result = "synthetic failure", error = true),
                        call("d-c"),
                    ),
                ),
            ),
        )

        composeRule.onAllNodesWithTag("dot", useUnmergedTree = true).assertCountEquals(3)
    }

    @Test
    fun expandedRowStaysExpandedWhenEntriesGainATrailingReply() {
        val entries = mutableStateOf(
            listOf(
                ConvoEntry.Reply("synthetic oldest reply"),
                ConvoEntry.Tool(call("keep-1", result = "synthetic kept output")),
            ),
        )
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries.value) }
        }

        composeRule.onNodeWithTag("line:tool").performClick()
        composeRule.onNodeWithText("synthetic kept output").assertIsDisplayed()

        // The poll's window slides: the oldest entry drops off and a new one arrives, so the
        // expanded row moves from index 1 to index 0. A positional key would lose it.
        composeRule.runOnIdle {
            entries.value = entries.value.drop(1) + ConvoEntry.Reply("synthetic trailing reply")
        }

        composeRule.onNodeWithText("synthetic trailing reply").assertIsDisplayed()
        composeRule.onNodeWithText("synthetic kept output").assertIsDisplayed()
    }

    @Test
    fun compactionRuleShowsItsTriggerAndTokensAsDetail() {
        setList(listOf(ConvoEntry.Compaction("auto", 611_000L, "synthetic summary", NOV_14_2213_UTC)))

        composeRule.onNodeWithTag("rule:compaction").assertTextContains("COMPACTED").assertTextContains("auto · 611k tokens")
    }

    @Test
    fun compactionRuleOmitsEmptyDetailParts() {
        setList(
            listOf(
                ConvoEntry.Compaction("manual", 0L, "synthetic summary one"),
                ConvoEntry.Compaction("", 611_999L, "synthetic summary two"),
                ConvoEntry.Compaction("", 0L, "synthetic summary three"),
            ),
        )

        composeRule.onAllNodesWithTag("rule:compaction")[0].assertTextContains("manual")
        composeRule.onAllNodesWithTag("rule:compaction")[1].assertTextContains("611k tokens")
        composeRule.onAllNodesWithTag("rule:compaction")[2].assertTextContains("COMPACTED")
        composeRule.onAllNodesWithText("tokens", substring = true, useUnmergedTree = true).assertCountEquals(1)
        composeRule.onAllNodesWithText(" · ", substring = true, useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun compactionRuleOpensItsSummaryOnATapAndClosesOnTheNextTap() {
        inUtc()
        setList(listOf(ConvoEntry.Compaction("auto", 611_000L, "synthetic compaction summary", NOV_14_2213_UTC)))

        composeRule.onAllNodesWithText("synthetic compaction summary").assertCountEquals(0)
        composeRule.onNodeWithTag("rule:compaction").performClick()
        composeRule.onNodeWithText("synthetic compaction summary").assertIsDisplayed()
        composeRule.onNodeWithTag("rule:compaction").performClick()
        composeRule.onAllNodesWithText("synthetic compaction summary").assertCountEquals(0)
    }

    @Test
    fun newDividerSitsBeforeANewerCompactionBar() {
        setSeen(
            listOf(
                ConvoEntry.Reply("synthetic earlier reply", EARLIER_TIME),
                ConvoEntry.Compaction("auto", 0L, "synthetic summary", LATER_TIME),
            ),
            seen = SEEN_TIME,
        )

        assertDividerBefore(below = 1)
        assertTintFromRow(from = 1, count = 2)
    }

    private fun setSeen(entries: List<ConvoEntry>, seen: Long?) {
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries, seen = seen) }
        }
    }

    /** The divider sits between the bottom of entry row [below] - 1 and the top of entry row [below]. */
    private fun assertDividerBefore(below: Int) {
        composeRule.onAllNodesWithTag("rule:new").assertCountEquals(1)
        composeRule.onNodeWithTag("rule:new").assertTextContains("NEW SINCE YOU LOOKED")
        val divider = composeRule.onNodeWithTag("rule:new").fetchSemanticsNode().boundsInRoot
        val row = composeRule.onNodeWithTag("entry-row:$below").fetchSemanticsNode().boundsInRoot
        assertTrue("the divider ends above entry row $below", divider.bottom <= row.top + 1f)
        if (below > 0) {
            val previous = composeRule.onNodeWithTag("entry-row:${below - 1}").fetchSemanticsNode().boundsInRoot
            assertTrue("the divider starts below entry row ${below - 1}", divider.top >= previous.bottom - 1f)
        }
    }

    /** Entry rows from [from] on carry the new tint; the rows before it do not. */
    private fun assertTintFromRow(from: Int, count: Int) {
        for (index in 0 until count) {
            val row = composeRule.onNodeWithTag("entry-row:$index")
            if (index >= from) {
                row.assert(SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, NEW_LABEL))
            } else {
                row.assert(SemanticsMatcher.keyNotDefined(SemanticsProperties.StateDescription))
            }
        }
    }

    private fun assertNoDividerAndNoTint(count: Int) {
        composeRule.onAllNodesWithTag("rule:new").assertCountEquals(0)
        assertTintFromRow(from = count, count = count)
    }

    @Test
    fun newRuleSitsBeforeANewerPromptAndTintsTheRowsFromThereOn() {
        setSeen(
            listOf(
                ConvoEntry.Prompt("synthetic earlier prompt", EARLIER_TIME),
                ConvoEntry.Reply("synthetic later reply", LATER_TIME),
            ),
            seen = SEEN_TIME,
        )

        assertDividerBefore(below = 1)
        assertTintFromRow(from = 1, count = 2)
    }

    @Test
    fun newDividerSitsBeforeANewerToolAndTintsOlderRowsAfterIt() {
        setSeen(
            listOf(
                ConvoEntry.Reply("synthetic earlier reply", EARLIER_TIME),
                ConvoEntry.Tool(call("new-tool", result = "synthetic output", time = LATER_TIME)),
                ConvoEntry.Reply("synthetic after reply", EARLIER_TIME),
            ),
            seen = SEEN_TIME,
        )

        assertDividerBefore(below = 1)
        assertTintFromRow(from = 1, count = 3)
    }

    @Test
    fun newDividerSitsBeforeAGroupWhoseNewestCallIsNewer() {
        setSeen(
            listOf(
                ConvoEntry.Reply("synthetic earlier reply", EARLIER_TIME),
                ConvoEntry.Group(
                    listOf(
                        call("g-a", time = EARLIER_TIME),
                        call("g-b", time = LATER_TIME),
                        call("g-c", time = EARLIER_TIME),
                    ),
                ),
            ),
            seen = SEEN_TIME,
        )

        assertDividerBefore(below = 1)
        assertTintFromRow(from = 1, count = 2)
    }

    @Test
    fun noDividerWhenTheSeenTimeIsAtOrAfterTheNewestEntry() {
        val entries = listOf(
            ConvoEntry.Reply("synthetic earlier reply", EARLIER_TIME),
            ConvoEntry.Tool(call("seen-tool", time = LATER_TIME)),
        )
        val seen = mutableStateOf<Long?>(LATER_TIME)
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries, seen = seen.value) }
        }
        assertNoDividerAndNoTint(count = entries.size)

        composeRule.runOnIdle { seen.value = LATER_TIME + 1_000L }
        assertNoDividerAndNoTint(count = entries.size)
    }

    @Test
    fun noDividerWithoutASeenTime() {
        val entries = listOf(
            ConvoEntry.Reply("synthetic earlier reply", EARLIER_TIME),
            ConvoEntry.Tool(call("unseen-tool", time = LATER_TIME)),
        )
        setSeen(entries, seen = null)

        assertNoDividerAndNoTint(count = entries.size)
    }

    @Test
    fun aTimeZeroEntryIsNeverNewerEvenPastAnEarlierSeenTime() {
        val entries = listOf(ConvoEntry.Reply("synthetic untimed reply"), ConvoEntry.Tool(call("untimed-tool")))
        setSeen(entries, seen = -1L)

        assertNoDividerAndNoTint(count = entries.size)
    }

    @Test
    fun opensAtTheNewDividerAndNotTheNewestEntry() {
        val entries = (1..40).map { ConvoEntry.Reply("synthetic reply %02d".format(it), it * 100L) }
        setSeen(entries, seen = SEEN_TIME)

        // Replies 21 to 40 are newer; the divider rides in item 20 (reply 21), which opens at the top.
        composeRule.onNodeWithTag("rule:new").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic reply 40").assertCountEquals(0)
        val listTop = composeRule.onNodeWithTag("conversation-list").fetchSemanticsNode().boundsInRoot.top
        val dividerTop = composeRule.onNodeWithTag("rule:new").fetchSemanticsNode().boundsInRoot.top
        assertEquals(listTop, dividerTop, 1f)
    }

    @Test
    fun whenEveryEntryIsNewerTheViewOpensAtTheFirstEntry() {
        val entries = (1..40).map { ConvoEntry.Reply("synthetic reply %02d".format(it), LATER_TIME + it) }
        setSeen(entries, seen = SEEN_TIME)

        composeRule.onNodeWithTag("rule:new").assertIsDisplayed()
        composeRule.onNodeWithText("synthetic reply 01").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic reply 40").assertCountEquals(0)
    }

    @Test
    fun aLaterEntryOrSeenTimeLeavesTheLandingAlone() {
        val entries = mutableStateOf((1..40).map { ConvoEntry.Reply("synthetic reply %02d".format(it), it * 100L) })
        val seen = mutableStateOf<Long?>(SEEN_TIME)
        composeRule.setContent {
            MaterialTheme {
                val state = rememberLazyListState()
                list = state
                ConversationView(entries = entries.value, listState = state, seen = seen.value)
            }
        }
        composeRule.waitForIdle()
        assertEquals(20, list.firstVisibleItemIndex)
        // The reader moves on from the landing; a later entry or seen time must not take them back.
        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(25)
        composeRule.waitForIdle()
        val held = list.firstVisibleItemIndex
        assertNotEquals(20, held)

        composeRule.runOnIdle {
            entries.value = entries.value + ConvoEntry.Reply("synthetic reply 41", 4_100L)
        }
        composeRule.waitForIdle()
        assertEquals(held, list.firstVisibleItemIndex)

        composeRule.runOnIdle { seen.value = 2_050L }
        composeRule.waitForIdle()
        assertEquals(held, list.firstVisibleItemIndex)
    }

    @Test
    fun aShortLandedConversationFollowsANewTallReplyIntoView() {
        val entries = mutableStateOf(
            listOf(
                ConvoEntry.Reply("synthetic reply 01", EARLIER_TIME),
                ConvoEntry.Reply("synthetic reply 02", LATER_TIME),
            ),
        )
        composeRule.setContent {
            MaterialTheme {
                val state = rememberLazyListState()
                list = state
                ConversationView(entries = entries.value, listState = state, seen = SEEN_TIME)
            }
        }
        composeRule.onNodeWithTag("rule:new").assertIsDisplayed()

        composeRule.runOnIdle {
            entries.value = entries.value + ConvoEntry.Reply(tallReply("synthetic tall A"), LATER_TIME + 1_000)
        }

        assertEndOfReplyInView(tallReply("synthetic tall A"))
    }

    @Test
    fun footerShowsBelowTheLastEntry() {
        composeRule.setContent {
            MaterialTheme {
                ConversationView(
                    entries = listOf(ConvoEntry.Reply("synthetic last reply")),
                    footer = { Text("synthetic footer") },
                )
            }
        }

        val replyBottom = composeRule.onNodeWithText("synthetic last reply").fetchSemanticsNode().boundsInRoot.bottom
        val footerTop = composeRule.onNodeWithText("synthetic footer").fetchSemanticsNode().boundsInRoot.top
        assertTrue(footerTop >= replyBottom)
    }

    @Test
    fun conversationDrawsNoWorkingMarkWithEntriesAndAFooter() {
        composeRule.setContent {
            MaterialTheme {
                ConversationView(
                    entries = listOf(ConvoEntry.Reply("synthetic last reply")),
                    footer = { Text("synthetic footer") },
                )
            }
        }

        composeRule.onAllNodesWithTag("working-mark").assertCountEquals(0)
        composeRule.onAllNodesWithText("Claude is still working").assertCountEquals(0)
    }

    private fun waitingRow(text: String, label: String): SemanticsNodeInteraction =
        composeRule.onNode(
            hasTestTag("waiting-row") and hasAnyDescendant(hasText(text)) and hasAnyDescendant(hasText(label)),
        )

    @Test
    fun waitingRowsDrawInOrderBelowTheLastEntryAndAboveTheFooter() {
        setList(
            listOf(ConvoEntry.Reply("synthetic last reply")),
            footer = { Text("synthetic footer") },
            waiting = listOf(
                WaitingItem("synthetic first queued", 300L, false),
                WaitingItem("synthetic second queued", 301L, false),
            ),
        )

        composeRule.onAllNodesWithTag("waiting-row").assertCountEquals(2)
        composeRule.onAllNodesWithText("WAITING").assertCountEquals(2)
        val replyBottom = composeRule.onNodeWithText("synthetic last reply").fetchSemanticsNode().boundsInRoot.bottom
        val first = waitingRow("synthetic first queued", "WAITING").fetchSemanticsNode().boundsInRoot
        val second = waitingRow("synthetic second queued", "WAITING").fetchSemanticsNode().boundsInRoot
        val footerTop = composeRule.onNodeWithText("synthetic footer").fetchSemanticsNode().boundsInRoot.top
        assertTrue(first.top >= replyBottom)
        assertTrue(second.top >= first.bottom)
        assertTrue(footerTop >= second.bottom)
    }

    @Test
    fun canceledWaitingItemReadsNotDeliveredAndNotWaiting() {
        setList(
            listOf(ConvoEntry.Reply("synthetic last reply")),
            waiting = listOf(WaitingItem("synthetic cleared", 300L, true)),
        )

        waitingRow("synthetic cleared", "NOT DELIVERED").assertIsDisplayed()
        composeRule.onAllNodesWithText("WAITING").assertCountEquals(0)
    }

    @Test
    fun noWaitingRowWhenNothingIsQueued() {
        setList(listOf(ConvoEntry.Reply("synthetic last reply")), waiting = emptyList())

        composeRule.onAllNodesWithTag("waiting-row").assertCountEquals(0)
    }

    @Test
    fun waitingItemsWithIdenticalTextAndTimeBothDisplay() {
        setList(
            listOf(ConvoEntry.Reply("synthetic last reply")),
            waiting = listOf(
                WaitingItem("synthetic twin", 300L, false),
                WaitingItem("synthetic twin", 300L, false),
            ),
        )

        composeRule.onAllNodesWithText("synthetic twin").assertCountEquals(2)
    }

    // Hard line breaks make the message three lines whatever the font's widths.
    private val longQueued =
        "synthetic long queued, first line\nsynthetic long queued, second line\nsynthetic long queued, third line"

    /** The text layout of the message [text], read from the unmerged tree. */
    private fun waitingLayout(text: String): TextLayoutResult {
        val node = composeRule.onNode(hasText(text), useUnmergedTree = true).fetchSemanticsNode()
        val results = mutableListOf<TextLayoutResult>()
        node.config[SemanticsActions.GetTextLayoutResult].action!!.invoke(results)
        return results.single()
    }

    @Test
    fun longWaitingMessageDrawsOneLineAndItsRowIsNoTallerThanAShortOne() {
        setList(
            listOf(ConvoEntry.Reply("synthetic last reply")),
            waiting = listOf(
                WaitingItem("synthetic short queued", 300L, false),
                WaitingItem(longQueued, 301L, false),
            ),
        )

        val shortRow = waitingRow("synthetic short queued", "WAITING").fetchSemanticsNode().boundsInRoot
        val longRow = waitingRow(longQueued, "WAITING").fetchSemanticsNode().boundsInRoot
        assertTrue("the long row is no taller than a one-line row", longRow.height <= shortRow.height + 1f)
        val layout = waitingLayout(longQueued)
        assertEquals(1, layout.lineCount)
        assertTrue(layout.hasVisualOverflow)
    }

    @Test
    fun tapShowsTheWholeWaitingMessageAndASecondTapFoldsIt() {
        setList(
            listOf(ConvoEntry.Reply("synthetic last reply")),
            waiting = listOf(WaitingItem(longQueued, 300L, false)),
        )

        assertEquals(1, waitingLayout(longQueued).lineCount)
        waitingRow(longQueued, "WAITING").performClick()
        val open = waitingLayout(longQueued)
        assertEquals(3, open.lineCount)
        assertEquals("the last line ends where the message ends", longQueued.length, open.getLineEnd(2))

        waitingRow(longQueued, "WAITING").performClick()
        assertEquals(1, waitingLayout(longQueued).lineCount)
    }

    @Test
    fun anOpenWaitingRowStaysOnItsMessageWhenTheQueueAheadOfItIsDelivered() {
        val waiting = mutableStateOf(
            listOf(WaitingItem("synthetic first queued", 300L, false), WaitingItem(longQueued, 301L, false)),
        )
        composeRule.setContent {
            MaterialTheme {
                ConversationView(entries = listOf(ConvoEntry.Reply("synthetic last reply")), waiting = waiting.value)
            }
        }

        assertEquals(1, waitingLayout(longQueued).lineCount)
        waitingRow(longQueued, "WAITING").performClick()
        assertEquals(3, waitingLayout(longQueued).lineCount)

        composeRule.runOnIdle {
            waiting.value = listOf(WaitingItem(longQueued, 301L, false))
        }
        composeRule.waitForIdle()
        assertEquals(3, waitingLayout(longQueued).lineCount)
    }

    @Test
    fun fiveQueuedDrawThreeRowsAndAMoreRowForTheRest() {
        setList(
            listOf(ConvoEntry.Reply("synthetic last reply")),
            waiting = (1..5).map { index -> WaitingItem("synthetic queued $index", 300L + index, false) },
        )

        composeRule.onAllNodesWithTag("waiting-row").assertCountEquals(3)
        composeRule.onAllNodesWithText("WAITING").assertCountEquals(3)
        waitingRow("synthetic queued 3", "WAITING").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic queued 4").assertCountEquals(0)
        composeRule.onAllNodesWithText("synthetic queued 5").assertCountEquals(0)
        composeRule.onAllNodesWithTag("waiting-more").assertCountEquals(1)
        composeRule.onNodeWithText("+2 more").assertIsDisplayed()
    }

    @Test
    fun threeQueuedDrawNoMoreRow() {
        setList(
            listOf(ConvoEntry.Reply("synthetic last reply")),
            waiting = (1..3).map { index -> WaitingItem("synthetic queued $index", 300L + index, false) },
        )

        composeRule.onAllNodesWithTag("waiting-row").assertCountEquals(3)
        composeRule.onAllNodesWithTag("waiting-more").assertCountEquals(0)
        composeRule.onAllNodesWithText("more", substring = true).assertCountEquals(0)
    }

    @Test
    fun atTheBottomANewMoreRowComesIntoView() {
        val entries = replies(1, 40)
        val waiting = mutableStateOf(emptyList<WaitingItem>())
        composeRule.setContent {
            MaterialTheme {
                val state = rememberLazyListState()
                list = state
                ConversationView(entries = entries, listState = state, waiting = waiting.value)
            }
        }

        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()
        composeRule.runOnIdle {
            waiting.value = (1..5).map { index -> WaitingItem("synthetic queued $index", 300L + index, false) }
        }

        composeRule.waitForIdle()
        assertFalse("the list can still scroll forward", list.canScrollForward)
        val listBottom = composeRule.onNodeWithTag("conversation-list").fetchSemanticsNode().boundsInRoot.bottom
        val moreBottom = composeRule.onNodeWithTag("waiting-more").fetchSemanticsNode().boundsInRoot.bottom
        assertTrue("the more row's end is below the list's end", moreBottom <= listBottom + 1f)
    }

    @Test
    fun atTheBottomANewWaitingRowComesIntoView() {
        val entries = replies(1, 40)
        val waiting = mutableStateOf(emptyList<WaitingItem>())
        composeRule.setContent {
            MaterialTheme {
                val state = rememberLazyListState()
                list = state
                ConversationView(entries = entries, listState = state, waiting = waiting.value)
            }
        }

        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()
        composeRule.runOnIdle {
            waiting.value = listOf(WaitingItem("synthetic queued", 300L, false))
        }

        composeRule.waitForIdle()
        assertFalse("the list can still scroll forward", list.canScrollForward)
        val listBottom = composeRule.onNodeWithTag("conversation-list").fetchSemanticsNode().boundsInRoot.bottom
        val rowBottom = waitingRow("synthetic queued", "WAITING").fetchSemanticsNode().boundsInRoot.bottom
        assertTrue("the new row's end is below the list's end", rowBottom <= listBottom + 1f)
    }

    private fun replies(from: Int, to: Int): List<ConvoEntry> =
        (from..to).map { ConvoEntry.Reply("synthetic reply %02d".format(it)) }

    @Test
    fun opensAtTheNewestReplyAndNotTheOldest() {
        setList(replies(1, 40))

        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic reply 01").assertCountEquals(0)
    }

    @Test
    fun opensWithTheFooterDisplayedBelowATallLastReply() {
        val tallLastReply = List(100) { "synthetic line" }.joinToString("\n")
        setList(replies(1, 39) + ConvoEntry.Reply(tallLastReply), footer = { Text("synthetic footer") })

        composeRule.onNodeWithText("synthetic footer").assertIsDisplayed()
    }

    @Test
    fun atTheBottomANewReplyComesIntoView() {
        val entries = mutableStateOf(replies(1, 40))
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries.value) }
        }

        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()
        composeRule.runOnIdle {
            entries.value = entries.value + ConvoEntry.Reply("synthetic reply 41")
        }

        composeRule.onNodeWithText("synthetic reply 41").assertIsDisplayed()
    }

    @Test
    fun anInstantAccessibilityJumpAwayFromTheEndIsKeptWhenANewReplyArrives() {
        // An accessibility service's jump to a position scrolls in one step: started and ended with no frame
        // between, so nothing watching for a scroll to start and stop ever sees it. With the clock stopped across
        // the jump, the view must still see the reader leave the end from where the list now is.
        val entries = mutableStateOf(replies(1, 40))
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries.value) }
        }
        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()

        composeRule.mainClock.autoAdvance = false
        composeRule.onNodeWithTag("conversation-list").performSemanticsAction(SemanticsActions.ScrollToIndex) { it(0) }
        composeRule.waitForIdle()
        composeRule.mainClock.autoAdvance = true
        composeRule.onNodeWithText("synthetic reply 01").assertIsDisplayed()

        composeRule.runOnIdle { entries.value = entries.value + ConvoEntry.Reply("synthetic reply 41") }

        composeRule.onNodeWithText("synthetic reply 01").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic reply 41").assertCountEquals(0)
    }

    @Test
    fun afterTheReaderScrollsToTheTopANewReplyLeavesThePositionAlone() {
        val entries = mutableStateOf(replies(1, 40))
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries.value) }
        }

        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
        composeRule.onNodeWithText("synthetic reply 01").assertIsDisplayed()
        composeRule.runOnIdle {
            entries.value = entries.value + ConvoEntry.Reply("synthetic reply 41")
        }

        composeRule.onNodeWithText("synthetic reply 01").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic reply 41").assertCountEquals(0)
    }

    @Test
    @OptIn(androidx.compose.ui.test.ExperimentalTestApi::class)
    fun pagingKeysReachTheConversationFromAFocusedChild() {
        composeRule.setContent {
            val list = rememberLazyListState()
            var requests by remember { mutableStateOf(0) }
            MaterialTheme {
                Box(Modifier.conversationKeys(list, true) { requests++ }) {
                    ConversationView(entries = replies(1, 40), listState = list, endRequests = requests)
                    Box(Modifier.testTag("keyboard-target").focusable())
                }
            }
        }
        val child = composeRule.onNodeWithTag("keyboard-target")
        child.performSemanticsAction(SemanticsActions.RequestFocus)
        child.performKeyInput { pressKey(Key.PageUp) }
        composeRule.onNodeWithText("↓ Jump to latest").assertIsDisplayed()
        child.performKeyInput { pressKey(Key.PageDown) }
        assertEndInView("synthetic reply 40")
        child.performKeyInput { pressKey(Key.PageUp) }
        composeRule.onNodeWithText("↓ Jump to latest").assertIsDisplayed()
        child.performKeyInput { pressKey(Key.MoveEnd) }
        assertEndInView("synthetic reply 40")
        composeRule.onAllNodesWithText("↓ Jump to latest").assertCountEquals(0)
    }

    @Test
    fun jumpToLatestAppearsAwayFromTheEndAndResumesFollowing() {
        val entries = mutableStateOf(replies(1, 40))
        composeRule.setContent { MaterialTheme { ConversationView(entries = entries.value) } }
        composeRule.onAllNodesWithText("↓ Jump to latest").assertCountEquals(0)
        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
        composeRule.onNodeWithText("↓ Jump to latest").assertIsDisplayed().performClick()
        assertEndInView("synthetic reply 40")
        composeRule.onAllNodesWithText("↓ Jump to latest").assertCountEquals(0)
        composeRule.runOnIdle { entries.value = entries.value + ConvoEntry.Reply("synthetic reply 41") }
        assertEndInView("synthetic reply 41")
    }

    @Test
    fun aChangedEndRequestBringsTheEndIntoViewFromTheTop() {
        val requests = mutableStateOf(0)
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = replies(1, 40), endRequests = requests.value) }
        }

        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
        composeRule.onNodeWithText("synthetic reply 01").assertIsDisplayed()
        composeRule.runOnIdle { requests.value += 1 }

        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic reply 01").assertCountEquals(0)
        assertEndInView("synthetic reply 40")
    }

    @Test
    fun followingResumesAfterAnEndRequestSoANewReplyComesIntoView() {
        val entries = mutableStateOf(replies(1, 40))
        val requests = mutableStateOf(0)
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries.value, endRequests = requests.value) }
        }

        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
        composeRule.runOnIdle { requests.value += 1 }
        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()
        composeRule.runOnIdle {
            entries.value = entries.value + ConvoEntry.Reply("synthetic reply 41")
        }

        composeRule.onNodeWithText("synthetic reply 41").assertIsDisplayed()
        assertEndInView("synthetic reply 41")
    }

    @Test
    fun anUnchangedEndRequestMovesNothingWhenANewReplyArrives() {
        val entries = mutableStateOf(replies(1, 40))
        val requests = mutableStateOf(0)
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries.value, endRequests = requests.value) }
        }

        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
        composeRule.onNodeWithText("synthetic reply 01").assertIsDisplayed()
        composeRule.runOnIdle {
            entries.value = entries.value + ConvoEntry.Reply("synthetic reply 41")
        }

        composeRule.onNodeWithText("synthetic reply 01").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic reply 41").assertCountEquals(0)
    }

    /** The text's node ends within the conversation list's visible bottom edge. */
    private fun assertEndInView(text: String) {
        val listBottom = composeRule.onNodeWithTag("conversation-list").fetchSemanticsNode().boundsInRoot.bottom
        val textBottom = composeRule.onNodeWithText(text).fetchSemanticsNode().boundsInRoot.bottom
        assertTrue("the end of '$text' is below the list's end", textBottom <= listBottom + 1f)
    }

    @Test
    fun scrolledUpExpandedRowKeepsItsPlaceWhenTheWindowSlides() {
        val entries = mutableStateOf(
            replies(1, 19) + ConvoEntry.Tool(call("keep-1", result = "synthetic kept output")) + replies(21, 50),
        )
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries.value) }
        }

        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(19)
        composeRule.onNodeWithTag("line:tool").performClick()
        composeRule.onNodeWithText("synthetic kept output").assertIsDisplayed()
        val before = composeRule.onNodeWithTag("line:tool").fetchSemanticsNode().boundsInRoot.top

        // The poll's window slides: the oldest entry drops off and one reply arrives. Without keys
        // the row at the top position becomes a different entry and the expanded row moves up.
        composeRule.runOnIdle {
            entries.value = entries.value.drop(1) + ConvoEntry.Reply("synthetic appended reply")
        }

        val after = composeRule.onNodeWithTag("line:tool").fetchSemanticsNode().boundsInRoot.top
        assertEquals(before, after, 1f)
        composeRule.onNodeWithText("synthetic kept output").assertIsDisplayed()
    }

    @Test
    fun atTheBottomASlidWindowShowsTheAppendedReply() {
        val entries = mutableStateOf(replies(1, 50))
        composeRule.setContent {
            MaterialTheme { ConversationView(entries = entries.value) }
        }

        composeRule.onNodeWithText("synthetic reply 50").assertIsDisplayed()
        composeRule.runOnIdle {
            entries.value = entries.value.drop(1) + ConvoEntry.Reply("synthetic reply 51")
        }

        composeRule.onNodeWithText("synthetic reply 51").assertIsDisplayed()
    }

    private lateinit var list: LazyListState

    private fun setHoistedList(entries: MutableState<List<ConvoEntry>>) {
        composeRule.setContent {
            MaterialTheme {
                val state = rememberLazyListState()
                list = state
                ConversationView(entries = entries.value, listState = state)
            }
        }
    }

    private fun setSizedList(
        entries: MutableState<List<ConvoEntry>>,
        height: MutableState<Dp>,
        padding: MutableState<PaddingValues>,
    ) {
        composeRule.setContent {
            MaterialTheme {
                val state = rememberLazyListState()
                list = state
                Box(modifier = Modifier.height(height.value)) {
                    ConversationView(entries = entries.value, listState = state, contentPadding = padding.value)
                }
            }
        }
    }

    private fun tallReply(name: String): String =
        (listOf(name) + List(99) { "synthetic line" }).joinToString("\n")

    /** The list cannot scroll further, and the reply's end is inside the list's bounds. */
    private fun assertEndOfReplyInView(text: String) {
        composeRule.waitForIdle()
        assertFalse("the list can still scroll forward", list.canScrollForward)
        val listBottom = composeRule.onNodeWithTag("conversation-list").fetchSemanticsNode().boundsInRoot.bottom
        val replyBottom = composeRule.onNodeWithText(text).fetchSemanticsNode().boundsInRoot.bottom
        assertTrue("the reply's end is below the list's end", replyBottom <= listBottom + 1f)
    }

    @Test
    fun opensWithTheEndOfATallLastReplyInView() {
        val entries = mutableStateOf(replies(1, 39) + ConvoEntry.Reply(tallReply("synthetic tall A")))
        setHoistedList(entries)

        assertEndOfReplyInView(tallReply("synthetic tall A"))
    }

    @Test
    fun followsANewTallReplyAfterOpeningOnATallReply() {
        val entries = mutableStateOf(replies(1, 39) + ConvoEntry.Reply(tallReply("synthetic tall A")))
        setHoistedList(entries)
        assertEndOfReplyInView(tallReply("synthetic tall A"))

        composeRule.runOnIdle {
            entries.value = entries.value + ConvoEntry.Reply(tallReply("synthetic tall B"))
        }

        assertEndOfReplyInView(tallReply("synthetic tall B"))
    }

    @Test
    fun followsANewTallReplyInAWindowSlidByOne() {
        val entries = mutableStateOf(replies(1, 39) + ConvoEntry.Reply(tallReply("synthetic tall A")))
        setHoistedList(entries)
        assertEndOfReplyInView(tallReply("synthetic tall A"))

        composeRule.runOnIdle {
            entries.value = entries.value.drop(1) + ConvoEntry.Reply(tallReply("synthetic tall B"))
        }

        assertEndOfReplyInView(tallReply("synthetic tall B"))
    }

    @Test
    fun aReaderScrolledToATallReplyTopIsNotMovedByANewReply() {
        val entries = mutableStateOf(replies(1, 39) + ConvoEntry.Reply(tallReply("synthetic tall A")))
        setHoistedList(entries)

        // Index 39 is already partly visible at the end, so the reader first scrolls to the top.
        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(39)
        composeRule.waitForIdle()
        assertEquals(39, list.firstVisibleItemIndex)
        composeRule.onNodeWithText(tallReply("synthetic tall A")).assertIsDisplayed()
        composeRule.runOnIdle {
            entries.value = entries.value + ConvoEntry.Reply("synthetic appended reply")
        }

        composeRule.waitForIdle()
        assertEquals(39, list.firstVisibleItemIndex)
        composeRule.onAllNodesWithText("synthetic appended reply").assertCountEquals(0)
    }

    @Test
    fun aSlowDragOnToTheEndKeepsFollowingWhileAHeadAboveGrowsForIt() {
        // The list's head above it grows while the list follows the newest line and shrinks while it does not, as the
        // conversation head opens and folds. Each following change is recorded, so a fold and reopen within one drag
        // step shows even though the step settles open.
        val follows = mutableListOf<Boolean>()
        composeRule.setContent {
            MaterialTheme {
                var following by remember { mutableStateOf(true) }
                Column(modifier = Modifier.height(400.dp)) {
                    Box(modifier = Modifier.fillMaxWidth().height(if (following) 80.dp else 20.dp))
                    Box(modifier = Modifier.weight(1f)) {
                        ConversationView(
                            entries = replies(1, 40),
                            onFollowing = {
                                following = it
                                follows += it
                            },
                        )
                    }
                }
            }
        }
        val list = composeRule.onNodeWithTag("conversation-list")
        list.performScrollToIndex(20)
        composeRule.waitForIdle()
        assertEquals(false, follows.last())

        list.performTouchInput { down(center) }
        repeat(300) {
            list.performTouchInput { moveBy(Offset(0f, -4f)) }
            composeRule.waitForIdle()
        }
        list.performTouchInput { up() }
        composeRule.waitForIdle()

        val reached = follows.lastIndexOf(false) + 1
        assertTrue("the drag reached the newest line", reached in 1 until follows.size)
        assertEquals("following after the drag reached the end", listOf(true), follows.drop(reached).distinct())
        assertEquals("the drag left following only once, when it scrolled back", 1, follows.count { !it })
        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()
    }

    @Test
    fun anEmptyQuestionFooterSettlesAtTheBottomWhenTheHeaderFolds() {
        val padding = mutableStateOf(PaddingValues(top = 174.dp))
        val entries = replies(1, 40)
        composeRule.setContent {
            MaterialTheme {
                ConversationView(entries = entries, contentPadding = padding.value, footer = {})
            }
        }
        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()
        composeRule.runOnIdle { padding.value = PaddingValues(top = 84.dp) }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("synthetic reply 40").assertIsDisplayed()
    }

    @Test
    fun shrinkingTheViewportAtTheBottomKeepsTheEndOfTheTallReplyInView() {
        val entries = mutableStateOf(replies(1, 39) + ConvoEntry.Reply(tallReply("synthetic tall A")))
        val height = mutableStateOf(300.dp)
        setSizedList(entries, height, mutableStateOf(PaddingValues()))
        assertEndOfReplyInView(tallReply("synthetic tall A"))

        composeRule.runOnIdle { height.value = 200.dp }

        assertEndOfReplyInView(tallReply("synthetic tall A"))
    }

    @Test
    fun growingTheTopPaddingAtTheBottomKeepsTheEndOfTheTallReplyInView() {
        val entries = mutableStateOf(replies(1, 39) + ConvoEntry.Reply(tallReply("synthetic tall A")))
        val padding = mutableStateOf(PaddingValues())
        setSizedList(entries, mutableStateOf(300.dp), padding)
        assertEndOfReplyInView(tallReply("synthetic tall A"))

        composeRule.runOnIdle { padding.value = PaddingValues(top = 80.dp) }

        assertEndOfReplyInView(tallReply("synthetic tall A"))
    }

    @Test
    fun shrinkingTheViewportWhileScrolledToTheTopLeavesTheFirstItemInPlace() {
        val entries = mutableStateOf(replies(1, 39) + ConvoEntry.Reply(tallReply("synthetic tall A")))
        val height = mutableStateOf(300.dp)
        setSizedList(entries, height, mutableStateOf(PaddingValues()))

        composeRule.onNodeWithTag("conversation-list").performScrollToIndex(0)
        composeRule.waitForIdle()
        assertEquals(0, list.firstVisibleItemIndex)
        val before = composeRule.onNodeWithText("synthetic reply 01").fetchSemanticsNode().boundsInRoot.top

        composeRule.runOnIdle { height.value = 200.dp }

        composeRule.waitForIdle()
        assertEquals(0, list.firstVisibleItemIndex)
        val after = composeRule.onNodeWithText("synthetic reply 01").fetchSemanticsNode().boundsInRoot.top
        assertEquals(before, after, 1f)
    }

    @Test
    fun repliesWithIdenticalTextAndTimeBothDisplay() {
        setList(
            replies(1, 39) +
                listOf(ConvoEntry.Reply("synthetic twin", 300L), ConvoEntry.Reply("synthetic twin", 300L)),
        )

        composeRule.onAllNodesWithText("synthetic twin").assertCountEquals(2)
    }

    @Test
    fun eachNoticeDrawsItsLineWithItsLabelAndText() {
        setList(
            listOf(
                ConvoEntry.Notice("compaction", "", false),
                ConvoEntry.Notice("interrupted", "", false),
                ConvoEntry.Notice("task", "synthetic task line", false),
                ConvoEntry.Notice("teammate", "synthetic summary one\nsynthetic summary two", false),
            ),
        )

        composeRule.onAllNodesWithTag("line:notice").assertCountEquals(4)
        composeRule.onAllNodesWithTag("line:notice")[0].assertTextContains("CONTEXT COMPACTED")
        composeRule.onAllNodesWithTag("line:notice")[1].assertTextContains("INTERRUPTED")
        composeRule.onAllNodesWithTag("line:notice")[2].assertTextContains("TASK").assertTextContains("synthetic task line")
        composeRule.onAllNodesWithTag("line:notice")[3].assertTextContains("TEAMMATE")
        composeRule.onAllNodesWithText("✗", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun failedTaskNoticeShowsCross() {
        setList(listOf(ConvoEntry.Notice("task", "synthetic failed task", true)))

        composeRule.onNodeWithTag("line:notice").assertTextContains("synthetic failed task").assertTextContains("✗")
    }

    @Test
    fun noticeTextIsShownAsWrittenAndNotAsMarkdown() {
        val raw = "**synthetic** `task` [link](https://example.com)"
        setList(listOf(ConvoEntry.Notice("task", raw, false)))

        composeRule.onNodeWithText(raw, useUnmergedTree = true).assertIsDisplayed()
    }

    private lateinit var scope: CoroutineScope
    private val readWindowHeight = 400.dp

    private fun timedReplies(from: Int, to: Int): List<ConvoEntry> =
        (from..to).map { ConvoEntry.Reply("synthetic reply %02d".format(it), it * 100L) }

    /** A window of [readWindowHeight] that opens at the end of [entries]; the clock is held still. */
    private fun setReadList(
        entries: MutableState<List<ConvoEntry>>,
        reads: MutableList<Long>,
        footer: (@Composable () -> Unit)? = null,
        contentPadding: PaddingValues = PaddingValues(),
    ) {
        composeRule.mainClock.autoAdvance = false
        composeRule.setContent {
            MaterialTheme {
                val state = rememberLazyListState()
                list = state
                scope = rememberCoroutineScope()
                Box(modifier = Modifier.height(readWindowHeight)) {
                    ConversationView(
                        entries = entries.value,
                        listState = state,
                        contentPadding = contentPadding,
                        footer = footer,
                        onRead = { reads.add(it) },
                    )
                }
            }
        }
        composeRule.waitForIdle()
    }

    private fun scrollListBy(pixels: Float) {
        composeRule.runOnIdle { scope.launch { list.scrollBy(pixels) } }
        composeRule.mainClock.advanceTimeByFrame()
        composeRule.waitForIdle()
    }

    @Test
    fun approachingTheEndSnapsAndAFollowingReaderSurvivesComposerGrowth() {
        val height = mutableStateOf(480.dp)
        val entries = replies(1, 40)
        composeRule.setContent {
            MaterialTheme {
                list = rememberLazyListState()
                scope = rememberCoroutineScope()
                Box(Modifier.height(height.value)) {
                    ConversationView(entries = entries, listState = list)
                }
            }
        }
        composeRule.waitForIdle()
        scrollListBy(-240f)
        assertTrue(list.canScrollForward)
        scrollListBy(165f)
        assertFalse(list.canScrollForward)
        composeRule.runOnIdle { height.value = 160.dp }
        composeRule.waitForIdle()
        assertFalse(list.canScrollForward)
        composeRule.onAllNodesWithText("Jump to latest").assertCountEquals(0)
    }

    @Test
    fun aRowIsReadAtOneSecondOnScreenAndNotBefore() {
        val entries = mutableStateOf(listOf<ConvoEntry>(ConvoEntry.Reply("synthetic dwell reply", 500L)))
        val reads = mutableListOf<Long>()
        setReadList(entries, reads)

        composeRule.mainClock.advanceTimeBy(999, ignoreFrameDuration = true)
        assertTrue("unread at 999 ms", reads.isEmpty())
        composeRule.mainClock.advanceTimeBy(1, ignoreFrameDuration = true)
        assertEquals(listOf(500L), reads)
    }

    @Test
    fun aCompactionBarIsReadAtOneSecondOnScreen() {
        val entries = mutableStateOf(listOf<ConvoEntry>(ConvoEntry.Compaction("auto", 0L, "synthetic summary", 500L)))
        val reads = mutableListOf<Long>()
        setReadList(entries, reads)

        composeRule.mainClock.advanceTimeBy(999, ignoreFrameDuration = true)
        assertTrue("unread at 999 ms", reads.isEmpty())
        composeRule.mainClock.advanceTimeBy(1, ignoreFrameDuration = true)
        assertEquals(listOf(500L), reads)
    }

    @Test
    fun rowsScrolledPastWithinASecondAreNeverReported() {
        val entries = mutableStateOf(timedReplies(1, 40))
        val reads = mutableListOf<Long>()
        setReadList(entries, reads)

        composeRule.mainClock.advanceTimeBy(500)
        composeRule.runOnIdle { scope.launch { list.scrollToItem(0) } }
        composeRule.mainClock.advanceTimeBy(1_000)

        assertTrue("the rows at the top, on screen a second, are read", reads.isNotEmpty())
        assertTrue("no row scrolled past within a second is read", reads.all { it < 3_000L })
    }

    @Test
    fun aTallReplyIsReadWhenHalfTheWindowShowsForASecond() {
        val entries = mutableStateOf(listOf<ConvoEntry>(ConvoEntry.Reply(tallReply("synthetic tall"), 700L)))
        val reads = mutableListOf<Long>()
        // The footer leaves 250 dp of the window below the reply: half of it shows.
        setReadList(entries, reads, footer = { Box(modifier = Modifier.height(150.dp)) })

        composeRule.mainClock.advanceTimeBy(999, ignoreFrameDuration = true)
        assertTrue("unread at 999 ms", reads.isEmpty())
        composeRule.mainClock.advanceTimeBy(1, ignoreFrameDuration = true)
        assertEquals(listOf(700L), reads)
    }

    @Test
    fun aTallReplyIsNotReadWhenLessThanHalfTheWindowShows() {
        val entries = mutableStateOf(listOf<ConvoEntry>(ConvoEntry.Reply(tallReply("synthetic tall"), 700L)))
        val reads = mutableListOf<Long>()
        // The footer leaves 150 dp of the window below the reply: less than half of it shows.
        setReadList(entries, reads, footer = { Box(modifier = Modifier.height(250.dp)) })

        composeRule.mainClock.advanceTimeBy(2_000)
        assertTrue("less than half shows for two seconds", reads.isEmpty())
    }

    @Test
    fun aTallReplyIsReadAgainstTheWindowBetweenTheContentPadding() {
        val entries = mutableStateOf(listOf<ConvoEntry>(ConvoEntry.Reply(tallReply("synthetic tall"), 700L)))
        val reads = mutableListOf<Long>()
        // The top padding leaves a 300 dp window; the footer leaves 160 dp of it to the reply, over half.
        setReadList(
            entries,
            reads,
            footer = { Box(modifier = Modifier.height(140.dp)) },
            contentPadding = PaddingValues(top = 100.dp),
        )

        composeRule.mainClock.advanceTimeBy(1_000, ignoreFrameDuration = true)
        assertEquals(listOf(700L), reads)
    }

    @Test
    fun aShortRowWithUnderHalfShowingIsNotReported() {
        val entries = mutableStateOf(timedReplies(1, 40))
        val reads = mutableListOf<Long>()
        setReadList(entries, reads)
        composeRule.mainClock.advanceTimeBy(500)

        val rowHeight = composeRule.onNodeWithTag("entry-row:39").fetchSemanticsNode().boundsInRoot.height
        scrollListBy(-0.75f * rowHeight)

        val row = composeRule.onNodeWithTag("entry-row:39").fetchSemanticsNode().boundsInRoot
        val window = composeRule.onNodeWithTag("conversation-list").fetchSemanticsNode().boundsInRoot
        val shown = minOf(row.bottom, window.bottom) - maxOf(row.top, window.top)
        assertTrue("part of the row still shows", shown > 0f)
        assertTrue("less than half of the row shows", shown * 2 < rowHeight)

        composeRule.mainClock.advanceTimeBy(2_000)
        assertFalse("the partly shown row is not read", reads.contains(4_000L))
    }

    @Test
    fun anEqualListRedeliveredMidCountDoesNotRestartIt() {
        // A never-equal policy hands the view a new, equal list on every set; the default would swallow it.
        val entries = mutableStateOf(
            listOf<ConvoEntry>(ConvoEntry.Reply("synthetic dwell reply", 500L)),
            neverEqualPolicy(),
        )
        val reads = mutableListOf<Long>()
        setReadList(entries, reads)

        composeRule.mainClock.advanceTimeBy(600, ignoreFrameDuration = true)
        composeRule.runOnIdle { entries.value = listOf(ConvoEntry.Reply("synthetic dwell reply", 500L)) }
        // The view takes the new, equal list on the recomposition that idling runs; the count must carry on to 1000 ms.
        composeRule.waitForIdle()
        composeRule.mainClock.advanceTimeBy(999 - composeRule.mainClock.currentTime, ignoreFrameDuration = true)
        assertTrue("unread at 999 ms", reads.isEmpty())
        composeRule.mainClock.advanceTimeBy(1, ignoreFrameDuration = true)
        assertEquals(listOf(500L), reads)
    }

    @Test
    fun aDayRuleAloneIsNeverReported() {
        val entries = mutableStateOf(listOf<ConvoEntry>(ConvoEntry.Day(500L)))
        val reads = mutableListOf<Long>()
        setReadList(entries, reads)

        composeRule.mainClock.advanceTimeBy(3_000)
        assertTrue(reads.isEmpty())
    }

    @Test
    fun readTimesOnlyGrowAndAnUntimedRowIsNeverReported() {
        val entries = mutableStateOf(
            listOf<ConvoEntry>(
                ConvoEntry.Reply("synthetic untimed reply"),
                ConvoEntry.Reply("synthetic early reply", 300L),
                ConvoEntry.Reply("synthetic late reply", 900L),
            ),
        )
        val reads = mutableListOf<Long>()
        setReadList(entries, reads)

        composeRule.mainClock.advanceTimeBy(1_000)
        assertEquals(900L, reads.lastOrNull())
        assertTrue("reads only grow", reads.zipWithNext().all { (earlier, later) -> later > earlier })
        assertFalse("a row with no time is never reported", 0L in reads)
    }

    @Test
    fun briefShowsAsOneFoldedLineAndItsTextOnATapAndClosesOnTheNextTap() {
        val entry = ConvoEntry.Brief("synthetic brief text", NOV_14_2213_UTC)
        setList(listOf(entry))

        composeRule.onNodeWithText("Brief").assertIsDisplayed()
        composeRule.onNodeWithText("from the engine").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic brief text").assertCountEquals(0)
        composeRule.onNodeWithTag("line:fold").performClick()
        composeRule.onNodeWithText("synthetic brief text").assertIsDisplayed()
        composeRule.onNodeWithTag("line:fold").performClick()
        composeRule.onAllNodesWithText("synthetic brief text").assertCountEquals(0)
    }

    @Test
    fun checkRoundDrawsAsAChecksBlockWithTheChipsOfItsRoundFromTheHandedChecks() {
        val checks = listOf(
            StepCheckRow(round = 1, name = "synthetic lint", ok = false, stdout = "", stderr = ""),
            StepCheckRow(round = 2, name = "synthetic test", ok = true, stdout = "", stderr = ""),
        )
        composeRule.setContent {
            MaterialTheme {
                ConversationView(
                    entries = listOf(ConvoEntry.Check(2, "synthetic send-back")),
                    checks = checks,
                )
            }
        }

        composeRule.onNodeWithTag("block:checks").assertIsDisplayed()
        composeRule.onNodeWithText("round 2 from the engine").assertIsDisplayed()
        composeRule.onNodeWithText("synthetic test").assertIsDisplayed()
        composeRule.onAllNodesWithText("synthetic lint").assertCountEquals(0)
        composeRule.onNodeWithText("synthetic send-back").assertIsDisplayed()
        composeRule.onNodeWithTag("block:checks").assert(
            hasAnyDescendant(hasTestTag("rail") and SemanticsMatcher.expectValue(ShapeToneKey, "ok")),
        )
        composeRule.onAllNodesWithText("YOU").assertCountEquals(0)
    }
}
