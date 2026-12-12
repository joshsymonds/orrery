package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractLengthRow
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractStageRow
import io.github.joshsymonds.orrery.api.DesignApproachRow
import io.github.joshsymonds.orrery.api.DesignChoiceRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDecisionRow
import io.github.joshsymonds.orrery.api.DesignDelegationRow
import io.github.joshsymonds.orrery.api.DesignDraftRow
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignRowRefRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStartAfterRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import java.util.TimeZone
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

// The words round 8 composes from a design's record (web/src/designwords.ts), read at a fixed now with clocks in UTC: the
// stage a design is at and what each stage says, Now's sentence and what waits on the owner, how a contract stands, the
// research and steelman returns read as their fields, the log's sentences, and what Decided for you lists.
class DesignWordsTest {
    private companion object {
        // 1_700_000_000 is 22:13:20 in UTC; NOW is 3:12 after it.
        const val BASE = 1_700_000_000L
        const val NOW = BASE + 192L
        const val DESIGN = "example-owner/example-design"
    }

    private val originalZone: TimeZone = TimeZone.getDefault()

    @Before
    fun useUtc() {
        TimeZone.setDefault(TimeZone.getTimeZone("UTC"))
    }

    @After
    fun restoreZone() {
        TimeZone.setDefault(originalZone)
    }

    private fun contract(id: String, state: String = "proposed", position: Long = 1L, after: List<String> = emptyList(), epicPhase: String = "", epic: String = "") =
        DesignContractRow(id = id, title = "Title of $id", repository = "example-repo", state = state, position = position, after = after, epic = epic, epicPhase = epicPhase)

    private fun step(id: String, kind: String, status: String = "done", subject: String = "where is it?", report: String = "", verdict: String = "", counted: Boolean = false) =
        DesignStepRow(step = id, kind = kind, subject = subject, created = BASE, status = status, report = report, verdict = verdict, counted = counted)

    private fun question(id: Long, answer: String = "", contract: String = "", text: String = "Which way?", maker: RecordMakerRow? = null) =
        DesignQuestionRow(design = DESIGN, id = id, contract = contract, text = text, asked = BASE, answer = answer, maker = maker, answered = if (answer.isEmpty()) 0L else BASE)

    private fun item(id: String, disposition: String = "open", kind: String = "", origin: String = "discovery") =
        DesignLedgerItemRow(id = id, origin = origin, impact = "Impact $id", disposition = disposition, maker = if (kind.isEmpty()) null else RecordMakerRow(kind = kind))

    private fun record(
        contracts: List<DesignContractRow> = emptyList(),
        stage: DesignStageRow = DesignStageRow(),
        approaches: List<DesignApproachRow> = emptyList(),
        choice: DesignChoiceRow? = null,
        log: List<DesignLogRow> = emptyList(),
        delegations: List<DesignDelegationRow> = emptyList(),
    ) = DesignRecordRow(
        design = DesignRow(DESIGN, "Example design", "example-session", BASE, false, "", contracts),
        approaches = approaches,
        choice = choice,
        log = log,
        delegations = delegations,
        stage = stage,
    )

    private fun facts(record: DesignRecordRow, gets: Map<String, ContractRecordRow> = emptyMap()) =
        DesignFacts(record, record.stage ?: DesignStageRow(), gets, NOW)

    private fun get(id: String, left: List<ContractLeftRow> = emptyList(), length: ContractLengthRow? = null) = ContractRecordRow(
        contract = ContractRow(id, "example-repo", "Title", "serious", "proposed", 2L, 0L, "example-session", BASE, BASE),
        versions = emptyList(),
        states = emptyList(),
        stage = ContractStageRow(left = left, length = length),
    )

    private fun approach(seq: Long, name: String, recommended: Boolean = false) =
        DesignApproachRow(seq = seq, name = name, recommended = recommended, time = BASE)

    // ---------- the strip ----------

