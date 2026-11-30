package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractDecisionRow
import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRefusalRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractRowWriteRow
import io.github.joshsymonds.orrery.api.ContractShownRow
import io.github.joshsymonds.orrery.api.ContractStageRow
import io.github.joshsymonds.orrery.api.ContractStateRow
import io.github.joshsymonds.orrery.api.ContractVersionRow
import io.github.joshsymonds.orrery.api.ContractWorkingRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDecisionRow
import io.github.joshsymonds.orrery.api.DesignDelegationRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.EpicAdditionRow
import io.github.joshsymonds.orrery.api.EpicContractRow
import io.github.joshsymonds.orrery.api.EpicFailureRow
import io.github.joshsymonds.orrery.api.EpicPremiseRow
import io.github.joshsymonds.orrery.api.EpicReleaseStepRow
import io.github.joshsymonds.orrery.api.EpicRequirementRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.ZoneOffset

// What the contract page draws from one Contracts.Get, as web/src/contractrecord.tsx works it out. Every time is a
// fixture read in UTC; 15:03 on a fixed day.
private const val CV_T = 1_700_060_580L
private const val CV_ID = "tidepool/office-alerts"
private val CV_UTC = ZoneOffset.UTC

private fun cvBody(
    steps: List<EpicReleaseStepRow> = emptyList(),
    additions: List<EpicAdditionRow> = emptyList(),
    failures: List<EpicFailureRow> = listOf(EpicFailureRow("F1", "A send fails", "severe", "retry")),
    premises: List<EpicPremiseRow> = listOf(EpicPremiseRow("P1", "The office answers", "we wait")),
    care: String = "severe",
) = EpicContractRow(
    title = "Office alerts",
    approved = "",
    intent = "Alert the office.",
    failures = failures,
    care = care,
    additions = additions,
    premises = premises,
    exclusions = emptyList(),
    approach = "",
    alternatives = emptyList(),
    releaseSteps = steps,
    releaseThen = "",
    checks = "",
    base = "",
    accepted = 0L,
)

private val cvSteps = listOf(
    EpicReleaseStepRow("Deploy", "prod", "git revert"),
    EpicReleaseStepRow("Notify", "office", "none"),
)

private fun cvVersion(
    number: Long,
    body: EpicContractRow = cvBody(),
    decisions: List<ContractDecisionRow> = emptyList(),
    requirements: List<EpicRequirementRow> = listOf(EpicRequirementRow("R1", "Alerts arrive", "go test", "check")),
    time: Long = CV_T,
    changed: List<String> = emptyList(),
) = ContractVersionRow(number, body, requirements, decisions, "", "session", time, changed, emptyList())

private fun cvRecord(
    vararg versions: ContractVersionRow,
    state: String = "proposed",
    left: List<ContractLeftRow> = emptyList(),
    stage: ContractStageRow = ContractStageRow(),
    states: List<ContractStateRow> = emptyList(),
) = ContractRecordRow(
    contract = ContractRow(CV_ID, "tidepool", "Office alerts", "severe", state, versions.lastOrNull()?.version ?: 0, 0, "convo", CV_T, CV_T),
    versions = versions.toList(),
    states = states,
    stage = stage.copy(left = left.ifEmpty { stage.left }),
)

private fun cvLeft(kind: String, ref: String) = ContractLeftRow(kind, ref, "the server's phrase")

private fun cvView(
    record: ContractRecordRow,
    design: DesignRecordRow? = null,
    picked: Long? = null,
    live: Boolean = true,
    newer: Pair<Long, Long>? = null,
    hasEpic: Boolean = false,
) = contractViewOf(
    ContractInput(record = record, design = design, picked = picked, live = live, newer = newer, hasEpic = hasEpic, zone = CV_UTC),
)

private fun cvQuestion(id: Long, contract: String, answer: String = "") =
    DesignQuestionRow(design = "tidepool/alerts", id = id, contract = contract, text = "Q$id?", answer = answer, answered = if (answer.isEmpty()) 0L else CV_T)

