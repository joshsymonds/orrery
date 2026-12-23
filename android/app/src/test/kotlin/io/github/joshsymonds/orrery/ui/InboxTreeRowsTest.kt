package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// The rows of the inbox tree on Android: a conversation drawn from a synthetic pane at a synthetic clock. Queries read the
// unmerged tree, since a clickable row merges its children.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class InboxTreeRowsTest {
    private companion object {
        const val NOW = 100_000L
        const val CONVO_KEY = "session:s1"
        const val UNSEEN = "new since you looked"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun paneOf(
        label: String = "Lamp",
        state: String = "working",
        conversationSummary: String = "",
        changed: Long = NOW - 120,
        newestReply: Long = 0L,
        seen: Long = 0L,
    ) = Pane(
        id = "s1",
        host = "laptop",
        session = "",
        window = 0,
        pane = 0,
        cwd = "/home/user/lighthouse",
        command = "",
        state = state,
        summary = "",
        conversationSummary = conversationSummary,
        label = label,
        changed = changed,
        seen = seen,
        question = "",
        questionHash = "",
        newestReply = newestReply,
        headless = true,
        orreryId = "conv-1",
    )

    private fun convo(pane: Pane = paneOf()) = Convo(key = CONVO_KEY, pane = pane)

    private fun setRow(
        convo: Convo,
        opened: MutableList<String> = mutableListOf(),
        pressed: MutableList<Pane> = mutableListOf(),
    ) {
        composeRule.setContent {
            ConvoRowItem(
                convo = convo,
                now = NOW,
                onOpen = { opened.add(it) },
                onLongPress = { pressed.add(it) },
            )
        }
    }

    private fun assertTagShown(tag: String) = composeRule.onAllNodesWithTag(tag, useUnmergedTree = true).assertCountEquals(1)

    private fun assertTextShown(text: String) = composeRule.onAllNodesWithText(text, useUnmergedTree = true).assertCountEquals(1)

    @Test
    fun aConversationRowShowsItsTitleItsAgeAndItsSecondLine() {
        setRow(convo(pane = paneOf(label = "Lamp", state = "done", conversationSummary = "Waiting on a synthetic plan.")))

        assertTagShown("convo:$CONVO_KEY")
        assertTextShown("Lamp")
        assertTextShown("2m")
        assertTextShown("Waiting on a synthetic plan.")
    }

    @Test
    fun aRowNewerThanYouLookedAtItDrawsTheNewDot() {
        setRow(convo(pane = paneOf(newestReply = NOW - 60, seen = NOW - 600)))

        assertTagShown("convo:$CONVO_KEY")
        composeRule.onAllNodes(hasContentDescription(UNSEEN), useUnmergedTree = true).assertCountEquals(1)
    }

    @Test
    fun aRowYouHaveSeenDrawsNoNewDot() {
        setRow(convo(pane = paneOf(newestReply = NOW - 600, seen = NOW - 60)))

        assertTagShown("convo:$CONVO_KEY")
        composeRule.onAllNodes(hasContentDescription(UNSEEN), useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun aWaitingRowsGlyphNamesItsStateInWords() {
        setRow(convo(pane = paneOf(state = "waiting")))

        composeRule.onAllNodes(hasContentDescription("waiting on you"), useUnmergedTree = true).assertCountEquals(1)
    }

    @Test
    fun aTapOnAConversationRowCallsOnOpenWithItsKey() {
        val opened = mutableListOf<String>()
        setRow(convo(), opened = opened)

        composeRule.onNodeWithTag("convo:$CONVO_KEY", useUnmergedTree = true).performClick()

        assertEquals(listOf(CONVO_KEY), opened)
    }

    @Test
    fun aLongPressOnAConversationRowCallsOnLongPressWithItsPane() {
        val opened = mutableListOf<String>()
        val pressed = mutableListOf<Pane>()
        val pane = paneOf()
        setRow(convo(pane = pane), opened = opened, pressed = pressed)

        composeRule.onNodeWithTag("convo:$CONVO_KEY", useUnmergedTree = true).performTouchInput { longClick() }

        assertEquals(listOf(pane), pressed)
        assertEquals(emptyList<String>(), opened)
    }
}