    @Test
    fun aDesignReachesEachStageByTheFirstRuleThatHolds() {
        val stage = DesignStageRow()
        assertEquals("Research", reachedOf(stage, emptyList(), emptyList()))
        assertEquals("Questions", reachedOf(DesignStageRow(questions = listOf(question(1L))), emptyList(), emptyList()))
        assertEquals("Design", reachedOf(stage, emptyList(), listOf(contract("o/a", state = "drafting"))))
        assertEquals("Steelman", reachedOf(DesignStageRow(steps = listOf(step("d", "discovery"))), emptyList(), emptyList()))
        assertEquals("Closure", reachedOf(DesignStageRow(steps = listOf(step("c", "closure"))), emptyList(), emptyList()))
        assertEquals("Proposed", reachedOf(stage, emptyList(), listOf(contract("o/a", state = "set_aside"))))
        assertEquals(REACHED_DONE, reachedOf(stage, emptyList(), listOf(contract("o/a", state = "accepted"))))
    }

    @Test
    fun researchStaysCurrentWithItsQuestionsOutWhileAScoutStillRuns() {
        val stage = DesignStageRow(steps = listOf(step("r1", "research", status = "running")), questions = listOf(question(1L)))

        assertEquals("Research", reachedOf(stage, emptyList(), emptyList()))
        val words = stageWordsOf(facts(record(stage = stage)), "Research")
        assertEquals("1 scout out", words["Research"])
        assertEquals("1 asked · 0 settled", words["Questions"])
    }

    @Test
    fun theCurrentResearchCountsItsStepsByHowEachStands() {
        val stage = DesignStageRow(
            steps = listOf(
                step("r1", "research"),
                step("r2", "research"),
                step("r3", "research"),
                step("r4", "research", status = "running"),
                step("r5", "research", status = "blocked"),
            ),
        )

        assertEquals("3 back · 1 running · 1 blocked", stageWordsOf(facts(record(stage = stage)), "Research")["Research"])
        assertEquals(
            "Three scouts are back, one is still reading, and one could not run.",
            nowSentenceOf(facts(record(stage = stage)), "Research", null),
        )
    }

    @Test
    fun questionsSayWhichOneTheDirectorAnsweredInItsThread() {
        val stage = DesignStageRow(questions = listOf(question(1L, "a"), question(2L, "b"), question(3L)))
        val log = listOf(DesignLogRow(seq = 1L, maker = RecordMakerRow(kind = "conversation"), what = "replied", ids = listOf("Q3")))

        assertEquals("2 of 3 settled · Q3: the Director answered you", stageWordsOf(facts(record(stage = stage, log = log)), "Questions")["Questions"])
    }

    @Test
    fun theDesignStageNamesTheApproachesAndTheRecommendedOneByItsLetter() {
        val approaches = listOf(approach(1L, "Table", recommended = true), approach(2L, "List"), approach(3L, "Queue"))

        assertEquals("3 approaches · A recommended", stageWordsOf(facts(record(approaches = approaches)), "Design")["Design"])
    }

    @Test
    fun aRunningDiscoverySaysItsClock() {
        val stage = DesignStageRow(steps = listOf(step("d", "discovery", status = "running")))

        assertEquals("discovery running · 3:12", stageWordsOf(facts(record(stage = stage)), "Steelman")["Steelman"])
    }

    @Test
    fun aReturnedDiscoverySaysItsFindingsAndWhichAreYours() {
        val stage = DesignStageRow(
            steps = listOf(step("d", "discovery", verdict = "NEEDS_DECISION", counted = true)),
            ledger = listOf(item("D1", "adopted", "conversation"), item("D2", "adopted", "conversation"), item("D3"), item("D4")),
        )

        assertEquals("4 findings · 2 handled · 2 are yours", stageWordsOf(facts(record(stage = stage)), "Steelman")["Steelman"])
    }

    @Test
    fun aBlockedDiscoveryLeavesThePass() {
        val stage = DesignStageRow(steps = listOf(step("d", "discovery", verdict = "BLOCKED")))

        assertEquals("blocked · the pass is still left", stageWordsOf(facts(record(stage = stage)), "Steelman")["Steelman"])
    }