private fun cvDesign(
    questions: List<DesignQuestionRow> = emptyList(),
    delegations: List<DesignDelegationRow> = emptyList(),
    contracts: List<DesignContractRow> = listOf(DesignContractRow(CV_ID, "Office alerts", "tidepool", "proposed", 1, emptyList(), "", "")),
) = DesignRecordRow(
    design = DesignRow("tidepool/alerts", "Alerts", "convo", CV_T, false, "", contracts),
    delegations = delegations,
    stage = DesignStageRow(questions = questions),
)

class ContractViewTest {
    @Test
    fun theStepsToMarkShownAreTheOnesTheServerLeavesByItsRefs() {
        // The server names release steps S1…Sn and leaves every unshown one, whatever its undo, at severe care.
        val record = cvRecord(
            cvVersion(1, cvBody(steps = cvSteps)),
            left = listOf(cvLeft("not_shown", "S1"), cvLeft("not_shown", "S2")),
        )

        val view = cvView(record)

        assertEquals(1L to listOf("S1", "S2"), view.watch)
        assertTrue(view.marks.unread)
        assertFalse(view.marks.read)
        assertEquals(FootState.Closed(listOf("read “can’t be undone”")), view.foot)
    }

    @Test
    fun onceEveryStepIsShownNothingIsWatchedAndTheSectionWasRead() {
        val record = cvRecord(
            cvVersion(1, cvBody(steps = cvSteps)),
            stage = ContractStageRow(shown = listOf(ContractShownRow(1, "S1"), ContractShownRow(1, "S2"))),
        )

        val view = cvView(record)

        assertNull(view.watch)
        assertFalse(view.marks.unread)
        assertTrue(view.marks.read)
        assertEquals(FootState.Ready(1), view.foot)
    }

    @Test
    fun noStepIsWatchedWhileTheWorkingCopyOrAnOlderVersionIsDrawn() {
        val left = listOf(cvLeft("not_shown", "S1"), cvLeft("revising", CV_ID))
        val working = ContractWorkingRow(version = 2, contract = cvBody(steps = cvSteps))
        val writing = cvRecord(cvVersion(1, cvBody(steps = cvSteps)), left = left, stage = ContractStageRow(working = working))
        assertNull(cvView(writing).watch)

        val older = cvRecord(cvVersion(1, cvBody(steps = cvSteps)), cvVersion(2, cvBody(steps = cvSteps)), left = listOf(cvLeft("not_shown", "S1")))
        assertNull(cvView(older, picked = 1).watch)
    }

    @Test
    fun aQuestionOfTheWholeDesignIsCarriedByEveryContractUntilItIsAnswered() {
        val design = cvDesign(
            questions = listOf(
                cvQuestion(1, CV_ID),
                cvQuestion(2, ""),
                cvQuestion(3, "tidepool/change-feed"),
                cvQuestion(4, "", answer = "yes"),
                cvQuestion(5, CV_ID, answer = "no"),
            ),
        )

        val view = cvView(cvRecord(cvVersion(1)), design = design)

        assertEquals(listOf(1L, 2L, 5L), view.questions.map { it.id })
        assertEquals(2, view.open)
    }

    @Test
    fun theOpenCountIsNeverFewerThanTheServerLeaves() {
        val view = cvView(cvRecord(cvVersion(1), left = listOf(cvLeft("question", "Q1"), cvLeft("question", "Q2"))))

        assertEquals(2, view.open)
        assertEquals(FootState.Closed(listOf("2 decisions (Q1, Q2)")), view.foot)
    }

    @Test
    fun theBarIsReadyOnlyWhenNothingIsLeft() {
        assertEquals(FootState.Ready(1), cvView(cvRecord(cvVersion(1))).foot)
        assertEquals(
            FootState.Closed(listOf("1 added row (A1)")),
            cvView(cvRecord(cvVersion(1), left = listOf(cvLeft("addition", "A1")))).foot,
        )
    }

    @Test
    fun anEndedConversationOffersAcceptOnlyWhenNothingIsLeft() {
        assertEquals(FootState.Ended(1, ready = true), cvView(cvRecord(cvVersion(1)), live = false).foot)
        assertEquals(
            FootState.Ended(1, ready = false),
            cvView(cvRecord(cvVersion(1), left = listOf(cvLeft("decision", "D1"))), live = false).foot,
        )
    }

