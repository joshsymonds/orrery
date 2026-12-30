package io.github.joshsymonds.vada.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.getBoundsInRoot
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Density
import io.github.joshsymonds.vada.api.ConversationContext
import io.github.joshsymonds.vada.api.HostEntry
import io.github.joshsymonds.vada.mainThreadAndroidComposeRule
import io.github.joshsymonds.vada.ui.theme.VadaTokens
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private const val NOW = 1_700_000_000L

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class HeadTitleRowTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private var moreOpen by mutableStateOf(false)
    private var backCalls = 0
    private var hideCalls = 0

    // A host that answers its status but was last heard three minutes before the clock, so it is offline.
    private val offline = presenceOf(
        listOf(HostEntry(name = "halyard", loadPercent = 12.0, memoryPercent = 40.0, reachable = true, heard = NOW - 180)),
        "halyard",
        NOW,
    )

    private fun setRow(
        context: ConversationContext? = null,
        note: String = "",
        title: String = "Tide table cache warm-up",
        host: String = "",
        presence: HostPresence? = null,
    ) {
        composeRule.setContent {
            HeadTitleRow(
                dir = "tidepool",
                title = title,
                context = context,
                note = note,
                onBack = { backCalls++ },
                onMore = { moreOpen = true },
                moreOpen = moreOpen,
                onDismissMore = { moreOpen = false },
                items = listOf(MenuEntry("Hide the header", "head-menu-hide") { hideCalls++ }),
                host = host,
                presence = presence,
                nowSeconds = NOW,
            )
        }
    }

    @Test
    fun drawsTheDirAndTheTitleAndNoHostLabelWithoutAHost() {
        setRow()

        composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool")
        composeRule.onNodeWithTag("head-text").assertTextEquals("Tide table cache warm-up")
        composeRule.onAllNodesWithTag("host-label").assertCountEquals(0)
    }

    // Round 8 (D7, audit 1 H7): the host is named once. While the head names it (the machine's band is not drawn) it is
    // "on" and the host after the project, on the project line, where it was a label of its own after the project.
    @Test
    fun theHostIsNamedOnTheProjectLineAfterOn() {
        setRow(host = "halyard")

        composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool · on halyard")
        composeRule.onAllNodesWithTag("host-label", useUnmergedTree = true).assertCountEquals(0)
        composeRule.onAllNodesWithTag("host-offline", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun anUnreachableHostKeepsItsMarkOnTheProjectLine() {
        setRow(host = "halyard", presence = offline)

        composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool · on halyard")
        composeRule.onNode(hasTestTag("host-offline") and hasAnyAncestor(hasTestTag("head-title")))
            .assertTextEquals("offline · last heard 3 min ago")
    }

    // Round 8 (D7, audit 1 H3 and H4): Back and More are raised icon buttons, where they were the bare "‹" and "⋯", so the
    // row's words are the project and the title alone, and the two controls are named for the reader.
    @Test
    fun theRowDrawsTheDirAndTitleAndBackAndMoreAsNamedButtons() {
        setRow()

        val texts = composeRule.onAllNodes(hasAnyAncestor(hasTestTag("head-title")), useUnmergedTree = true)
            .fetchSemanticsNodes()
            .flatMap { node -> node.config.getOrElse(SemanticsProperties.Text) { emptyList() }.map { it.text } }
        assertEquals(setOf("tidepool", "Tide table cache warm-up"), texts.toSet())
        listOf("head-back" to "Back", "head-more" to "More").forEach { (tag, name) ->
            val node = composeRule.onNodeWithTag(tag).fetchSemanticsNode().config
            assertEquals(listOf(name), node[SemanticsProperties.ContentDescription])
            assertEquals(Role.Button, node[SemanticsProperties.Role])
        }
    }

    @Test
    fun backAndMoreAreTouchSquares() {
        setRow()

        listOf("head-back", "head-more").forEach { tag ->
            val bounds = composeRule.onNodeWithTag(tag).getBoundsInRoot()
            assertEquals(VadaTokens.Size.controlTouch, bounds.right - bounds.left)
            assertEquals(VadaTokens.Size.controlTouch, bounds.bottom - bounds.top)
        }
    }

    @Test
    @Config(qualifiers = "w320dp-h640dp")
    fun goalAndMoreStayFullSizeBesideLargeTextAndBothReadouts() {
        var opened = false
        composeRule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(LocalDensity.current.density, fontScale = 1.6f)) {
                HeadTitleRow(
                    dir = "tidepool", title = "Tide table cache warm-up", note = "",
                    context = ConversationContext(tokens = 99, window = 100), usage = 123_450_000_000L,
                    onBack = {}, onGoal = { opened = true }, onMore = { moreOpen = true },
                    moreOpen = moreOpen, onDismissMore = { moreOpen = false }, items = emptyList(),
                )
            }
        }
        val row = composeRule.onNodeWithTag("head-title").getBoundsInRoot()
        for (tag in listOf("head-goal", "head-more")) {
            val bounds = composeRule.onNodeWithTag(tag).getBoundsInRoot()
            assertEquals(tag, VadaTokens.Size.controlTouch, bounds.right - bounds.left)
            assertTrue(tag, bounds.right <= row.right)
        }
        val title = composeRule.onNodeWithTag("head-text").getBoundsInRoot()
        assertTrue(title.right - title.left >= VadaTokens.Size.controlTouch)
        composeRule.onNodeWithTag("head-goal").performClick()
        assertTrue(opened)
        composeRule.onNodeWithTag("head-more").performClick()
        composeRule.onNodeWithTag("head-menu").assertExists()
    }

    @Test
    fun theTitleUsesTheHeavyFaceAtBodySizeAndEllipsizesAfterTwoLines() {
        setRow()

        val input = textLayout("head-text").layoutInput
        assertEquals(VadaTokens.Type.body.fontSize, input.style.fontSize)
        assertEquals(FontWeight.Black, input.style.fontWeight)
        assertEquals(vadaTitle.fontFamily, input.style.fontFamily)
        assertEquals(2, input.maxLines)
        assertEquals(TextOverflow.Ellipsis, input.overflow)
    }

    @Test
    fun aTitleTooLongForTheRowWrapsInsideItAndMoreStaysInView() {
        setRow(title = "Merging main into a story-out client branch, resolving four conflicts in the dock, the reader and the head")

        val row = composeRule.onNodeWithTag("head-title").getBoundsInRoot()
        val text = composeRule.onNodeWithTag("head-text").getBoundsInRoot()
        val more = composeRule.onNodeWithTag("head-more").getBoundsInRoot()
        assertTrue("More is inside the row: row $row, More $more", more.left >= row.left && more.right <= row.right)
        assertTrue("the title ends before More: title $text, More $more", text.right <= more.left)
        val layout = textLayout("head-text")
        assertEquals(2, layout.lineCount)
        assertTrue("the title is cut short at its second line", layout.isLineEllipsized(1))
    }

    // Round 8 (audit 1 H8, components.css .touch .titlerow .heading .dirline): the project line is small type at regular
    // weight in the place colour, where round 7 drew it in the inbox's project name style, body and bold.
    @Test
    fun theRowDrawsNoVadaIconOrCountAndOpensOnTheProjectLineSmallRegularInThePlaceColour() {
        setRow()

        val inRow = hasAnyAncestor(hasTestTag("head-title"))
        composeRule.onAllNodes(inRow and (hasTestTag("title-mark") or hasContentDescription("Vada")), useUnmergedTree = true)
            .assertCountEquals(0)
        val texts = composeRule.onAllNodes(inRow, useUnmergedTree = true).fetchSemanticsNodes()
            .flatMap { node -> node.config.getOrElse(SemanticsProperties.Text) { emptyList() }.map { it.text } }
        assertTrue("no count in the row: $texts", texts.none { text -> text.isNotEmpty() && text.all(Char::isDigit) })
        val dir = textLayout("head-dir").layoutInput.style
        assertEquals(VadaTokens.Type.small.fontSize, dir.fontSize)
        assertEquals(VadaTokens.Font.Weight.regular, dir.fontWeight)
        assertSpanColours("head-dir", listOf(VadaTokens.Role.place))
    }

    @Test
    fun dirTakesThePlaceColour() {
        setRow()

        assertSpanColours("head-dir", listOf(VadaTokens.Role.place))
    }

    @Test
    fun contextIsOkBelowSixty() {
        setRow(ConversationContext(tokens = 59, window = 100))

        composeRule.onNodeWithTag("head-context").assertTextEquals("▰▰▰▱▱ 59%")
        assertSpanColours("head-context", listOf(VadaTokens.Level.ok))
    }

    @Test
    fun contextIsWarnFromSixty() {
        setRow(ConversationContext(tokens = 60, window = 100))

        composeRule.onNodeWithTag("head-context").assertTextEquals("▰▰▰▱▱ 60%")
        assertSpanColours("head-context", listOf(VadaTokens.Level.warn))
    }

    @Test
    fun contextIsCritFromEighty() {
        setRow(ConversationContext(tokens = 80, window = 100))

        composeRule.onNodeWithTag("head-context").assertTextEquals("▰▰▰▰▱ 80%")
        assertSpanColours("head-context", listOf(VadaTokens.Level.crit))
    }

    @Test
    fun noContextDrawsNoMeter() {
        setRow(context = null)

        composeRule.onAllNodesWithTag("head-context").assertCountEquals(0)
    }

    @Test
    fun moreOpensAMenuHoldingFindThenItsItems() {
        setRow()

        composeRule.onAllNodesWithTag("head-menu-hide").assertCountEquals(0)
        composeRule.onNodeWithTag("head-more").performClick()
        composeRule.onNodeWithTag("head-menu-find").assertTextEquals("Find")
        composeRule.onNodeWithTag("head-menu-hide").assertTextEquals("Hide the header")
    }

    @Test
    fun anItemRunsAndClosesTheMenu() {
        setRow()

        composeRule.onNodeWithTag("head-more").performClick()
        composeRule.onNodeWithTag("head-menu-hide").performClick()

        assertEquals(1, hideCalls)
        composeRule.onAllNodesWithTag("head-menu-hide").assertCountEquals(0)
    }

    @Test
    fun backCallsOnBack() {
        setRow()

        composeRule.onNodeWithTag("head-back").performClick()

        assertEquals(1, backCalls)
    }

    @Test
    fun aNonEmptyNoteDrawsUnderTheRow() {
        setRow(note = "Could not archive this conversation: the server did not answer. Nothing changed.")

        composeRule.onNodeWithTag("head-note")
            .assertTextEquals("Could not archive this conversation: the server did not answer. Nothing changed.")
        val row = composeRule.onNodeWithTag("head-title").fetchSemanticsNode().boundsInRoot
        val note = composeRule.onNodeWithTag("head-note").fetchSemanticsNode().boundsInRoot
        assertTrue("note must sit under the row: note=${note.top} row=${row.bottom}", note.top >= row.bottom)
    }

    @Test
    fun anEmptyNoteDrawsNothing() {
        setRow(note = "")

        composeRule.onAllNodesWithTag("head-note").assertCountEquals(0)
    }

    // The laid-out text of a tagged node, read through the semantics tree.
    private fun textLayout(tag: String): TextLayoutResult {
        val node = composeRule.onNodeWithTag(tag).fetchSemanticsNode()
        val layouts = mutableListOf<TextLayoutResult>()
        checkNotNull(node.config.getOrNull(SemanticsActions.GetTextLayoutResult)?.action).invoke(layouts)
        return layouts.single()
    }

    // The colours a tagged text draws in, read from its annotated spans in the semantics tree.
    private fun assertSpanColours(tag: String, expected: List<Color>) {
        val text = composeRule.onNodeWithTag(tag).fetchSemanticsNode().config[SemanticsProperties.Text]
        val colours = text.flatMap { annotated -> annotated.spanStyles.mapNotNull { it.item.color } }
        assertEquals(expected, colours)
    }
}