    @Test
    fun theProposedStageCountsWhatIsAcceptedAndForYou() {
        val contracts = listOf(contract("o/a", "accepted"), contract("o/b", "accepted"), contract("o/c", "accepted"), contract("o/d"))
        val delegation = DesignDelegationRow(
            seq = 1L,
            decisions = listOf(
                DesignDecisionRow(kind = "accept", ref = "o/a"),
                DesignDecisionRow(kind = "accept", ref = "o/b"),
                DesignDecisionRow(kind = "accept", ref = "o/c"),
            ),
        )

        assertEquals("3 of 4 accepted · 3 for you", stageWordsOf(facts(record(contracts, delegations = listOf(delegation))), "Proposed")["Proposed"])
    }

    @Test
    fun theDesignWaitsOnTheOwnerWhileApproachesWaitForAChoice() {
        assertTrue(waitsOnOwner(facts(record(approaches = listOf(approach(1L, "A"))))))
        assertFalse(waitsOnOwner(facts(record(approaches = listOf(approach(1L, "A")), choice = DesignChoiceRow(approach = 1L)))))
    }

    // ---------- now ----------

    @Test
    fun theDesignSentenceNamesTheRecommendedApproach() {
        val approaches = listOf(approach(1L, "Table", recommended = true), approach(2L, "List"))

        assertEquals(
            "The Director compared two approaches and recommends Table. It goes on with that one unless you say otherwise.",
            nowSentenceOf(facts(record(approaches = approaches)), "Design", null),
        )
    }

    @Test
    fun anEndedConversationIsToldInNowsSentence() {
        assertEquals(
            "No scout is out yet. The conversation that worked this design ended two days ago.",
            nowSentenceOf(facts(record()), "Research", NOW - 2 * 86_400L),
        )
    }

    @Test
    fun oneOpenQuestionIsANeedThatGoesToItsThread() {
        val stage = DesignStageRow(questions = listOf(question(2L, contract = "o/office-alerts", text = "Which store?\nmore")))

        val needs = needsOf(facts(record(stage = stage)))

        assertEquals(listOf(DesignNeed(Glyph.QUESTION, listOf("Q2"), "office-alerts", ": Which store?", "Go to it", NeedGo.Anchor("Q2"))), needs)
    }

    @Test
    fun severalOpenQuestionsAreOneNeedThatGoesToTheQuestions() {
        val stage = DesignStageRow(questions = listOf(question(1L), question(2L)))

        val need = needsOf(facts(record(stage = stage))).single()

        assertEquals(listOf("Q1", "Q2"), need.ids)
        assertEquals("Go to them", need.act)
        assertEquals(NeedGo.Anchor(ANCHOR_QUESTIONS), need.go)
    }

    @Test
    fun findingsThatWaitOnTheOwnerGoToTheLedger() {
        val stage = DesignStageRow(ledger = listOf(item("D1"), item("D2")))

        val need = needsOf(facts(record(stage = stage))).single()

        assertEquals("two findings the steelman raised wait on you", need.text)
        assertEquals(NeedGo.Anchor(ANCHOR_LEDGER), need.go)
    }

    @Test
    fun aProposedContractsNeedSaysWhatItLeavesAndOpensIt() {
        val contracts = listOf(contract("o/office-alerts"))
        val stage = DesignStageRow(questions = listOf(question(3L, "x", contract = "o/office-alerts", text = "Quiet hours?")))
        val left = listOf(ContractLeftRow(kind = "question", ref = "Q3"), ContractLeftRow(kind = "addition", ref = "A1"))

        val need = needsOf(facts(record(contracts, stage), mapOf("o/office-alerts" to get("o/office-alerts", left)))).single()

        assertEquals(DesignNeed(Glyph.QUESTION, listOf("Q3"), "office-alerts", ": Quiet hours? Also one added row", "Read and decide", NeedGo.Contract("o/office-alerts")), need)
    }

    @Test
    fun aContractTheDirectorIsRevisingWaitsOnNoOne() {
        val contracts = listOf(contract("o/a"))
        val gets = mapOf("o/a" to get("o/a", listOf(ContractLeftRow(kind = "revising"))))

        assertEquals(emptyList<DesignNeed>(), needsOf(facts(record(contracts), gets)))
    }

