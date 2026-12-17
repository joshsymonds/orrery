package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsNode
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.text.TextLayoutResult
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// The second line of an inbox conversation row on Android: the stored conversation summary, at most two lines, except for
// a row whose host is offline, unbound, waiting, failed or running a tool, which keeps today's one line. Each test reads the
// texts the row draws, in order, from the unmerged tree; the title and the age are always there.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class RowSummaryLineTest {
    private companion object {
        const val NOW = 100_000L
        const val CONVO_KEY = "session:s1"
        const val TITLE = "Lamp"
        const val AGE = "2m"
        const val SUMMARY = "Plans the rota export and waits for the parser fix."
        const val LAST_WORDS = "Build broke on the rota parser."
        const val WAITS_ON_YOU = "waits on you"
        const val TOOL_LINE = "Shell ls -la · 0:46"

        // Hard line breaks make the summary four lines whatever the font's widths.
        const val FOUR_LINES =
            "synthetic summary, first line\nsynthetic summary, second line\nsynthetic summary, third line\nsynthetic summary, fourth line"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun paneOf(
        state: String,
        headless: Boolean,
        summary: String = "",
        conversationSummary: String = "",
        tool: String = "",
    ) = Pane(
        id = "s1",
        host = "laptop",
        session = "",
        window = 0,
        pane = 0,
        cwd = "/home/user/lighthouse",
        command = "",
        state = state,
        summary = summary,
        label = TITLE,
        changed = NOW - 120,
        seen = 0L,
        question = "",
        questionHash = "",
        tool = tool,
        headless = headless,
        orreryId = "conv-1",
        conversationSummary = conversationSummary,
    )

    private fun setRow(pane: Pane) {
        composeRule.setContent {
            ConvoRowItem(
                convo = Convo(key = CONVO_KEY, pane = pane, hung = emptyList(), folded = emptyList()),
                now = NOW,
                foldOpen = false,
                onFold = {},
                onOpen = {},
                onLongPress = {},
            )
        }
    }

    /** The texts the conversation's row draws, in draw order. */
    private fun textsOfRow(): List<String> {
        val row = composeRule.onNodeWithTag("convo:$CONVO_KEY", useUnmergedTree = true).fetchSemanticsNode()
        return textsUnder(row)
    }

    private fun textsUnder(node: SemanticsNode): List<String> = node.children.flatMap { child ->
        listOfNotNull(child.config.getOrNull(SemanticsProperties.Text)?.joinToString("") { it.text }) + textsUnder(child)
    }

    /** The text layout of the text [text], read from the unmerged tree. */
    private fun layoutOf(text: String): TextLayoutResult {
        val node = composeRule.onNodeWithText(text, useUnmergedTree = true).fetchSemanticsNode()
        val results = mutableListOf<TextLayoutResult>()
        node.config[SemanticsActions.GetTextLayoutResult].action!!.invoke(results)
        return results.single()
    }

    @Test
    fun anIdlePaneRowDrawsItsSummaryAsItsSecondLineCutAfterTheSecondLine() {
        setRow(paneOf(state = "idle", headless = false, conversationSummary = FOUR_LINES))

        assertEquals(listOf(TITLE, FOUR_LINES, AGE), textsOfRow())
        val layout = layoutOf(FOUR_LINES)
        assertEquals(2, layout.lineCount)
        assertTrue(layout.hasVisualOverflow)
    }

    @Test
    fun anIdleHeadlessRowDrawsItsSummaryAsItsSecondLineAndNotItsNewestReply() {
        setRow(paneOf(state = "idle", headless = true, summary = LAST_WORDS, conversationSummary = FOUR_LINES))

        assertEquals(listOf(TITLE, FOUR_LINES, AGE), textsOfRow())
        val layout = layoutOf(FOUR_LINES)
        assertEquals(2, layout.lineCount)
        assertTrue(layout.hasVisualOverflow)
    }

    @Test
    fun aWaitingRowKeepsItsOneLineAndDrawsNoSummary() {
        setRow(paneOf(state = "waiting", headless = false, conversationSummary = SUMMARY))

        assertEquals(listOf(TITLE, WAITS_ON_YOU, AGE), textsOfRow())
    }

    @Test
    fun aFailedRowKeepsItsOneLineAndDrawsNoSummary() {
        setRow(paneOf(state = "failed", headless = true, summary = LAST_WORDS, conversationSummary = SUMMARY))

        assertEquals(listOf(TITLE, LAST_WORDS, AGE), textsOfRow())
    }

    @Test
    fun aToolRunningRowKeepsItsOneLineAndDrawsNoSummary() {
        val tool = """{"id":"t1","name":"Bash","input":"ls -la","start":${NOW - 46}}"""
        setRow(paneOf(state = "working", headless = false, tool = tool, conversationSummary = SUMMARY))

        assertEquals(listOf(TITLE, TOOL_LINE, AGE), textsOfRow())
    }

    @Test
    fun aRowWithNoSummaryDrawsNoSecondLine() {
        setRow(paneOf(state = "idle", headless = false, conversationSummary = ""))

        assertEquals(listOf(TITLE, AGE), textsOfRow())
    }

    @Test
    fun anIdleHeadlessRowWithNoSummaryDrawsNoSecondLineEvenWithLastWords() {
        setRow(paneOf(state = "idle", headless = true, summary = LAST_WORDS, conversationSummary = ""))

        assertEquals(listOf(TITLE, AGE), textsOfRow())
    }
}
