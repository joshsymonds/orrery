package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextContains
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.EpicQuestionChoiceRow
import io.github.joshsymonds.orrery.api.EpicQuestionRow
import io.github.joshsymonds.orrery.api.EpicRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val NOW = 1_700_000_000L
private const val ASK_TAG = "ask"
private const val OTHER_TAG = "ask-other"
private const val OTHER_TEXT_TAG = "ask-other-text"
private const val OPTION_TAG = "ask-option:1"
private const val RECORD_TAG = "ask-record"

private fun questionOf(offersOther: Boolean): EpicQuestionRow = EpicQuestionRow(
    id = "Q1",
    text = "Which index should the backfill add?",
    turn = 1L,
    asked = NOW - 120,
    choices = listOf(
        EpicQuestionChoiceRow("partial", "Add a partial index on open shifts only."),
        EpicQuestionChoiceRow("composite", "Add a composite index on keeper and shift."),
    ),
    offersOther = offersOther,
)

private fun detailOf(question: EpicQuestionRow): EpicDetail = EpicDetail(
    epic = EpicRow(
        id = "example-repo/example-epic",
        repository = "example-repo",
        slug = "example-epic",
        outcome = "",
        changed = NOW - 30,
        live = true,
        runningSteps = emptyList(),
        endedSteps = 0,
        path = "/home/user/example-repo",
    ),
    steps = emptyList(),
    questions = listOf(question),
    parked = "",
)

// An epic's question draws its Ask in Now, and its Something else words choice only when the question offers other.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class AskOtherWhereReadTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun setNow(question: EpicQuestionRow) {
        val detail = detailOf(question)
        composeRule.setContent {
            MaterialTheme {
                NowAsk(
                    detail = detail,
                    now = NOW,
                    onAnswer = { _, _, _ -> },
                    onRetry = {},
                    onStop = {},
                    onResume = {},
                )
            }
        }
    }

    @Test
    fun epicQuestionOtherWhereReadOffersSomethingElseAfterItsChoices() {
        setNow(questionOf(offersOther = true))

        composeRule.onNodeWithTag(ASK_TAG).assertIsDisplayed()
        composeRule.onNodeWithTag(OTHER_TAG).assertIsDisplayed()
    }

    @Test
    fun epicQuestionOtherWhereReadDrawsNoSomethingElseWhenItDoesNotOfferOther() {
        setNow(questionOf(offersOther = false))

        composeRule.onNodeWithTag(ASK_TAG).assertIsDisplayed()
        assertEquals(0, composeRule.onAllNodesWithTag(OTHER_TAG).fetchSemanticsNodes().size)
        assertEquals(0, composeRule.onAllNodesWithTag(OTHER_TEXT_TAG).fetchSemanticsNodes().size)
    }

    @Test
    fun epicQuestionOtherWhereReadRecordsAChoiceThatDoesNotOfferOther() {
        setNow(questionOf(offersOther = false))

        composeRule.onNodeWithTag(OPTION_TAG).performClick()

        composeRule.onNodeWithTag(RECORD_TAG).assertTextContains(
            "owner: Add a partial index on open shifts only.",
            substring = true,
        )
    }
}