    // ---------- the contracts ----------

    @Test
    fun aProposedContractStandsByWhatItLeaves() {
        val contracts = listOf(contract("o/a"))
        val gets = mapOf("o/a" to get("o/a", listOf(ContractLeftRow(kind = "decision"), ContractLeftRow(kind = "addition"), ContractLeftRow(kind = "not_shown"))))

        val stand = standOf(contracts.single(), contracts, gets)

        assertEquals(StandKey.PROPOSED, stand.key)
        assertEquals("1 decision · 1 added row · read “can’t be undone”", stand.blocker)
        assertEquals(StandKey.READY, standOf(contracts.single(), contracts, mapOf("o/a" to get("o/a"))).key)
    }

    @Test
    fun aContractAfterOneSetAsideCannotStart() {
        val contracts = listOf(
            contract("o/pilot-push", "set_aside"),
            contract("o/alerts", "accepted", position = 2L, after = listOf("o/pilot-push"), epicPhase = "held"),
        )

        val stand = standOf(contracts[1], contracts, emptyMap())

        assertEquals(StandKey.BLOCKED, stand.key)
        assertEquals("starts after pilot-push, which is set aside", stand.blocker)
        assertEquals(listOf(AfterChip("o/pilot-push", "pilot-push", met = false, broken = true)), afterChipsOf(contracts[1], contracts))
    }

    @Test
    fun anAfterChipCarriesTheReasonItsContractStartsAfterIt() {
        val contracts = listOf(
            contract("o/change-feed"),
            contract("o/pilot-push"),
            contract("o/alerts", position = 3L, after = listOf("o/change-feed", "o/pilot-push")).copy(
                startsAfter = listOf(DesignStartAfterRow("o/change-feed", "it reads the feed's changes"), DesignStartAfterRow("o/pilot-push")),
            ),
        )

        assertEquals(
            listOf(
                AfterChip("o/change-feed", "change-feed", met = false, broken = false, reason = "it reads the feed's changes"),
                AfterChip("o/pilot-push", "pilot-push", met = false, broken = false, reason = ""),
            ),
            afterChipsOf(contracts[2], contracts),
        )
    }

    @Test
    fun aWaitingContractSaysWhatItWaitsFor() {
        val contracts = listOf(
            contract("o/change-feed", "accepted", epicPhase = "accepted"),
            contract("o/alerts", "accepted", position = 2L, after = listOf("o/change-feed"), epicPhase = "held"),
        )

        assertEquals("waits for change-feed", standOf(contracts[1], contracts, emptyMap()).words)
    }

    @Test
    fun aHeldContractThatStartsAfterADraftWaitsForItByName() {
        val contracts = listOf(
            contract("o/change-feed", "accepted", epicPhase = "released"),
            contract("o/alerts", "accepted", position = 2L, after = listOf("o/change-feed", "o/port-names"), epicPhase = "held"),
        )

        assertEquals("waits for port-names", standOf(contracts[1], contracts, emptyMap()).words)
        assertEquals(
            listOf(
                AfterChip("o/change-feed", "change-feed", met = true, broken = false),
                AfterChip("o/port-names", "port-names", met = false, broken = false),
            ),
            afterChipsOf(contracts[1], contracts),
        )
    }

    @Test
    fun aDraftsAfterChipsNameWhatItStartsAfterWithEachReason() {
        val contracts = listOf(contract("o/change-feed", "accepted", epicPhase = "released"))
        val draft = DesignDraftRow(
            id = "o/quiet-hours",
            title = "Quiet hours",
            repository = "example-repo",
            care = "",
            created = BASE,
            updated = BASE,
            after = listOf("o/change-feed", "o/port-names"),
            startsAfter = listOf(DesignStartAfterRow("o/change-feed", "it holds the feed's changes overnight"), DesignStartAfterRow("o/port-names")),
        )

        assertEquals(
            listOf(
                AfterChip("o/change-feed", "change-feed", met = true, broken = false, reason = "it holds the feed's changes overnight"),
                AfterChip("o/port-names", "port-names", met = false, broken = false, reason = ""),
            ),
            afterChipsOf(draft, contracts),
        )
        assertEquals(emptyList<AfterChip>(), afterChipsOf(draft.copy(after = emptyList(), startsAfter = emptyList()), contracts))
    }