    @Test
    fun aWorkingCopyMarksTheRowsTheDirectorRevisesWritesAndRemoves() {
        val newest = cvVersion(
            1,
            cvBody(failures = listOf(EpicFailureRow("F1", "a", "severe", "r"), EpicFailureRow("F2", "b", "limited", "r"))),
        )
        val working = ContractWorkingRow(
            version = 1,
            contract = cvBody(failures = listOf(EpicFailureRow("F1", "a2", "severe", "r"), EpicFailureRow("F3", "c", "limited", "r"))),
            requirements = listOf(EpicRequirementRow("R1", "Alerts arrive", "go test", "check")),
            changedRows = listOf("F1"),
        )
        val record = cvRecord(newest, left = listOf(cvLeft("revising", CV_ID)), stage = ContractStageRow(working = working))

        val view = cvView(record)

        assertEquals(mapOf("F1" to RowPending.CHANGING, "F3" to RowPending.ADDING, "F2" to RowPending.REMOVING), view.marks.pending)
        assertEquals(listOf("F1", "F3", "F2"), view.body?.contract?.failures?.map { it.id })
        assertEquals(FootState.Revising(1), view.foot)
        assertFalse(view.keeping)
    }

    @Test
    fun aStruckAdditionWaitsForTheNextVersionAndItsRowsAreBeingRemoved() {
        val addition = EpicAdditionRow("R4", "Retry three times", "flaky", "a day")
        val writes = listOf(
            ContractRowWriteRow(seq = 1, version = 1, row = "A1", action = "strike", words = "no", maker = RecordMakerRow("owner_serve"), time = CV_T),
            ContractRowWriteRow(seq = 2, version = 1, row = "R1", action = "remove", depends = "A1", time = CV_T),
        )
        val record = cvRecord(cvVersion(1, cvBody(additions = listOf(addition))), stage = ContractStageRow(writes = writes))

        val view = cvView(record)

        val struck = view.additions.single() as AdditionDecision.Struck
        assertEquals(listOf("R1"), struck.removed)
        assertEquals(WHO_YOU, struck.by.who)
        assertEquals(mapOf("R1" to RowPending.REMOVING), view.marks.pending)
        assertEquals(FootState.Revising(1), view.foot)
    }

    @Test
    fun anAdditionWasFirstAskedWhenTheFirstVersionHoldingItWasStored() {
        val addition = EpicAdditionRow("R4", "Retry three times", "flaky", "a day")
        val record = cvRecord(
            cvVersion(1, cvBody(additions = listOf(addition)), time = CV_T),
            cvVersion(2, cvBody(additions = listOf(addition)), time = CV_T + 240),
        )

        assertEquals(listOf("15:03"), cvView(record).asked)
    }

    @Test
    fun anOlderVersionIsDrawnReadOnlyWithItsBannerAndAClosedBarThatNamesNothing() {
        val record = cvRecord(cvVersion(1), cvVersion(2))

        val view = cvView(record, picked = 1)

        assertEquals(1L, view.body?.version)
        assertEquals(1L to 2L, view.older)
        assertFalse(view.attending)
        assertFalse(view.talking)
        assertEquals(FootState.Closed(emptyList()), view.foot)
        assertEquals(listOf(2L, 1L), view.line.versions.map { it.version })
        assertEquals(listOf(false, true), view.line.versions.map { it.drawn })
        assertEquals(listOf(true, false), view.line.versions.map { it.newest })
    }

    @Test
    fun aNewerVersionTheAcceptFoundIsTheBarsState() {
        assertEquals(FootState.Newer(1, 2), cvView(cvRecord(cvVersion(1), cvVersion(2)), picked = 1, newer = 1L to 2L).foot)
    }

    @Test
    fun anAcceptedContractSaysWhoAcceptedItAndWhetherItHasAnEpic() {
        val change = ContractStateRow("accepted", 1, "owner", "", "", CV_T + 60, maker = RecordMakerRow("owner_serve"))
        val record = cvRecord(cvVersion(1), state = "accepted", states = listOf(change))

        val view = cvView(record, hasEpic = true)

        val mark = MadeBy(WHO_YOU, "Accepted", "15:04", "", "", "the app")
        assertEquals(FootState.Accepted(1, mark, epic = true), view.foot)
        assertEquals(mark, view.line.by)
        assertTrue(view.frozen)
        assertFalse(view.canSetAside)
        assertTrue(cvView(record, hasEpic = false).canSetAside)
    }

