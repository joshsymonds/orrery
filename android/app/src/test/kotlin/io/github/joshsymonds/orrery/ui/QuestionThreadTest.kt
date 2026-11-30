package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.text.AnnotatedString
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignOptionRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRowRefRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import java.util.TimeZone
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// A question's thread as round 8 draws it (O.qthread; questionthread.tsx): open, its head with its id, who asked, when and
// the contract, the state of its back and forth and the way to the other place; the rows it concerns; its options as
// presses that fill the box, each with its description and the recommended one with its reason; its messages; and its
// foot, a one-line box "Answer Q‹n›, or ask about it" whose words are said in the thread and leave it open, an icon-only
// Send primary only with a draft, and Accept primary while the box is empty. Settled, one line with who settled it, the
// answer and when, how and where, and its messages folded. Clocks are read in UTC.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class QuestionThreadTest {
    private companion object {
        const val ASKED = 1_700_000_000L
        const val ASKED_CLOCK = "22:13"
        const val ANSWERED_CLOCK = "22:14"
        const val QUESTION_KEY = "Q7"
        const val QUESTION = "Which way should the layout go?"
        const val KEEP = "keep the current layout"
        const val SPLIT = "split the screen in two"
        const val TYPED = "go with both"
        const val REFUSED = "the server refused the answer"
        const val QUOTE = "use the split for now"
        const val REASON = "it reads better on a phone"
        const val CONTRACT = "example-owner/example-alerts"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val originalZone: TimeZone = TimeZone.getDefault()
    private val said = mutableListOf<String>()
    private var accepts = 0
    private var others = 0
    private val sends = SendState()

    private class SendState {
        var value: ThreadSend by mutableStateOf(ThreadSend.Idle)
    }

    @Before
    fun useUtc() {
        TimeZone.setDefault(TimeZone.getTimeZone("UTC"))
    }

    @After
    fun restoreZone() {
        TimeZone.setDefault(originalZone)
    }

    private fun question(
        recommendation: String = SPLIT,
        answer: String = "",
        accepted: Boolean = false,
        maker: RecordMakerRow? = null,
        contract: String = "",
        choices: List<DesignOptionRow> = emptyList(),
        reason: String = "",
        concerns: List<DesignRowRefRow> = emptyList(),
        place: String = "",
    ): DesignQuestionRow = DesignQuestionRow(
        design = "example-design",
        id = 7L,
        contract = contract,
        text = QUESTION,
        options = listOf(KEEP, SPLIT),
        recommendation = recommendation,
        asked = ASKED,
        answer = answer,
        accepted = accepted,
        maker = maker,
        answered = if (answer.isEmpty()) 0L else ASKED + 60L,
        choices = choices,
        reason = reason,
        concerns = concerns,
        place = place,
    )

    private fun line(seq: Long, kind: String, what: String, words: String, session: String = "") = DesignLogRow(
        seq = seq,
        time = ASKED + seq * 60L,
        maker = RecordMakerRow(kind = kind),
        session = session,
        what = what,
        ids = listOf(QUESTION_KEY),
        words = words,
    )

    private fun setThread(
        question: DesignQuestionRow,
        place: ThreadPlace = ThreadPlace.CONVERSATION,
        lines: List<DesignLogRow> = emptyList(),
        other: Boolean = false,
    ) {
        composeRule.setContent {
            MaterialTheme {
                QuestionThread(
                    question = question,
                    lines = lines,
                    place = place,
                    send = sends.value,
                    onSay = { said.add(it) },
                    onAccept = { accepts++ },
                    onOther = if (other) ({ others++ }) else null,
                )
            }
        }
    }

    private fun setSend(send: ThreadSend) {
        composeRule.runOnIdle { sends.value = send }
        composeRule.waitForIdle()
    }

    @Test
    fun anOpenQuestionDrawsItsIdTextAndEachOptionWithTheRecommendationMarked() {
        setThread(question())

        composeRule.onNodeWithTag(QUESTION_THREAD_TAG_PREFIX + QUESTION_KEY).assertExists()
        composeRule.onNodeWithTag("idc:$QUESTION_KEY").assertTextEquals(QUESTION_KEY)
        composeRule.onNodeWithText(QUESTION).assertExists()
        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 0).assertTextEquals(KEEP)
        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 1).assertTextEquals(SPLIT, "recommended")
    }

    @Test
    fun aQuestionWithNoRecommendationMarksNoOptionAndDrawsNoAccept() {
        setThread(question(recommendation = ""))

        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 0).assertTextEquals(KEEP)
        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 1).assertTextEquals(SPLIT)
        composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG).assertDoesNotExist()
    }

    // Re-specified for round 8 Q1: who asked, when and the contract are one line of the head ("the Director · 13:04 ·
    // office-alerts"), the same in either place, where round 6 drew "asked here" or "asked in the conversation" under the
    // options and named no contract.
    @Test
    fun theHeadSaysTheDirectorAskedWhenAndTheContractItConcerns() {
        setThread(question(contract = CONTRACT), ThreadPlace.DESIGN)

        composeRule.onNodeWithTag(QUESTION_ASKED_TAG).assertTextEquals("the Director · $ASKED_CLOCK · example-alerts")
    }

    @Test
    fun aQuestionOfTheWholeDesignNamesNoContract() {
        setThread(question(), ThreadPlace.CONVERSATION)

        composeRule.onNodeWithTag(QUESTION_ASKED_TAG).assertTextEquals("the Director · $ASKED_CLOCK")
    }

    // Re-specified for round 8 Q9 and C3: what is sent through the box is said in the thread and leaves the question open
    // (Designs.Say, round8-question-threads R2), so the box offers both again, where it said only "Answer Q‹n›" while
    // anything sent settled the question.
    @Test
    fun theBoxOffersToAnswerTheQuestionOrAskAboutIt() {
        setThread(question())

        composeRule.onNodeWithText("Answer $QUESTION_KEY, or ask about it", useUnmergedTree = true).assertExists()
    }

    @Test
    fun saidWordsEmptyTheBoxOnceTheirSendLands() {
        setThread(question())
        composeRule.onNodeWithTag(QUESTION_BOX_TAG).performTextReplacement(TYPED)
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).performClick()
        setSend(ThreadSend.Sending)

        setSend(ThreadSend.Idle)

        composeRule.onNodeWithTag(QUESTION_BOX_TAG).assert(SemanticsMatcher.expectValue(SemanticsProperties.EditableText, AnnotatedString("")))
        assertEquals(listOf(TYPED), said)
    }

    @Test
    fun wordsTypedOnWhileASendIsOutStayInTheBoxOnceItLands() {
        setThread(question())
        composeRule.onNodeWithTag(QUESTION_BOX_TAG).performTextReplacement(TYPED)
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).performClick()
        setSend(ThreadSend.Sending)
        setSend(ThreadSend.Failed(REFUSED))
        composeRule.onNodeWithTag(QUESTION_BOX_TAG).performTextReplacement(KEEP)

        setSend(ThreadSend.Idle)

        composeRule.onNodeWithTag(QUESTION_BOX_TAG).assertTextEquals(KEEP)
    }

    @Test
    fun eachOptionDrawsItsDescriptionAndTheRecommendedOneItsReasonAsWhy() {
        val choices = listOf(DesignOptionRow(KEEP, "nothing moves"), DesignOptionRow(SPLIT, "two panes side by side"))
        setThread(question(choices = choices, reason = REASON))

        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 0).assertTextEquals(KEEP, "nothing moves")
        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 1)
            .assertTextEquals(SPLIT, "recommended", "two panes side by side", "Why: $REASON")
        composeRule.onNodeWithTag(QUESTION_OPTION_DESCRIPTION_TAG_PREFIX + 1, useUnmergedTree = true).assertTextEquals("two panes side by side")
        composeRule.onNodeWithTag(QUESTION_WHY_TAG, useUnmergedTree = true).assertTextEquals("Why: $REASON")
    }

    @Test
    fun aPressOnADescribedOptionPutsOnlyItsLabelInTheBox() {
        setThread(question(choices = listOf(DesignOptionRow(KEEP, "nothing moves"), DesignOptionRow(SPLIT, "two panes"))))

        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 0).performClick()

        composeRule.onNodeWithTag(QUESTION_BOX_TAG).assertTextEquals(KEEP)
    }

    @Test
    fun aRecommendationWithNoReasonDrawsNoWhy() {
        setThread(question(choices = listOf(DesignOptionRow(KEEP, ""), DesignOptionRow(SPLIT, ""))))

        composeRule.onNodeWithTag(QUESTION_WHY_TAG, useUnmergedTree = true).assertDoesNotExist()
        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 1).assertTextEquals(SPLIT, "recommended")
    }

    @Test
    fun aQuestionDrawsAChipForEachRowItConcerns() {
        setThread(question(concerns = listOf(DesignRowRefRow(CONTRACT, "R1"), DesignRowRefRow(CONTRACT, "F2"))))

        composeRule.onNodeWithTag(QUESTION_CONCERNS_TAG_PREFIX + "R1", useUnmergedTree = true).assertTextEquals("concerns R1")
        composeRule.onNodeWithTag(QUESTION_CONCERNS_TAG_PREFIX + "F2", useUnmergedTree = true).assertTextEquals("concerns F2")
    }

    @Test
    fun aQuestionThatConcernsNoRowDrawsNoConcernsChip() {
        setThread(question())

        composeRule.onNodeWithText("concerns", substring = true, useUnmergedTree = true).assertDoesNotExist()
    }

    @Test
    fun anOpenQuestionDrawsItsOwnBoxSendAndAcceptWithTheRecommendationNamed() {
        setThread(question())

        composeRule.onNodeWithTag(QUESTION_BOX_TAG).assertIsEnabled()
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).assertIsNotEnabled()
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.ContentDescription, listOf("Send")))
        composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG).assertIsEnabled().assertTextEquals("Accept: $SPLIT")
    }

    @Test
    fun acceptIsPrimaryWhileTheBoxIsEmptyAndSendOnceThereIsADraft() {
        setThread(question())

        composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG).assert(SemanticsMatcher.expectValue(QuestionPrimaryKey, true))
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).assert(SemanticsMatcher.expectValue(QuestionPrimaryKey, false))

        composeRule.onNodeWithTag(QUESTION_BOX_TAG).performTextReplacement(TYPED)

        composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG).assert(SemanticsMatcher.expectValue(QuestionPrimaryKey, false))
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).assert(SemanticsMatcher.expectValue(QuestionPrimaryKey, true))
    }

    @Test
    fun anOptionsPressPutsThatOptionInTheBox() {
        setThread(question())

        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 0).performClick()

        composeRule.onNodeWithTag(QUESTION_BOX_TAG).assertTextEquals(KEEP)
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).assertIsEnabled().performClick()
        composeRule.waitForIdle()
        assertEquals(listOf(KEEP), said)
    }

    @Test
    fun typedWordsAreSaidOnceTrimmed() {
        setThread(question())

        composeRule.onNodeWithTag(QUESTION_BOX_TAG).performTextReplacement("  $TYPED  ")
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).assertIsEnabled().performClick()
        composeRule.waitForIdle()

        assertEquals(listOf(TYPED), said)
        assertEquals(0, accepts)
    }

    @Test
    fun sendStaysDisabledUntilWordsAreTyped() {
        setThread(question())

        composeRule.onNodeWithTag(QUESTION_BOX_TAG).performTextReplacement("   ")

        composeRule.onNodeWithTag(QUESTION_SEND_TAG).assertIsNotEnabled()
        assertEquals(emptyList<String>(), said)
    }

    @Test
    fun acceptTakesTheRecommendationOnceAndSaysNothing() {
        setThread(question())

        composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG).performClick()
        composeRule.waitForIdle()

        assertEquals(1, accepts)
        assertEquals(emptyList<String>(), said)
    }

    @Test
    fun whileSendingTheBoxSendAndAcceptAreDisabledAndSendingShows() {
        setThread(question())
        composeRule.onNodeWithTag(QUESTION_BOX_TAG).performTextReplacement(TYPED)

        setSend(ThreadSend.Sending)

        composeRule.onNodeWithTag(QUESTION_BOX_TAG).assertIsNotEnabled()
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).assertIsNotEnabled()
        composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG).assertIsNotEnabled()
        composeRule.onNodeWithTag(QUESTION_SENDING_TAG).assertTextEquals("sending…")
    }

    @Test
    fun aFailedSendShowsItsReasonAndEnablesThemAgainWithTheWordsKept() {
        setThread(question())
        composeRule.onNodeWithTag(QUESTION_BOX_TAG).performTextReplacement(TYPED)

        setSend(ThreadSend.Failed(REFUSED))

        composeRule.onNodeWithTag(QUESTION_ERROR_TAG).assertTextEquals(REFUSED)
            .assert(SemanticsMatcher.expectValue(NoteToneKey, NoteTone.Error))
        composeRule.onNodeWithTag(QUESTION_BOX_TAG).assertIsEnabled()
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).assertIsEnabled().performClick()
        composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG).assertIsEnabled()
        composeRule.waitForIdle()
        assertEquals(listOf(TYPED), said)
    }

    @Test
    fun theThreadDrawsEachMessageButTheAskOldestFirstWithWhoWhenAndWhere() {
        val lines = listOf(
            line(1L, "conversation", "asked", QUESTION, session = "example-session"),
            line(2L, "owner", "said", "what does the split cost?", session = "example-session"),
            line(3L, "conversation", "replied", "one more screen to keep"),
        )

        setThread(question(), lines = lines)

        composeRule.onNodeWithTag(QUESTION_MESSAGE_TAG_PREFIX + 1).assertDoesNotExist()
        composeRule.onNodeWithTag(QUESTION_MESSAGE_TAG_PREFIX + 2)
            .assert(SemanticsMatcher.expectValue(MakerKey, "you"))
            .assert(SemanticsMatcher.expectValue(RailKey, Rail.YOU))
            .assertTextEquals("you", "22:15 · in the conversation", "what does the split cost?")
        composeRule.onNodeWithTag(QUESTION_MESSAGE_TAG_PREFIX + 3)
            .assert(SemanticsMatcher.expectValue(MakerKey, "director"))
            .assertTextEquals("the Director", "22:16", "one more screen to keep")
    }

    @Test
    fun theStateChipSaysTheDirectorAnsweredYouWhenItSaidTheLastWord() {
        setThread(question(), lines = listOf(line(2L, "owner", "said", "why?"), line(3L, "conversation", "replied", "because")))

        composeRule.onNodeWithTag(QUESTION_STATE_TAG, useUnmergedTree = true)
            .assertTextEquals("the Director answered you")
            .assert(SemanticsMatcher.expectValue(ChipToneKey, ChipTone.Attention))
    }

    @Test
    fun theStateChipSaysTheDirectorIsReadingYourAnswerWhenYouSaidTheLastWord() {
        setThread(question(), lines = listOf(line(2L, "owner", "said", "why?")))

        composeRule.onNodeWithTag(QUESTION_STATE_TAG, useUnmergedTree = true)
            .assertTextEquals("the Director is reading your answer")
            .assert(SemanticsMatcher.expectValue(ChipToneKey, ChipTone.Live))
    }

    @Test
    fun aThreadWithNoMessageHasNoStateChip() {
        setThread(question(), lines = listOf(line(1L, "conversation", "asked", QUESTION)))

        composeRule.onNodeWithTag(QUESTION_STATE_TAG, useUnmergedTree = true).assertDoesNotExist()
    }

    @Test
    fun theOtherPlacesLinkIsNamedForWhereItGoesAndCarriedOut() {
        setThread(question(), ThreadPlace.DESIGN, other = true)

        composeRule.onNodeWithTag(QUESTION_OTHER_TAG, useUnmergedTree = true).assertTextEquals("also in the conversation").performClick()
        composeRule.waitForIdle()

        assertEquals(1, others)
    }

    @Test
    fun inTheConversationTheLinkGoesToTheDesign() {
        setThread(question(), ThreadPlace.CONVERSATION, other = true)

        composeRule.onNodeWithTag(QUESTION_OTHER_TAG, useUnmergedTree = true).assertTextEquals("also in the design")
    }

    @Test
    fun withNoOtherPlaceTheHeadDrawsNoLink() {
        setThread(question(), ThreadPlace.DESIGN, other = false)

        composeRule.onNodeWithTag(QUESTION_OTHER_TAG, useUnmergedTree = true).assertDoesNotExist()
    }

    // Re-specified for round 8 Q10 and Q11: a settled question is one line, who settled it, the id, the short question,
    // the answer in bold and when, with how and where under it, where round 6 drew "accepted the recommendation" in place
    // of the answer.
    @Test
    fun aSettledQuestionAcceptedIsOneLineWithTheAnswerAndHowAndNoBoxOrAccept() {
        setThread(question(answer = SPLIT, accepted = true, maker = RecordMakerRow(kind = "owner_serve"), place = "design"))

        composeRule.onNodeWithTag(QUESTION_ANSWER_TAG).assertTextEquals("YOU SETTLED", QUESTION_KEY, "$QUESTION $SPLIT · $ANSWERED_CLOCK")
        composeRule.onNodeWithTag(QUESTION_MAKER_TAG).assertTextEquals("you accepted the recommendation, in the design")
        composeRule.onNodeWithTag(QUESTION_THREAD_TAG_PREFIX + QUESTION_KEY).assert(SemanticsMatcher.expectValue(RailKey, Rail.OK))
        composeRule.onNodeWithTag(QUESTION_BOX_TAG).assertDoesNotExist()
        composeRule.onNodeWithTag(QUESTION_SEND_TAG).assertDoesNotExist()
        composeRule.onNodeWithTag(QUESTION_ACCEPT_TAG).assertDoesNotExist()
        composeRule.onNodeWithTag(QUESTION_OPTION_TAG_PREFIX + 0).assertDoesNotExist()
    }

    // Re-specified for round 8 Q11 (round8-question-threads R3): an answer says where it was given by its place, as the
    // web's settled line does, where it said "in Orrery" for every answer through serve before places were recorded.
    @Test
    fun anAnswerGivenOnAContractSaysItWasOnTheContract() {
        setThread(question(answer = TYPED, maker = RecordMakerRow(kind = "owner_serve"), place = "contract"))

        composeRule.onNodeWithTag(QUESTION_MAKER_TAG)
            .assert(SemanticsMatcher.expectValue(MakerKey, "you"))
            .assertTextEquals("from your answer on the contract: “$TYPED”")
    }

    @Test
    fun anAnswerOnThePhoneOrWithNoPlaceReadsAsGivenInTheConversation() {
        setThread(question(answer = SPLIT, accepted = true, maker = RecordMakerRow(kind = "owner_serve"), place = "phone"))

        composeRule.onNodeWithTag(QUESTION_MAKER_TAG).assertTextEquals("you accepted the recommendation, in the conversation")
    }

    @Test
    fun anAnswerSettledFromWhatYouSaidInTheDesignQuotesItWithItsPlace() {
        setThread(question(answer = TYPED, maker = RecordMakerRow(kind = "owner_conversation", quote = QUOTE), place = "design"))

        composeRule.onNodeWithTag(QUESTION_MAKER_TAG).assertTextEquals("from your answer in the design: “$QUOTE”")
    }

    @Test
    fun anAnswerGivenInTheConversationQuotesYourReply() {
        setThread(question(answer = TYPED, maker = RecordMakerRow(kind = "owner_conversation", quote = QUOTE)))

        composeRule.onNodeWithTag(QUESTION_MAKER_TAG)
            .assert(SemanticsMatcher.expectValue(MakerKey, "you"))
            .assertTextEquals("from your reply in the conversation: “$QUOTE”")
    }

    // Re-specified for round 8 Q10: the Director's settling says its reason on the engine's rail, under "THE DIRECTOR
    // SETTLED"; the delegation it rests on is the design's banner's to quote, not each line's.
    @Test
    fun aQuestionTheDirectorSettledSaysItsReasonOnTheEnginesRail() {
        setThread(question(answer = TYPED, maker = RecordMakerRow(kind = "conversation", reason = REASON)))

        composeRule.onNodeWithTag(QUESTION_ANSWER_TAG).assertTextEquals("THE DIRECTOR SETTLED", QUESTION_KEY, "$QUESTION $TYPED · $ANSWERED_CLOCK")
        composeRule.onNodeWithTag(QUESTION_MAKER_TAG)
            .assert(SemanticsMatcher.expectValue(MakerKey, "director"))
            .assertTextEquals(REASON)
        composeRule.onNodeWithTag(QUESTION_THREAD_TAG_PREFIX + QUESTION_KEY).assert(SemanticsMatcher.expectValue(RailKey, Rail.ENGINE))
    }

    @Test
    fun aSettledQuestionsMessagesAreFoldedUntilItsFoldIsPressed() {
        val lines = listOf(line(2L, "owner", "said", "why?"), line(3L, "conversation", "replied", "because"))
        setThread(question(answer = TYPED, maker = RecordMakerRow(kind = "owner_serve")), lines = lines)

        composeRule.onNodeWithTag(QUESTION_FOLD_TAG).assertTextEquals("2 messages about it")
        composeRule.onNodeWithTag(QUESTION_MESSAGE_TAG_PREFIX + 2).assertDoesNotExist()

        composeRule.onNodeWithTag(QUESTION_FOLD_TAG).performClick()

        composeRule.onNodeWithTag(QUESTION_MESSAGE_TAG_PREFIX + 2).assertExists()
        composeRule.onNodeWithTag(QUESTION_MESSAGE_TAG_PREFIX + 3).assertExists()
    }

    @Test
    fun theConversationOffersAWayToTheThreadOnlyWhenItAskedTheQuestion() {
        val asked = listOf(ConvoEntry.DesignQuestion("example-design", QUESTION_KEY))
        val folds = mutableListOf<String>()
        val reveals = mutableListOf<String>()

        val press = threadInConversation(asked, "example-design", QUESTION_KEY, fold = { folds += "fold" }, reveal = { reveals += it })
        press?.invoke()

        assertEquals(listOf("fold"), folds)
        assertEquals(listOf("design-question:example-design:$QUESTION_KEY"), reveals)
        assertNull(threadInConversation(asked, "example-design", "Q8", fold = {}, reveal = {}))
    }
}