    @Test
    fun theContractsNoteCountsByStateBeforeAcceptanceAndByEpicAfter() {
        assertEquals("4 proposed · 0 accepted", contractsNoteOf(List(4) { contract("o/c$it", position = it.toLong()) }, emptyMap()))
        val accepted = listOf(
            contract("o/a", "accepted", epicPhase = "released"),
            contract("o/b", "accepted", epicPhase = "accepted"),
        )
        assertEquals("2 accepted · 1 released · 1 building", contractsNoteOf(accepted, emptyMap()))
    }

    @Test
    fun aLongContractsLengthIsReadAgainstTheServersThresholds() {
        val length = get("o/a", length = ContractLengthRow(lines = 45L, warn = 41L, strong = 61L)).stage.length?.let(::lengthStatOf)

        assertEquals(LengthLevel.WARN, length?.level)
        assertEquals("45 lines · long", length?.value)
    }

    // ---------- the research ----------

    @Test
    fun aScoutsReturnIsReadAsItsFieldsWithTheRootCauseOfItsOwn() {
        val report = """{"status":"done","answer":"In `push/send.go`.","evidence":["push/send.go:41 — sends once","NOT FOUND retry (checked: `rg retry`)"],"not_inspected":"the tests","bug_reproduction":"go test ./push","root_cause":"the send has no retry"}"""

        val read = scoutReportOf(report)

        assertEquals(ScoutReport("done", "In `push/send.go`.", listOf("push/send.go:41 — sends once", "NOT FOUND retry (checked: `rg retry`)"), "the tests", "go test ./push", "the send has no retry"), read)
        assertEquals(NotFounds(answer = false, evidence = 1), notFoundsOf(read))
    }

    @Test
    fun aReportThatIsNotTheScoutsReturnReadsAsNone() {
        assertNull(scoutReportOf("plain words"))
        assertNull(scoutReportOf("""{"status":"maybe","answer":"x","evidence":[]}"""))
        assertNull(scoutReportOf("""["status"]"""))
    }

    @Test
    fun anEvidenceLineIsReadAsACitationANotFoundOrAsItIs() {
        assertEquals(EvidenceWords.Cited("push/send.go:41", "sends once"), evidenceWordsOf("push/send.go:41 — sends once"))
        assertEquals(EvidenceWords.Cited("a.go:3-9", "`x()` runs"), evidenceWordsOf("`a.go:3-9`: `x()` runs"))
        assertEquals(EvidenceWords.NotFound("retry", "rg retry"), evidenceWordsOf("NOT FOUND retry (checked: `rg retry`)"))
        assertEquals(EvidenceWords.Plain("the queue is a list"), evidenceWordsOf("the queue is a list"))
    }

    @Test
    fun aStepThatRunsAgainWhatFailedIsStartedAgain() {
        val steps = listOf(step("r1", "research", status = ""), step("r2", "research", status = "running"))

        assertTrue(startedAgain(steps[1], steps))
        assertFalse(startedAgain(steps[0], steps))
        assertEquals("1 failed · 1 running again", researchNoteOf(DesignStageRow(steps = steps)))
    }

    @Test
    fun codeInBackticksIsDrawnAsCodeWithItsBackticksDropped() {
        val text = codeSpans("read `push/send.go` first")

        assertEquals("read push/send.go first", text.text)
        assertEquals(listOf(5 until 17), text.spanStyles.map { it.start until it.end })
    }

    // ---------- the steelman ----------

    // Replaces the test of the report's JSON read as a return: round8-steelman-records serves the return typed on its step,
    // so the page no longer parses the report, and that parser is gone.
    @Test
    fun aFindingsRowsAreGroupedByTheirContractInTheOrderTheyAreGiven() {
        val rows = listOf(
            DesignRowRefRow("example-owner/lock-schedule", "R1"),
            DesignRowRefRow("example-owner/gate-alarm", "R3"),
            DesignRowRefRow("example-owner/lock-schedule", "R2"),
        )

        assertEquals(
            listOf(AffectsGroup("example-owner/lock-schedule", listOf("R1", "R2")), AffectsGroup("example-owner/gate-alarm", listOf("R3"))),
            affectsGroupsOf(rows),
        )
        assertEquals(emptyList<AffectsGroup>(), affectsGroupsOf(emptyList()))
    }