    @Test
    fun aSetAsideContractSaysWhenAndCanBeReopened() {
        val change = ContractStateRow("set_aside", 1, "owner", "", "not now", CV_T + 420, maker = RecordMakerRow("owner_conversation"))
        val view = cvView(cvRecord(cvVersion(1), state = "set_aside", states = listOf(change)))

        val foot = view.foot as FootState.Aside
        assertEquals("15:10", foot.at)
        assertEquals("the conversation", foot.by?.via)
        assertTrue(view.canReopen)
    }

    @Test
    fun aReopenedContractSaysWhenItWasSetAsideAndWithWhatWords() {
        val states = listOf(
            ContractStateRow("set_aside", 1, "owner", "", "not now", CV_T + 420),
            ContractStateRow("proposed", 1, "owner", "", "", CV_T + 2220),
        )

        assertEquals("Reopened 15:40. It was set aside at 15:10: “not now”", cvView(cvRecord(cvVersion(1), states = states)).reopened)
    }

    @Test
    fun aRefusedProposalIsNotProposedAndItsRowIsRefused() {
        val refusal = ContractRefusalRow(seq = 1, version = 1, field = "R1", text = "R1: it names no evidence.", time = CV_T)
        val working = ContractWorkingRow(version = 0, contract = cvBody())
        val record = cvRecord(stage = ContractStageRow(working = working, refusals = listOf(refusal)))

        val view = cvView(record)

        assertEquals(mapOf("R1" to "it names no evidence."), view.marks.refused)
        assertTrue(view.drafting)
        assertEquals(FootState.Drafting, view.foot)
        assertEquals("not proposed · refused 15:03", view.line.record)
    }

    @Test
    fun theDelegationBannerSaysWhatTheDirectorDidToThisContract() {
        val delegation = DesignDelegationRow(
            seq = 1,
            message = "Decide for me.",
            time = CV_T - 3900,
            decisions = listOf(
                DesignDecisionRow(kind = "answer", ref = "Q3"),
                DesignDecisionRow(kind = "accept", ref = CV_ID, time = CV_T + 300),
                DesignDecisionRow(kind = "accept", ref = "tidepool/change-feed"),
            ),
        )
        val design = cvDesign(questions = listOf(cvQuestion(3, CV_ID, answer = "the next two days")), delegations = listOf(delegation))

        val delegated = cvView(cvRecord(cvVersion(1)), design = design).delegated

        assertEquals("Under it the Director settled Q3 and accepted this contract at 15:08.", delegated?.did)
        assertEquals(listOf(DelegationMark(1, MadeBy(WHO_YOU, "Delegated", "13:58", "", "Decide for me.", ""))), delegated?.delegations)
        val untouched = cvDesign(delegations = listOf(delegation.copy(decisions = listOf(DesignDecisionRow(kind = "accept", ref = "x")))))
        assertNull(cvView(cvRecord(cvVersion(1)), design = untouched).delegated)
    }

    @Test
    fun theBandListsTheDesignsContractsInStartOrderWithThisOneCurrent() {
        val contracts = listOf(
            DesignContractRow("tidepool/history", "History", "tidepool", "proposed", 2, listOf(CV_ID), "", ""),
            DesignContractRow(CV_ID, "Office alerts", "tidepool", "proposed", 1, emptyList(), "", ""),
        )

        val band = cvView(cvRecord(cvVersion(1)), design = cvDesign(contracts = contracts)).band

        assertEquals(listOf("office-alerts", "history"), band.map { it.name })
        assertEquals(listOf(true, false), band.map { it.current })
        assertEquals("proposed · nothing left", band.first().state.word)
        assertEquals("proposed", band.last().state.word)
    }

    @Test
    fun theDecisionLineNamesTheFailuresThatSetTheCare() {
        val failures = listOf(
            EpicFailureRow("F1", "a", "severe", "r"),
            EpicFailureRow("F2", "b", "limited", "r"),
            EpicFailureRow("F3", "c", "severe", "r"),
        )

        assertEquals(listOf("F1", "F3"), cvView(cvRecord(cvVersion(1, cvBody(failures = failures)))).line.careBy)
    }
}
