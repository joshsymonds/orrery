package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import io.github.joshsymonds.orrery.MainThreadComposeRule
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// The accept bar at a contract's foot, every state of it (O.acceptBar in contract.js, web/src/contractfoot.tsx), read
// through the semantics tree alone.

private const val AB_ENDED =
    "Its conversation has ended: you can accept it or set it aside, but nothing can change it until a conversation takes " +
        "the design up."

private fun MainThreadComposeRule.setBar(state: FootState, actions: FootActions, error: String = "", aside: AsideForm? = null) {
    setContent { MaterialTheme { ContractAcceptBar(state, actions, error = error, aside = aside) } }
}

private fun MainThreadComposeRule.count(tag: String): Int = onAllNodes(
    androidx.compose.ui.test.hasTestTag(tag),
    useUnmergedTree = true,
).fetchSemanticsNodes().size

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class ContractAcceptBarTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val pressed = mutableListOf<String>()

    /**
     * Presses the sheet's control tagged [tag] through its click action. The set-aside sheet slides up as it opens, so a
     * touch at the control's place on the screen can miss it; the action reaches the control wherever it is drawn.
     */
    private fun pressOnSheet(tag: String) {
        composeRule.onNodeWithTag(tag).performSemanticsAction(SemanticsActions.OnClick)
    }

    private fun actions(talk: Boolean = true) = FootActions(
        onTalk = if (talk) ({ pressed += "talk" }) else null,
        onSetAside = { pressed += "aside" },
        onAccept = { pressed += "accept" },
        onReadNewer = { pressed += "newer" },
        onOpenEpic = { pressed += "epic" },
        onReopen = { pressed += "reopen" },
    )

    @Test
    fun whatIsLeftIsWordedAndAcceptIsClosedAndUnversioned() {
        composeRule.setBar(FootState.Closed(listOf("1 decision (Q3)", "1 added row (A1)", "read “can’t be undone”")), actions())

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assertTextEquals(
            "3 left: 1 decision (Q3); 1 added row (A1); read “can’t be undone”. Each can be said in the conversation.",
        )
        composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled().assertTextEquals("Accept")
        composeRule.onNodeWithTag(TALK_TAG).assertIsEnabled()
        composeRule.onNodeWithTag(SET_ASIDE_TAG).assertIsEnabled()
    }

    @Test
    fun anErrorTakesTheNotesPlaceAndOpensNothing() {
        // A failed Set aside or Reopen leaves the contract where it was: what is left still holds Accept closed.
        composeRule.setBar(
            FootState.Closed(listOf("1 added row (A1)")),
            actions(),
            error = "Not set aside: the contract is not proposed. Nothing changed.",
        )

        composeRule.onNodeWithTag(ACCEPT_BAR_ERROR_TAG).assertTextEquals("Not set aside: the contract is not proposed. Nothing changed.")
        composeRule.onNodeWithTag(ACCEPT_BAR_ERROR_TAG).assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Error))
        assertEquals(0, composeRule.count(ACCEPT_BAR_NOTE_TAG))
        composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled()
    }

    @Test
    fun readyOpensAcceptAtItsVersionOnePress() {
        composeRule.setBar(FootState.Ready(1), actions())

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG)
            .assertTextEquals("Nothing is left to settle. Accept here, or say so in the conversation.")
        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Ok))
        composeRule.onNodeWithTag(ACCEPT_TAG).assertTextEquals("Accept v1").performClick()

        assertEquals(listOf("accept"), pressed)
    }

    @Test
    fun draftingAndRevisingSayWhyAcceptIsClosed() {
        composeRule.setBar(FootState.Revising(1), actions())

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG)
            .assertTextEquals("The Director is revising v1. Accept opens again when v2 is proposed.")
        composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled()
    }

    @Test
    fun draftingOffersNoSetAside() {
        composeRule.setBar(FootState.Drafting, actions())

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assertTextEquals("Still being drafted. It can be accepted once it is proposed.")
        assertEquals(0, composeRule.count(SET_ASIDE_TAG))
        composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled()
    }

    @Test
    fun anEndedConversationOffersNoTalkAndAcceptOnlyWhenReady() {
        composeRule.setBar(FootState.Ended(2, ready = true), actions(talk = true))

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assertTextEquals(AB_ENDED)
        assertEquals(0, composeRule.count(TALK_TAG))
        composeRule.onNodeWithTag(ACCEPT_TAG).assertIsEnabled().assertTextEquals("Accept v2")
    }

    @Test
    fun sendingSaysAcceptingAndHoldsAccept() {
        composeRule.setBar(FootState.Sending(1), actions())

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assertTextEquals("accepting…")
        composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled()
    }

    @Test
    fun aNewerVersionSaysNothingWasAcceptedAndReadsIt() {
        composeRule.setBar(FootState.Newer(read = 1, newest = 2), actions())

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG)
            .assertTextEquals("v2 arrived while you were reading v1. Nothing was accepted. Read what changed, then accept.")
        assertEquals(0, composeRule.count(ACCEPT_TAG))
        composeRule.onNodeWithTag(READ_NEWER_TAG).assertTextEquals("Read v2").performClick()

        assertEquals(listOf("newer"), pressed)
    }

    @Test
    fun anAcceptedContractSaysWhereWhoAndWhenAndOpensItsEpic() {
        val by = ByMark(Who.YOU, "Accepted", "15:04", "in the conversation", "Yes, accepted.", "the conversation")
        composeRule.setBar(FootState.Accepted(1, by, epic = true), actions())

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assertTextEquals("Accepted, and frozen at v1, in the conversation.")
        composeRule.onNodeWithTag(ACCEPT_BAR_BY_TAG).assertTextEquals("Accepted by you · 15:04", "“Yes, accepted.”")
        composeRule.onNodeWithTag(ACCEPT_BAR_BY_TAG).assert(SemanticsMatcher.expectValue(MakerKey, "you"))
        assertEquals(0, composeRule.count(SET_ASIDE_TAG))
        composeRule.onNodeWithTag(OPEN_EPIC_TAG).performClick()

        assertEquals(listOf("epic"), pressed)
    }

    @Test
    fun theDirectorsAcceptIsTheDirectorsAndAnAcceptedContractWithNoEpicCanBeSetAside() {
        val by = ByMark(Who.DIRECTOR, "Accepted", "15:08", "", "for you, under your words: “decide”", "")
        composeRule.setBar(FootState.Accepted(1, by, epic = false), actions())

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assertTextEquals("Accepted, and frozen at v1.")
        composeRule.onNodeWithTag(ACCEPT_BAR_BY_TAG).assertTextEquals("Accepted by the Director · 15:08", "for you, under your words: “decide”")
        composeRule.onNodeWithTag(ACCEPT_BAR_BY_TAG).assert(SemanticsMatcher.expectValue(MakerKey, "director"))
        assertEquals(0, composeRule.count(OPEN_EPIC_TAG))
        composeRule.onNodeWithTag(SET_ASIDE_TAG).assertIsEnabled()
    }

    @Test
    fun aSetAsideContractSaysWhenNothingWasBuiltAndReopens() {
        val by = ByMark(Who.YOU, "Set aside", "15:10", "in the conversation", "not now", "the conversation")
        composeRule.setBar(FootState.Aside("15:10", by), actions())

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assertTextEquals("Set aside 15:10, in the conversation. Nothing was built.")
        composeRule.onNodeWithTag(ACCEPT_BAR_BY_TAG).assertTextEquals("Set aside by you", "“not now”")
        composeRule.onNodeWithTag(REOPEN_TAG).performClick()

        assertEquals(listOf("reopen"), pressed)
    }

    @Test
    fun theSetAsideSheetWaitsForWordsAndSaysWhatFollows() {
        val sent = mutableListOf<String>()
        composeRule.setContent {
            var words by remember { mutableStateOf("") }
            MaterialTheme {
                ContractAcceptBar(
                    state = FootState.Ready(1),
                    actions = FootActions(onAsideWords = { words = it }, onAsideSend = { sent += words }),
                    aside = AsideForm("office-alerts", "Nothing is built from it. alert-history starts after it.", words, sending = false),
                )
            }
        }

        composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assertTextEquals("Set aside: nothing is built from it, and it keeps its versions.")
        composeRule.onNodeWithTag(SET_ASIDE_SENTENCE_TAG).assertTextEquals("Nothing is built from it. alert-history starts after it.")
        composeRule.onNodeWithTag(SET_ASIDE_CONFIRM_TAG).assertIsNotEnabled()
        composeRule.onNodeWithTag(SET_ASIDE_WORDS_TAG).performTextInput("not now")
        composeRule.onNodeWithTag(SET_ASIDE_CONFIRM_TAG).assertIsEnabled()
        pressOnSheet(SET_ASIDE_CONFIRM_TAG)

        assertEquals(listOf("not now"), sent)
    }

    @Test
    fun aRefusedSetAsideShowsItsReasonInTheSheetAndKeepItProposedCloses() {
        var cancelled = false
        composeRule.setBar(
            FootState.Ready(1),
            FootActions(onAsideCancel = { cancelled = true }),
            error = "Not set aside: refused. Nothing changed.",
            aside = AsideForm("office-alerts", "Nothing is built from it.", "not now", sending = false),
        )

        composeRule.onNodeWithTag(ACCEPT_BAR_ERROR_TAG).assertTextEquals("Not set aside: refused. Nothing changed.")
        pressOnSheet(SET_ASIDE_KEEP_TAG)

        assertTrue(cancelled)
    }
}