    @Test
    fun aPassIsUsedOnceAStepOfItCountedAndRunningAgainAfterOneCameBackBlocked() {
        val used = DesignStageRow(steps = listOf(step("d1", "discovery", verdict = "READY", counted = true), step("d2", "discovery", status = "running")))
        val again = DesignStageRow(steps = listOf(step("d1", "discovery", verdict = "BLOCKED"), step("d2", "discovery", status = "running")))

        assertTrue(passStandOf(used, Pass.DISCOVERY) is PassStand.Used)
        assertEquals(PassStand.Again.BLOCKED, (passStandOf(again, Pass.DISCOVERY) as PassStand.Running).again)
        assertEquals(PassStand.None, passStandOf(used, Pass.CLOSURE))
    }

    @Test
    fun theSteelmansNoteIsInAttentionWhileAFindingWaits() {
        val stage = DesignStageRow(steps = listOf(step("d", "discovery", verdict = "NEEDS_DECISION", counted = true)), ledger = listOf(item("D1"), item("D2")))

        assertEquals(SteelmanNote("discovery used · 2 findings wait on you", true), steelmanNoteOf(stage))
    }

    @Test
    fun theSteelmansEndSaysHowItEnded() {
        val finished = DesignStageRow(
            steps = listOf(step("d", "discovery", verdict = "READY", counted = true), step("c", "closure", verdict = "READY", counted = true)),
        )
        val stillOpen = finished.copy(
            steps = listOf(step("d", "discovery", verdict = "REVISE", counted = true), step("c", "closure", verdict = "STILL_OPEN", counted = true)),
            ledger = listOf(item("D3", "adopted", "conversation").copy(closureWord = "not_satisfied")),
        )
        assertEquals(SteelmanEnd("The steelman is finished. Both passes are used.", true), steelmanEndOf(finished))
        assertEquals(SteelmanEnd("Both passes are used. Closure left D3 still open.", false), steelmanEndOf(stillOpen))
    }

    // ---------- the log ----------

    @Test
    fun aLogLineIsASentenceWithItsIdsInBold() {
        val stage = DesignStageRow(
            questions = listOf(question(1L, "as guessed").copy(accepted = true)),
            ledger = listOf(item("D1", "adopted"), item("D2", "adopted"), item("D3", "adopted")),
        )
        val record = record(stage = stage)
        val answered = DesignLogRow(seq = 1L, maker = RecordMakerRow(kind = "owner"), what = "answered", ids = listOf("Q1"), words = "as guessed")
        val disposed = DesignLogRow(seq = 2L, maker = RecordMakerRow(kind = "conversation"), what = "disposed", ids = listOf("D1", "D2", "D3"), words = "only text")

        assertEquals(
            LogLineWords(WHO_YOU, listOf(Phrase.Words("Settled "), Phrase.Bold("Q1"), Phrase.Words(": as guessed."), Phrase.Words(" You accepted the recommendation.")), ""),
            logLineWordsOf(answered, record),
        )
        assertEquals(
            LogLineWords(
                WHO_DIRECTOR,
                listOf(Phrase.Words("Adopted "), Phrase.Bold("D1"), Phrase.Words(", "), Phrase.Bold("D2"), Phrase.Words(" and "), Phrase.Bold("D3"), Phrase.Words(" for you.")),
                "only text",
            ),
            logLineWordsOf(disposed, record),
        )
    }

    @Test
    fun aReproductionsLogLineDrawsItsCommandAsCode() {
        val line = DesignLogRow(seq = 1L, maker = RecordMakerRow(kind = "conversation"), what = "reproduce started", words = "go test ./push")

        assertEquals(listOf(Phrase.Words("Started a reproduction: "), Phrase.Code("go test ./push")), logLineWordsOf(line, record()).sentence)
    }

