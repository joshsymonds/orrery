package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.text.AnnotatedString
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// Deciding a finding on the design's page, as the web does (DecideFindingWeb in web/src/designdecide.test.tsx): before the
// freeze adopt, reject with a reason or defer with a boundary; after it, on an open finding only, accept as a risk or
// revised after closure, each with its reason; a refusal shown in place under the finding with the form and its words
// kept; Cancel sends nothing. The decision goes to a fake that records each call and is landed or refused by the test, so
// nothing waits on a clock. The design and its findings S1 and S2 are invented.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class DesignDecideFindingTest {
    private companion object {
        const val BASE = 1_700_000_000L
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    // FakeDecide records each disposition it is given and holds its send as the design stages would: on its way until the
    // test lands it or refuses it.
    private class FakeDecide {
        val calls = mutableListOf<List<String>>()
        val sends = mutableStateMapOf<String, ThreadSend>()
        val decide = FindingDecide(sendOf = { sends[it] ?: ThreadSend.Idle }) { item, disposition, reason, boundary ->
            calls += listOf(item, disposition, reason, boundary)
            sends[item] = ThreadSend.Sending
        }

        fun land(item: String) {
            sends.remove(item)
        }

        fun refuse(item: String, reason: String) {
            sends[item] = ThreadSend.Failed(reason)
        }
    }

    private val fake = FakeDecide()

    private fun open(id: String) =
        DesignLedgerItemRow(id = id, contract = "R2", origin = "discovery", impact = "Two ships due at once are given the same berth.", disposition = "open")

    private fun adopted(id: String) = DesignLedgerItemRow(
        id = id,
        contract = "R2",
        origin = "discovery",
        impact = "The berth list is copied by hand from the gate schedule.",
        disposition = "adopted",
        maker = RecordMakerRow(kind = "conversation", reason = "It needs only the text changed."),
        disposed = BASE + 60L,
    )

    private fun draw(ledger: List<DesignLedgerItemRow>, frozen: Boolean = false) {
        val stage = DesignStageRow(
            steps = listOf(DesignStepRow(step = "d", kind = "discovery", status = "done", verdict = "REVISE", counted = true, created = BASE)),
            ledger = ledger,
            frozen = frozen,
        )
        val record = DesignRecordRow(
            design = DesignRow("example-owner/berths", "Berths", "example-session", BASE, false, "", emptyList()),
            stage = stage,
        )
        composeRule.setContent {
            MaterialTheme {
                DesignPage(record = record, now = BASE, thread = {}, onOpenContract = {}, decide = fake.decide)
            }
        }
    }

    private fun press(tag: String) {
        composeRule.onNodeWithTag(tag).performScrollTo().performClick()
        composeRule.waitForIdle()
    }

    private fun choice(id: String, disposition: String) = "$DESIGN_FINDING_CHOICE_TAG_PREFIX$id:$disposition"

    private fun type(id: String, words: String) {
        composeRule.onNodeWithTag(DESIGN_FINDING_BOX_TAG_PREFIX + id).performScrollTo().performTextReplacement(words)
    }

    private fun assertNone(tag: String) {
        composeRule.onAllNodesWithTag(tag).assertCountEquals(0)
    }

    private fun assertMenu(id: String) {
        composeRule.onNodeWithTag(choice(id, "adopted")).assertTextEquals("Adopt")
        composeRule.onNodeWithTag(choice(id, "rejected")).assertTextEquals("Reject, with a reason…")
        composeRule.onNodeWithTag(choice(id, "deferred")).assertTextEquals("Defer, with a boundary…")
    }

    private fun assertLabel(id: String, label: String) {
        composeRule.onNodeWithTag(DESIGN_FINDING_FORM_TAG_PREFIX + id).performScrollTo()
        composeRule.onNodeWithText(label).assertExists()
    }

    @Test
    fun beforeTheFreezeEachChoiceSendsItsDispositionWithItsWordsAndARejectOrDeferWithNoWordsCannotBeSent() {
        draw(listOf(open("S1"), adopted("S2")))

        composeRule.onNodeWithTag(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1").performScrollTo().assertTextEquals("Decide it here")
        press(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1")
        assertMenu("S1")
        press(choice("S1", "adopted"))
        assertEquals(listOf(listOf("S1", "adopted", "", "")), fake.calls)
        fake.land("S1")
        composeRule.waitForIdle()
        assertNone(DESIGN_FINDING_MENU_TAG_PREFIX + "S1")

        press(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1")
        press(choice("S1", "rejected"))
        assertLabel("S1", "WHY IT IS REJECTED")
        composeRule.onNodeWithTag(DESIGN_FINDING_SEND_TAG_PREFIX + "S1").assertTextEquals("Reject S1").assertIsNotEnabled()
        type("S1", "  ")
        composeRule.onNodeWithTag(DESIGN_FINDING_SEND_TAG_PREFIX + "S1").assertIsNotEnabled()
        type("S1", "They share one berth.")
        press(DESIGN_FINDING_SEND_TAG_PREFIX + "S1")
        assertEquals(listOf("S1", "rejected", "They share one berth.", ""), fake.calls[1])
        fake.land("S1")
        composeRule.waitForIdle()
        assertNone(DESIGN_FINDING_FORM_TAG_PREFIX + "S1")

        press(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1")
        press(choice("S1", "deferred"))
        assertLabel("S1", "DEFERRED UNTIL: THE BOUNDARY THAT REOPENS IT")
        composeRule.onNodeWithTag(DESIGN_FINDING_SEND_TAG_PREFIX + "S1").assertTextEquals("Defer S1").assertIsNotEnabled()
        type("S1", "When the berth list is kept by hand again.")
        press(DESIGN_FINDING_SEND_TAG_PREFIX + "S1")
        assertEquals(listOf("S1", "deferred", "", "When the berth list is kept by hand again."), fake.calls[2])
        fake.land("S1")
        composeRule.waitForIdle()

        assertNone(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S2")
        press(DESIGN_FINDING_HEAD_TAG_PREFIX + "S2")
        composeRule.onNodeWithTag(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S2").performScrollTo().assertTextEquals("Decide it differently")
        press(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S2")
        assertMenu("S2")
        press(choice("S2", "adopted"))
        assertEquals(listOf("S2", "adopted", "", ""), fake.calls[3])
        assertEquals(4, fake.calls.size)
    }

    @Test
    fun afterTheFreezeAnOpenFindingOffersOnlyAcceptAsARiskAndRevisedAfterClosureAndASettledOneOffersNone() {
        draw(listOf(open("S1"), adopted("S2")), frozen = true)

        composeRule.onNodeWithTag(choice("S1", "accepted_as_risk")).performScrollTo().assertTextEquals("Accept as a risk, with a reason…")
        composeRule.onNodeWithTag(choice("S1", "revised_after_closure")).assertTextEquals("Revised after closure, with a reason…")
        assertNone(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1")
        assertNone(choice("S1", "adopted"))
        assertNone(DESIGN_FINDING_TALK_TAG_PREFIX + "S1")

        press(DESIGN_FINDING_HEAD_TAG_PREFIX + "S2")
        assertNone(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S2")
        assertNone(choice("S2", "accepted_as_risk"))

        press(choice("S1", "accepted_as_risk"))
        assertLabel("S1", "WHY IT IS ACCEPTED AS A RISK")
        composeRule.onNodeWithTag(DESIGN_FINDING_SEND_TAG_PREFIX + "S1").assertTextEquals("Accept S1 as a risk").assertIsNotEnabled()
        type("S1", "A late send once a month is acceptable.")
        press(DESIGN_FINDING_SEND_TAG_PREFIX + "S1")
        assertEquals(listOf(listOf("S1", "accepted_as_risk", "A late send once a month is acceptable.", "")), fake.calls)
        fake.land("S1")
        composeRule.waitForIdle()

        press(choice("S1", "revised_after_closure"))
        assertLabel("S1", "WHAT WAS REVISED, AND WHY")
        type("S1", "The contract now marks the late send.")
        composeRule.onNodeWithTag(DESIGN_FINDING_SEND_TAG_PREFIX + "S1").assertTextEquals("Mark S1 revised")
        press(DESIGN_FINDING_SEND_TAG_PREFIX + "S1")
        assertEquals(listOf("S1", "revised_after_closure", "The contract now marks the late send.", ""), fake.calls[1])
    }

    @Test
    fun aRefusedDecisionKeepsItsFormAndWordsAndShowsTheRefusalInPlaceUnderTheFinding() {
        val refusal = "S1 is not decided: the ledger froze before the call landed."
        draw(listOf(open("S1"), open("S2")))

        press(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1")
        press(choice("S1", "rejected"))
        type("S1", "They share one berth.")
        press(DESIGN_FINDING_SEND_TAG_PREFIX + "S1")
        composeRule.onNodeWithTag(DESIGN_FINDING_SEND_TAG_PREFIX + "S1").assertIsNotEnabled()
        fake.refuse("S1", refusal)
        composeRule.waitForIdle()

        assertEquals(listOf(listOf("S1", "rejected", "They share one berth.", "")), fake.calls)
        composeRule.onNodeWithTag(DESIGN_FINDING_REFUSAL_TAG_PREFIX + "S1").performScrollTo()
            .assertTextEquals(refusal)
            .assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Error))
        assertNone(DESIGN_FINDING_REFUSAL_TAG_PREFIX + "S2")
        assertLabel("S1", "WHY IT IS REJECTED")
        composeRule.onNodeWithTag(DESIGN_FINDING_BOX_TAG_PREFIX + "S1")
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.EditableText, AnnotatedString("They share one berth.")))
        composeRule.onNodeWithTag(DESIGN_FINDING_SEND_TAG_PREFIX + "S1").assertIsEnabled()

        press(DESIGN_FINDING_CANCEL_TAG_PREFIX + "S1")
        assertNone(DESIGN_FINDING_REFUSAL_TAG_PREFIX + "S1")
    }

    @Test
    fun cancelShutsAFormAndSendsNothingAndAFormOpenedAgainIsEmpty() {
        draw(listOf(open("S1")))

        press(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1")
        press(choice("S1", "deferred"))
        type("S1", "When the history holds a year.")
        press(DESIGN_FINDING_CANCEL_TAG_PREFIX + "S1")
        assertNone(DESIGN_FINDING_FORM_TAG_PREFIX + "S1")
        assertNone(DESIGN_FINDING_MENU_TAG_PREFIX + "S1")
        composeRule.onNodeWithTag(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1").assertExists()

        press(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1")
        press(choice("S1", "deferred"))
        composeRule.onNodeWithTag(DESIGN_FINDING_BOX_TAG_PREFIX + "S1")
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.EditableText, AnnotatedString("")))
        assertEquals(emptyList<List<String>>(), fake.calls)
    }

    @Test
    fun cancelAfterTheFreezeShutsTheFormAndLeavesBothChoices() {
        draw(listOf(open("S1")), frozen = true)

        press(choice("S1", "revised_after_closure"))
        type("S1", "The contract now marks the late send.")
        press(DESIGN_FINDING_CANCEL_TAG_PREFIX + "S1")

        assertNone(DESIGN_FINDING_FORM_TAG_PREFIX + "S1")
        composeRule.onNodeWithTag(choice("S1", "accepted_as_risk")).assertExists()
        composeRule.onNodeWithTag(choice("S1", "revised_after_closure")).assertExists()
        assertEquals(emptyList<List<String>>(), fake.calls)
    }

    @Test
    fun aPageGivenNoDecisionOffersNone() {
        val stage = DesignStageRow(ledger = listOf(open("S1")))
        composeRule.setContent {
            MaterialTheme {
                DesignPage(
                    record = DesignRecordRow(design = DesignRow("example-owner/berths", "Berths", "example-session", BASE, false, "", emptyList()), stage = stage),
                    now = BASE,
                    thread = {},
                    onOpenContract = {},
                )
            }
        }

        assertNone(DESIGN_FINDING_DECIDE_TAG_PREFIX + "S1")
    }
}
