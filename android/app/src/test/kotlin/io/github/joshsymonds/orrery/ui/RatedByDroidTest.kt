package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import io.github.joshsymonds.orrery.api.ContractFailureRatedRow
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractStageRow
import io.github.joshsymonds.orrery.api.ContractVersionRow
import io.github.joshsymonds.orrery.api.EpicContractRow
import io.github.joshsymonds.orrery.api.EpicFailureRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.time.ZoneOffset

// 13:21 UTC on a fixed day; every time is read in UTC and nothing reads the clock.
private const val RB_TIME = 1_700_054_460L
private const val RB_ID = "tidepool/office-alerts"

private fun rbRated(row: String, kind: String?, words: String = "", reason: String = "", time: Long = RB_TIME) = ContractFailureRatedRow(
    row = row,
    seq = if (kind == null) 0L else 3L,
    version = 1L,
    maker = kind?.let { RecordMakerRow(kind = it, reason = reason) },
    writer = "session",
    words = words,
    time = time,
)

private fun rbRecord(rated: List<ContractFailureRatedRow>): ContractRecordRow {
    val body = EpicContractRow(
        title = "Office alerts",
        approved = "",
        intent = "Synthetic intent.",
        failures = listOf(
            EpicFailureRow(id = "F1", text = "An alert is sent twice", rating = "limited", response = "R1"),
            EpicFailureRow(id = "F2", text = "An alert goes to the wrong port", rating = "serious", response = "R2"),
        ),
        care = "serious",
        additions = emptyList(),
        premises = emptyList(),
        exclusions = emptyList(),
        approach = "",
        alternatives = emptyList(),
        releaseSteps = emptyList(),
        releaseThen = "",
        checks = "",
        base = "",
        accepted = 0L,
    )
    return ContractRecordRow(
        contract = ContractRow(RB_ID, "tidepool", "Office alerts", "serious", "proposed", 1L, 0L, "convo", RB_TIME, RB_TIME),
        versions = listOf(ContractVersionRow(1L, body, emptyList(), emptyList(), "", "session", RB_TIME, emptyList(), emptyList())),
        states = emptyList(),
        stage = ContractStageRow(rated = rated),
    )
}

// Who rated a failure (round 8, the rated line; R2 of round8-rows-and-steps): under each failure the contract serves a rater
// for, "Rated by you · ‹time›" with your words quoted, or the Director with its reason; nothing under a failure with no
// rater. Read through the semantics tree in UTC.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
class RatedByDroidTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    @Test
    fun theOwnerRatesThroughTheAppOrInTheConversationWithHisWords() {
        assertEquals(
            MadeBy(WHO_YOU, "Rated", "13:21", where = "", words = "Agreed. A wrong port is as bad as it gets.", via = ""),
            ratedMarkOf(rbRated("F2", "owner_serve", words = "Agreed. A wrong port is as bad as it gets."), ZoneOffset.UTC),
        )
        assertEquals(WHO_YOU, ratedMarkOf(rbRated("F2", "owner_conversation", words = "serious"), ZoneOffset.UTC).who)
    }

    @Test
    fun theDirectorRatesWithItsReasonOrItsWholeVersionsWords() {
        assertEquals(
            MadeBy(WHO_DIRECTOR, "Rated", "13:21", where = "", words = "you said a lost alert is the worst case", via = ""),
            ratedMarkOf(rbRated("F2", "conversation", words = "ignored", reason = "you said a lost alert is the worst case"), ZoneOffset.UTC),
        )
        assertEquals(
            MadeBy(WHO_DIRECTOR, "Rated", "13:21", where = "", words = "first draft", via = ""),
            ratedMarkOf(rbRated("F2", kind = null, words = "first draft"), ZoneOffset.UTC),
        )
    }

    private fun draw(rated: List<ContractFailureRatedRow>) {
        val view = contractViewOf(ContractInput(rbRecord(rated), zone = ZoneOffset.UTC))
        composeRule.setContent { MaterialTheme { ContractPage(view, PageParts()) } }
    }

    @Test
    fun aFailureTheOwnerRatedSaysSoUnderItWithHisWordsQuoted() {
        draw(listOf(rbRated("F2", "owner_serve", words = "Agreed. A wrong port is as bad as it gets.")))

        composeRule.onNodeWithTag(FAILURE_RATED_TAG_PREFIX + "F2")
            .assert(SemanticsMatcher.expectValue(MakerKey, WHO_YOU))
            .assertTextEquals("Rated by you · 13:21", "“Agreed. A wrong port is as bad as it gets.”")
        composeRule.onAllNodesWithTag(FAILURE_RATED_TAG_PREFIX + "F1").assertCountEquals(0)
    }

    @Test
    fun aFailureTheDirectorRatedNamesItWithItsReason() {
        draw(listOf(rbRated("F1", "conversation", reason = "a repeat costs the office little")))

        composeRule.onNodeWithTag(FAILURE_RATED_TAG_PREFIX + "F1")
            .assert(SemanticsMatcher.expectValue(MakerKey, WHO_DIRECTOR))
            .assertTextEquals("Rated by the Director · 13:21", "a repeat costs the office little")
    }

    @Test
    fun aFailureRatedTwiceSaysWhoRatedItLast() {
        draw(
            listOf(
                rbRated("F2", "owner_serve", words = "serious", time = RB_TIME - 3_600L),
                rbRated("F2", kind = null, words = "revised", time = RB_TIME),
            ),
        )

        composeRule.onNodeWithTag(FAILURE_RATED_TAG_PREFIX + "F2").assertTextEquals("Rated by the Director · 13:21", "revised")
    }

    @Test
    fun noRaterServedDrawsNoRatedLine() {
        draw(emptyList())

        composeRule.onAllNodesWithTag(FAILURE_RATED_TAG_PREFIX + "F1").assertCountEquals(0)
        composeRule.onAllNodesWithTag(FAILURE_RATED_TAG_PREFIX + "F2").assertCountEquals(0)
    }
}