    @Test
    fun theLogFoldsToItsNewestFiveOnceTheDesignIsDone() {
        assertEquals(5, logShownOf(9, done = true))
        assertEquals(9, logShownOf(9, done = false))
    }

    // ---------- decided for you ----------

    @Test
    fun decidedForYouHasATableForEveryKindHandedToTheDirector() {
        assertEquals(
            listOf(
                "Questions it settled",
                "Findings it decided",
                "Added rows it kept or struck",
                "Contracts it accepted or set aside",
                "Approaches it chose",
            ),
            DECIDED_KINDS.map { it.name },
        )
    }

    @Test
    fun eachDecisionIsReadAgainstWhatItTouched() {
        val record = record(
            stage = DesignStageRow(questions = listOf(question(3L, "two days", contract = "o/office-alerts", text = "How far back?\nmore")), ledger = listOf(item("D2"))),
            approaches = listOf(approach(1L, "Table")),
        )

        assertEquals(
            DecidedRow("Q3", "How far back?", "office-alerts", "The next two days only", "it is enough", DecidedGo.Anchor("Q3")),
            decidedRowOf(DesignDecisionRow(kind = "answer", ref = "Q3", text = "The next two days only", reason = "it is enough"), record),
        )
        assertEquals(DecidedRow("D2", "Impact D2", "", "Adopted", "", DecidedGo.Anchor("D2")), decidedRowOf(DesignDecisionRow(kind = "disposition", ref = "D2", text = "adopted"), record))
        assertEquals(
            DecidedRow("", "office-alerts", "", "Accepted 22:13", "", DecidedGo.Contract("o/office-alerts")),
            decidedRowOf(DesignDecisionRow(kind = "accept", ref = "o/office-alerts", time = BASE), record),
        )
        assertEquals(DecidedRow("", "Table", "", "Chosen", "fits", DecidedGo.Anchor(ANCHOR_APPROACH)), decidedRowOf(DesignDecisionRow(kind = "choice", ref = "1", reason = "fits"), record))
    }

    // Round 8 F4 (round8-contract-fields R4): a kept or struck added row names the contract it was on, " · office-alerts",
    // and one recorded before the contract was names none.
    @Test
    fun aKeptOrStruckAddedRowNamesTheContractItWasOn() {
        val record = record()

        assertEquals(
            DecidedRow("A1", "an added row", "office-alerts", "Kept", "it is cheap", null),
            decidedRowOf(DesignDecisionRow(kind = "keep", ref = "A1", reason = "it is cheap", contract = "o/office-alerts"), record),
        )
        assertEquals(
            DecidedRow("A2", "an added row", "", "Struck", "", null),
            decidedRowOf(DesignDecisionRow(kind = "strike", ref = "A2"), record),
        )
    }

    @Test
    fun theBannerSaysWhatTheDirectorDidUnderTheDelegation() {
        val delegation = DesignDelegationRow(
            seq = 1L,
            decisions = listOf(DesignDecisionRow(kind = "answer"), DesignDecisionRow(kind = "keep"), DesignDecisionRow(kind = "accept")),
        )

        assertEquals(
            "Under it the Director settled one question, kept or struck one added row and accepted one contract.",
            delegatedDidOf(record(delegations = listOf(delegation))),
        )
        assertEquals("Nothing is decided under it yet.", delegatedDidOf(record(delegations = listOf(DesignDelegationRow(seq = 1L)))))
    }

    // ---------- a contract's questions ----------

    // Round 8 C6: an open question of the whole design is left on every contract, so it is drawn on each; once answered it
    // is the design's alone.
    @Test
    fun aContractCarriesItsOwnQuestionsAndTheDesignsOpenOnes() {
        val stage = DesignStageRow(questions = listOf(question(1L, contract = "o/a"), question(2L), question(3L, "done"), question(4L, contract = "o/b")))

        val carried = concerningQuestions(stage.questions, "o/a")

        assertEquals(listOf("Q1", "Q2"), carried.map { it.key })
    }
}
