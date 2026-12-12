package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractStageRow
import io.github.joshsymonds.orrery.api.DesignApproachRow
import io.github.joshsymonds.orrery.api.DesignChoiceRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDecisionRow
import io.github.joshsymonds.orrery.api.DesignDelegationRow
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryChange
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryDecision
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryPlan
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryRecord
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.TimeZone

// 1_700_000_000 is 22:13:20 in UTC, the zone these tests run in, so a time at BASE reads 22:13.
private const val BASE = 1_700_000_000L

// NOW is a minute after BASE, so a step started at BASE has run for 1:00.
private const val NOW = BASE + 60L

private val STAGES = listOf("Research", "Questions", "Design", "Steelman", "Closure", "Proposed")

private fun design(contracts: List<DesignContractRow> = emptyList(), state: String = "") = DesignRow(
    id = "example-owner/example-design",
    title = "Example design",
    conversation = "example-conversation",
    created = BASE,
    ofOne = false,
    state = state,
    contracts = contracts,
)

private fun contract(
    id: String,
    position: Long,
    state: String = "proposed",
    after: List<String> = emptyList(),
    epic: String = "",
    epicPhase: String = "",
) = DesignContractRow(
    id = id,
    title = "Example $id",
    repository = "example-repo",
    state = state,
    position = position,
    after = after,
    epic = epic,
    epicPhase = epicPhase,
)

private fun step(
    id: String,
    kind: String,
    status: String = "done",
    subject: String = "Example subject",
    report: String = "",
    verdict: String = "",
    counted: Boolean = false,
) = DesignStepRow(
    step = id,
    kind = kind,
    subject = subject,
    created = BASE,
    status = status,
    report = report,
    verdict = verdict,
    counted = counted,
)

private fun question(id: Long, answer: String = "", text: String = "Which way?") = DesignQuestionRow(
    design = "example-owner/example-design",
    id = id,
    contract = "",
    text = text,
    options = listOf("use the table", "use a list"),
    recommendation = "use the table",
    asked = BASE,
    answer = answer,
    accepted = false,
    maker = if (answer.isEmpty()) null else RecordMakerRow(kind = "owner_serve"),
    answered = if (answer.isEmpty()) 0L else BASE,
)

private fun item(
    id: String,
    disposition: String,
    kind: String = "",
    reason: String = "",
    boundary: String = "",
    closureWord: String = "",
    closureNote: String = "",
    origin: String = "discovery",
) = DesignLedgerItemRow(
    id = id,
    contract = "example-owner/example-a",
    origin = origin,
    impact = "Impact $id",
    evidence = "Evidence $id",
    change = "Change $id",
    disposition = disposition,
    reason = reason,
    boundary = boundary,
    maker = if (kind.isEmpty()) null else RecordMakerRow(kind = kind),
    closureWord = closureWord,
    closureNote = closureNote,
)

private fun stage(
    steps: List<DesignStepRow> = emptyList(),
    questions: List<DesignQuestionRow> = emptyList(),
    ledger: List<DesignLedgerItemRow> = emptyList(),
    frozen: Boolean = false,
) = DesignStageRow(
    steps = steps,
    questions = questions,
    ledger = ledger,
    frozen = frozen,
)

private fun approach(
    seq: Long,
    name: String,
    shape: String,
    cost: String,
    recommended: Boolean = false,
    research: List<String> = emptyList(),
) = DesignApproachRow(
    seq = seq,
    name = name,
    shape = shape,
    cost = cost,
    research = research,
    recommended = recommended,
    reason = "it fits",
    time = BASE,
)

private fun record(
    design: DesignRow = design(),
    stage: DesignStageRow? = stage(),
    approaches: List<DesignApproachRow> = emptyList(),
    choice: DesignChoiceRow? = null,
    log: List<DesignLogRow> = emptyList(),
    delegations: List<DesignDelegationRow> = emptyList(),
) = DesignRecordRow(
    design = design,
    approaches = approaches,
    choice = choice,
    log = log,
    delegations = delegations,
    stage = stage,
)

private fun listed(id: String, version: Long, care: String) =
    ContractRow(id, "example-repo", "Example", care, "proposed", version, 0L, "example-conversation", BASE, BASE)

// A design's page as round 8 draws it on the phone (O.designBody; web/src/designpage.tsx), read through the semantics tree
// alone at a fixed clock.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class DesignPageTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val originalZone: TimeZone = TimeZone.getDefault()

    @Before
    fun useUtc() {
        TimeZone.setDefault(TimeZone.getTimeZone("UTC"))
    }

    @After
    fun restoreZone() {
        TimeZone.setDefault(originalZone)
    }

    // Re-specified for round 8 D26: the note in the strip's place says "the stage record is unavailable", the web's words.
    @Test
    fun aDesignWithNoStageDrawsOnlyTheStageNoteForItsStageParts() {
        val contracts = listOf(contract("example-owner/example-a", 1L, state = "accepted"))
        val delegation = DesignDelegationRow(
            seq = 1L,
            kinds = listOf("answer"),
            message = "Decide the rest for me",
            time = BASE,
            decisions = listOf(DesignDecisionRow(kind = "accept", ref = "example-owner/example-a", reason = "it fits", time = BASE)),
        )

        draw(record(design = design(contracts = contracts), stage = null, delegations = listOf(delegation)))

        composeRule.onNodeWithTag(DESIGN_STAGE_NOTE_TAG).assertTextEquals("the stage record is unavailable")
        STAGES.forEach { name -> assertNoNode(DESIGN_STAGE_TAG_PREFIX + name) }
        listOf("now", "steelman", "questions", "research").forEach { name -> assertNoNode(DESIGN_SECTION_TAG_PREFIX + name) }
        assertOneNode(DESIGN_SECTION_TAG_PREFIX + "decided")
        assertOneNode(DESIGN_SECTION_TAG_PREFIX + "contracts")
    }

    @Test
    fun aDesignWithNothingYetIsAtResearchAndEveryLaterStageIsNotReached() {
        draw(record(stage = stage()))

        assertStrip("now", "ahead", "ahead", "ahead", "ahead", "ahead")
        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Questions").assertTextEquals("Questions", "not reached")
        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Research").assertTextEquals("Research", "starting")
        composeRule.onNodeWithTag(DESIGN_STAGE_LINE_TAG).assertTextEquals("Research · starting")
    }

    @Test
    fun theCurrentStageIsInAttentionWhileTheDesignWaitsOnTheOwnerAndLiveOtherwise() {
        draw(record(stage = stage(questions = listOf(question(1L)))))

        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Questions").assert(SemanticsMatcher.expectValue(StageToneKey, WordTone.ATTENTION))
    }

    @Test
    fun aRunningScoutIsTheCurrentStageInLive() {
        draw(record(stage = stage(steps = listOf(step("r1", "research", status = "running")))))

        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Research")
            .assert(SemanticsMatcher.expectValue(StageToneKey, WordTone.LIVE))
            .assertTextEquals("Research", "1 scout out")
    }

    @Test
    fun aQuestionPutsTheDesignAtQuestionsAndSaysHowManyAreSettled() {
        val questions = listOf(question(1L, answer = "use the table"), question(2L))

        draw(record(stage = stage(questions = questions)))

        assertStrip("done", "now", "ahead", "ahead", "ahead", "ahead")
        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Questions").assertTextEquals("Questions", "1 of 2 settled · Q2 open")
    }

    // Re-specified for round 8 D5: a contract, not only an approach, puts the design at Design.
    @Test
    fun anApproachOrAContractPutsTheDesignAtDesign() {
        val approaches = listOf(approach(1L, "Use the table", shape = "A table", cost = "Cheap", recommended = true))

        draw(record(stage = stage(questions = listOf(question(1L, answer = "use the table"))), approaches = approaches))

        assertStrip("done", "done", "now", "ahead", "ahead", "ahead")
    }

    // Re-specified for round 8 D6: a used discovery with no findings says "ready · no findings".
    @Test
    fun aDiscoveryStepPutsTheDesignAtSteelmanWithWhatItFound() {
        val steps = listOf(step("example-discovery", "discovery", verdict = "READY", counted = true))

        draw(record(stage = stage(steps = steps)))

        assertStrip("done", "done", "done", "now", "ahead", "ahead")
        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Steelman").assertTextEquals("Steelman", "ready · no findings")
    }

    @Test
    fun aClosureStepPutsTheDesignAtClosureWithItsVerdict() {
        val steps = listOf(
            step("example-discovery", "discovery", verdict = "READY", counted = true),
            step("example-closure", "closure", verdict = "READY", counted = true),
        )

        draw(record(stage = stage(steps = steps)))

        assertStrip("done", "done", "done", "done", "now", "ahead")
        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Closure").assertTextEquals("Closure", "ready")
    }

    // Re-specified for round 8 D5: a set-aside contract also puts the design at Proposed.
    @Test
    fun aProposedOrSetAsideContractPutsTheDesignAtProposed() {
        val contracts = listOf(contract("example-owner/example-a", 1L, state = "set_aside"))

        draw(record(design = design(contracts = contracts), stage = stage()))

        assertStrip("done", "done", "done", "done", "done", "now")
        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Proposed").assertTextEquals("Proposed", "0 of 1 accepted · 1 set aside")
    }

    // Re-specified for round 8 D4: a done stage carries the check icon, not a "✓" character in its name.
    @Test
    fun aDesignWithEveryContractAcceptedHasEveryStageDone() {
        val contracts = listOf(
            contract("example-owner/example-a", 1L, state = "accepted"),
            contract("example-owner/example-b", 2L, state = "accepted"),
        )

        draw(record(design = design(contracts = contracts), stage = stage()))

        assertStrip("done", "done", "done", "done", "done", "done")
        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Proposed").assertTextEquals("Proposed", "2 of 2 accepted")
        assertNoNode(DESIGN_STAGE_LINE_TAG)
    }

    // Re-specified for round 8 D8: Now's sentence is composed from the record, not the server's state phrase.
    @Test
    fun nowsSentenceIsComposedFromTheRecord() {
        val questions = listOf(question(1L, answer = "use the table"), question(2L, text = "Which store?"))

        draw(record(design = design(state = "drafting: 1 of 2 accepted"), stage = stage(questions = questions)))

        composeRule.onAllNodesWithText("drafting: 1 of 2 accepted").assertCountEquals(0)
        composeRule.onNodeWithTag(DESIGN_NOW_TAG)
            .assertTextEquals("One question is settled, each in its own thread. One is open, each with its own box here and in the conversation.")
    }

    // Re-specified for round 8 D9: each need has its ids, its words and an act that carries itself out.
    @Test
    fun anOpenQuestionsNeedGoesToItsThread() {
        val questions = listOf(question(1L, answer = "use the table"), question(2L, text = "Which store?"))

        draw(record(stage = stage(questions = questions)), thread = { Text("thread ${it.key}", Modifier.testTag("thread:${it.key}")) })

        composeRule.onNodeWithTag(DESIGN_NEED_TAG_PREFIX + 0).assertTextEquals("Q2", "Which store?", "Go to it")
        assertNoNode(DESIGN_NEED_TAG_PREFIX + 1)
        composeRule.onNodeWithTag(DESIGN_NEED_TAG_PREFIX + 0).performClick()
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("thread:Q2").assertIsDisplayed()
    }

    @Test
    fun aProposedContractsNeedOpensTheContract() {
        val contracts = listOf(contract("example-owner/office-alerts", 1L))
        val gets = mapOf("example-owner/office-alerts" to get("example-owner/office-alerts", listOf(ContractLeftRow(kind = "addition", ref = "A1"))))
        var opened = ""

        draw(record(design = design(contracts = contracts), stage = stage()), onOpenContract = { opened = it }, card = DesignCardFacts(gets = gets))
        composeRule.onNodeWithTag(DESIGN_NEED_TAG_PREFIX + 0)
            .assertTextEquals("A1", "office-alerts: one added row. Keep it or strike it", "Decide")
            .performClick()

        assertEquals("example-owner/office-alerts", opened)
    }

    @Test
    fun eachSectionHeadHasItsCountInWordsAndQuestionsIsInAttentionWhileOneIsOpen() {
        val contracts = listOf(contract("example-owner/example-a", 1L), contract("example-owner/example-b", 2L))

        draw(record(design = design(contracts = contracts), stage = stage(questions = listOf(question(1L)))))

        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "contracts").assertTextEquals("CONTRACTS", "2 proposed · 0 accepted")
        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "questions")
            .assertTextEquals("QUESTIONS", "0 of 1 settled")
            .assert(SemanticsMatcher.expectValue(AttentionKey, true))
    }

    // Re-specified for round 8 D12: a row names the contract by its short name with its version, its title, what blocks
    // it, its care, what it starts after as chips and its state as a toned pill, where round 6 drew the full id and raw state.
    @Test
    fun theContractsAreDrawnInStartOrderAsRowsOfTheirOwn() {
        val contracts = listOf(
            contract("example-owner/change-feed", 2L, state = "proposed", after = listOf("example-owner/pilot-push")),
            contract("example-owner/pilot-push", 1L, state = "set_aside"),
        )
        val card = DesignCardFacts(listed = listOf(listed("example-owner/change-feed", 2L, "severe")))

        draw(record(design = design(contracts = contracts), stage = stage()), card = card)

        assertEquals(
            listOf(
                DESIGN_HEAD_TAG_PREFIX + "contracts",
                DESIGN_CONTRACT_TAG_PREFIX + "example-owner/pilot-push",
                DESIGN_CONTRACT_TAG_PREFIX + "example-owner/change-feed",
                DESIGN_ORDER_NOTE_TAG,
            ),
            childTagsOf(DESIGN_SECTION_TAG_PREFIX + "contracts"),
        )
        composeRule.onNodeWithTag(DESIGN_CONTRACT_TAG_PREFIX + "example-owner/change-feed")
            .assert(SemanticsMatcher.expectValue(StandKeyKey, StandKey.PROPOSED))
            .assertTextEquals(
                "change-feed v2",
                "Example example-owner/change-feed",
                "starts after pilot-push, which is set aside",
                "severe",
                "after",
                "pilot-push",
                "proposed",
            )
        composeRule.onNodeWithTag(DESIGN_CONTRACT_TAG_PREFIX + "example-owner/pilot-push")
            .assert(SemanticsMatcher.expectValue(StandKeyKey, StandKey.ASIDE))
            .assertTextEquals("pilot-push", "Example example-owner/pilot-push", "not yet rated", "starts first", "set aside")
        composeRule.onNodeWithTag(DESIGN_ORDER_NOTE_TAG)
            .assertTextEquals("The Director set this division and this order. To change either, say so in the conversation.")
    }

    @Test
    fun aDesignShowsTheQuestionAndOpensTheAgreementThatOwnsBothChanges() {
        FakeOrreryServer().use { server ->
            val delivery = "/orrery.v1.Delivery/Get"
            val agreement = "example-owner/agreement"
            val design = design(contracts = listOf(contract(agreement, 1L, state = "accepted")))
            val pending = DeliveryRecord.newBuilder().setVersion(2).setDesign(design.id).setContract(agreement)
                .setState("awaiting_owner").setPendingSeq(5)
                .addDecisions(DeliveryDecision.newBuilder().setAction("ask").setReason("Change the supported devices?"))
                .setPlan(DeliveryPlan.newBuilder().setRevision(3).addChanges(DeliveryChange.newBuilder().setId("phone"))
                    .addChanges(DeliveryChange.newBuilder().setId("service")))
            server.respond(delivery, DeliveryGetResponse.newBuilder().setRecord(pending).build())
            val client = OrreryClient(server.baseUrl)
            var opened = ""
            composeRule.setContent {
                MaterialTheme {
                    DesignPage(record(design, stage = stage()), NOW, {}, { opened = it }, client = client)
                }
            }
            composeRule.awaitUntil("the agreement's question") {
                composeRule.onAllNodesWithText("Change the supported devices?").fetchSemanticsNodes().isNotEmpty()
            }
            composeRule.onNodeWithTag("design-delivery").assertTextEquals("Review proposal · Plan 3 · 2 Changes").performScrollTo().performClick()
            assertEquals(agreement, opened)
            val request = DeliveryGetRequest.parseFrom(server.requests.single { it.rawPath == delivery }.body)
            assertEquals(design.id, request.design)
            assertEquals("", request.contract)
        }
    }

    @Test
    fun aContractWithAnEpicHeadsContractsAndTheirEpics() {
        val contracts = listOf(contract("example-owner/example-a", 1L, state = "accepted", epic = "example-owner/example-a", epicPhase = "accepted"))

        draw(record(design = design(contracts = contracts), stage = stage()))

        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "contracts").assertTextEquals("CONTRACTS AND THEIR CHANGES", "1 accepted · 1 building")
        composeRule.onNodeWithTag(DESIGN_CONTRACT_TAG_PREFIX + "example-owner/example-a").assertTextEquals(
            "example-a",
            "Example example-owner/example-a",
            "not yet rated",
            "starts first",
            "building",
        )
    }

    @Test
    fun tappingAContractOpensThatContract() {
        val contracts = listOf(
            contract("example-owner/example-c1", 1L, state = "accepted"),
            contract("example-owner/example-c2", 2L, state = "proposed"),
        )
        var opened = ""

        draw(record(design = design(contracts = contracts), stage = stage()), onOpenContract = { opened = it })
        composeRule.onNodeWithTag(DESIGN_CONTRACT_TAG_PREFIX + "example-owner/example-c2").performScrollTo().performClick()

        assertEquals("example-owner/example-c2", opened)
    }

    // Re-specified for round 8 D18/D19: a row reads a scout's return as its answer, never its JSON, and opens to its
    // fields, the root cause among them.
    @Test
    fun aResearchRowReadsItsAnswerAndOpensToItsFields() {
        val report = """{"status":"done","answer":"The queue is in `queue.go`.","evidence":["queue.go:12 — the list"],"not_inspected":"","root_cause":"no lock"}"""
        val steps = listOf(
            step("example-research", "research", subject = "Where is the queue?", report = report),
            step("example-reproduce", "reproduce", status = "running", subject = "go test ./queue"),
            step("example-discovery", "discovery", status = "running"),
        )

        draw(record(stage = stage(steps = steps)))

        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "example-research")
            .assertTextEquals("Where is the queue?", "The queue is in queue.go.", "22:13")
        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "example-reproduce").assertTextEquals("go test ./queue", "running", "1:00")
        assertNoNode(DESIGN_RESEARCH_TAG_PREFIX + "example-discovery")
        assertNoNode(DESIGN_REPORT_TAG_PREFIX + "example-research")
        composeRule.onAllNodes(hasText(report)).assertCountEquals(0)

        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "example-research").performScrollTo().performClick()

        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "example-research").assert(SemanticsMatcher.expectValue(RailLitKey, true))
        composeRule.onNodeWithText("ROOT CAUSE").assertExists()
        composeRule.onNodeWithText("no lock").assertExists()
        composeRule.onNodeWithText("queue.go:12").assertExists()
        composeRule.onNodeWithText("the list").assertExists()
        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "research").assertTextEquals("RESEARCH", "1 returned · 1 running")
    }

    @Test
    fun aNotFoundAnswerIsMarkedOnItsRow() {
        val report = """{"status":"done","answer":"NOT FOUND. No retry exists.","evidence":[],"not_inspected":""}"""

        draw(record(stage = stage(steps = listOf(step("r1", "research", report = report)))))

        composeRule.onNodeWithTag(DESIGN_RESEARCH_TAG_PREFIX + "r1").assertTextEquals("Example subject", "NOT FOUND. No retry exists.", "not found", "22:13")
    }

    // Re-specified for round 8 D21/D22: facts in the label face and no "Recommended because" line, research as chips by
    // their steps' subjects, and the choice as a ByMark with the owner's words.
    @Test
    fun theChosenApproachIsMarkedAndItsChoiceIsAByMark() {
        val approaches = listOf(
            approach(1L, "Use the table", shape = "A table", cost = "Cheap", recommended = true, research = listOf("r1")),
            approach(2L, "Use a list", shape = "A list", cost = "Dear"),
        )
        val choice = DesignChoiceRow(approach = 2L, words = "use the list", maker = RecordMakerRow(kind = "owner_serve"), time = BASE)

        draw(record(stage = stage(steps = listOf(step("r1", "research", subject = "Where is the table?"))), approaches = approaches, choice = choice))

        composeRule.onNodeWithTag(DESIGN_APPROACH_TAG_PREFIX + "1")
            .assertTextEquals("Use the table", "recommended", "SHAPE", "A table", "COSTS", "Cheap", "FROM RESEARCH", "Where is the table?")
        composeRule.onNodeWithTag(DESIGN_APPROACH_TAG_PREFIX + "2").assertTextEquals("Use a list", "chosen", "SHAPE", "A list", "COSTS", "Dear")
        composeRule.onNodeWithTag(DESIGN_CHOSEN_TAG)
            .assert(SemanticsMatcher.expectValue(MakerKey, "you"))
            .assertTextEquals("Chosen by you · 22:13", "“use the list”")
    }

    @Test
    fun theApproachesPutToTheOwnerSayTheDirectorGoesOnWithTheRecommendedOne() {
        draw(record(stage = stage(), approaches = listOf(approach(1L, "Use the table", shape = "A table", cost = "Cheap", recommended = true))))

        composeRule.onNodeWithTag(DESIGN_CHOSEN_TAG)
            .assertTextEquals("Put to you in the conversation 22:13. The Director goes on with the recommended one unless you say otherwise.")
    }

    @Test
    fun theDirectorsChoiceSaysItsReason() {
        val choice = DesignChoiceRow(approach = 1L, words = "", maker = RecordMakerRow(kind = "conversation", reason = "the table is enough"), time = BASE)

        draw(record(stage = stage(), approaches = listOf(approach(1L, "Use the table", shape = "A table", cost = "Cheap")), choice = choice))

        composeRule.onNodeWithTag(DESIGN_CHOSEN_TAG)
            .assert(SemanticsMatcher.expectValue(MakerKey, "director"))
            .assertTextEquals("Chosen by the Director · 22:13", "the table is enough")
    }

    @Test
    fun theQuestionsAreDrawnThroughTheThreadWithTheOpenOnesFirst() {
        val questions = listOf(question(1L, answer = "use the table"), question(2L), question(3L))

        draw(
            record(stage = stage(questions = questions)),
            thread = { question -> Text("thread ${question.key}", modifier = Modifier.testTag("thread:${question.key}")) },
        )

        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "questions").assertTextEquals("QUESTIONS", "1 of 3 settled")
        assertEquals(listOf("thread:Q2", "thread:Q3", "thread:Q1"), threadTags())
    }

    // Re-specified for round 8 D23: each line is a sentence with its ids in bold under its time and WhoTag, his words
    // quoted under it, where round 6 wrote "‹what› · ‹ids›".
    @Test
    fun theLogIsNewestFirstWithSentencesAndTheirMakers() {
        val log = listOf(
            DesignLogRow(seq = 1L, time = BASE, maker = RecordMakerRow(kind = "owner"), session = "s", what = "delegated", words = "Decide for me"),
            DesignLogRow(seq = 2L, time = BASE, maker = RecordMakerRow(kind = "conversation"), what = "asked", ids = listOf("Q1"), words = "Which way?"),
            DesignLogRow(seq = 3L, time = BASE, maker = null, what = "proposed", ids = listOf("example-owner/example-a")),
        )

        draw(record(stage = stage(), log = log))

        assertEquals(
            listOf(DESIGN_HEAD_TAG_PREFIX + "log", "design-log:3", "design-log:2", "design-log:1"),
            childTagsOf(DESIGN_SECTION_TAG_PREFIX + "log"),
        )
        composeRule.onNodeWithTag(DESIGN_LOG_TAG_PREFIX + "3")
            .assert(SemanticsMatcher.expectValue(MakerKey, "orreryd"))
            .assertTextEquals("22:13", "orreryd", "Proposed example-a.")
        composeRule.onNodeWithTag(DESIGN_LOG_TAG_PREFIX + "2")
            .assert(SemanticsMatcher.expectValue(MakerKey, "director"))
            .assertTextEquals("22:13", "the Director", "Asked Q1: Which way?")
        composeRule.onNodeWithTag(DESIGN_LOG_TAG_PREFIX + "1")
            .assert(SemanticsMatcher.expectValue(MakerKey, "you"))
            .assertTextEquals("22:13", "you", "Delegated this design’s decisions to the Director.", "“Decide for me”")
    }

    @Test
    fun aDoneDesignsLogFoldsToItsNewestFive() {
        val contracts = listOf(contract("example-owner/example-a", 1L, state = "accepted"))
        val log = (1L..7L).map { DesignLogRow(seq = it, time = BASE, maker = null, what = "proposed", ids = listOf("example-owner/example-a")) }

        draw(record(design = design(contracts = contracts), stage = stage(), log = log))

        assertNoNode(DESIGN_LOG_TAG_PREFIX + "2")
        composeRule.onNodeWithTag(DESIGN_LOG_FOLD_TAG).assertTextEquals("2 earlier").performScrollTo().performClick()
        assertOneNode(DESIGN_LOG_TAG_PREFIX + "1")
    }

    // Re-specified for round 8 D3 and F1–F3: the delegation is the page's banner, and Decided for you is one table per kind
    // in the engine's hue, each row the decision's id, what it touched and what it chose with why, where round 6 drew the
    // delegation's raw kinds and each decision's kind and ref inside the section.
    @Test
    fun theDelegationLeadsThePageAndEachDecisionIsInItsKindsTable() {
        val delegation = DesignDelegationRow(
            seq = 1L,
            kinds = listOf("answer", "disposition"),
            message = "Decide the rest for me",
            session = "example-session",
            time = BASE,
            decisions = listOf(
                DesignDecisionRow(kind = "answer", ref = "Q2", text = "use the table", reason = "it is the recommendation", time = BASE),
            ),
        )

        draw(record(stage = stage(questions = listOf(question(2L, answer = "use the table", text = "Which store?"))), delegations = listOf(delegation)))

        assertEquals(DESIGN_DELEGATED_TAG, childTagsOf(DESIGN_PAGE_TAG).first())
        composeRule.onNodeWithTag(DESIGN_DELEGATION_TAG_PREFIX + "1")
            .assert(SemanticsMatcher.expectValue(MakerKey, "you"))
            .assertTextEquals("Delegated by you · 22:13", "“Decide the rest for me”")
        composeRule.onNodeWithTag(DESIGN_DELEGATED_DID_TAG).assertTextEquals("Under it the Director settled one question.")
        composeRule.onNodeWithTag(DESIGN_HEAD_TAG_PREFIX + "decided").assertTextEquals("DECIDED FOR YOU", "1")
        composeRule.onNodeWithTag(DESIGN_DECISION_TAG_PREFIX + "1:0")
            .assert(SemanticsMatcher.expectValue(MakerKey, "director"))
            .assertTextEquals("Q2", "Which store?", "use the table it is the recommendation")
        composeRule.onNodeWithText("QUESTIONS IT SETTLED", substring = true).assertExists()
    }

    @Test
    fun theDoorNamesTheConversationAndWhenItEndedAndGoesToIt() {
        var opened = 0

        draw(record(stage = stage()), door = DesignDoor("example conversation", endedAt = NOW - 2 * 86_400L) { opened++ })
        composeRule.onNodeWithTag(DESIGN_DOOR_TAG).assertTextEquals("Worked in example conversation · ended 2d ago").performClick()

        assertEquals(1, opened)
    }

    @Test
    fun aDesignWhoseConversationEndedOffersToContinueItInANewOne() {
        var runs = 0

        draw(
            record(stage = stage()),
            door = DesignDoor("example conversation", endedAt = 0L) {},
            continuation = DesignContinuation(ThreadSend.Idle) { runs++ },
        )

        composeRule.onNodeWithTag(DESIGN_NOW_TAG).assertTextEquals("No scout is out yet. The conversation that worked this design has ended.")
        composeRule.onNodeWithText("You can still accept a contract or set it aside. Nothing can be answered or revised until a conversation works the design again.")
            .assertExists()
        composeRule.onNodeWithTag(DESIGN_CONTINUE_TAG).assertTextEquals("Continue in a new conversation").performClick()
        composeRule.onNodeWithTag(DESIGN_CONTINUE_BAR_TAG).performClick()
        assertEquals(2, runs)
    }

    @Test
    fun aLiveConversationOffersNoContinue() {
        draw(record(stage = stage()), door = DesignDoor("example conversation", endedAt = null) {}, continuation = DesignContinuation(ThreadSend.Idle) {})

        assertNoNode(DESIGN_CONTINUE_TAG)
        assertNoNode(DESIGN_CONTINUE_BAR_TAG)
    }

    @Test
    fun aRevealBringsItsThreadIntoView() {
        val questions = (1L..12L).map { question(it) }
        var revealed = 0

        draw(
            record(stage = stage(questions = questions)),
            thread = { Text("thread ${it.key}\n\n\n\n\n\n", Modifier.testTag("thread:${it.key}")) },
            reveal = "Q12",
            onRevealed = { revealed++ },
        )
        composeRule.waitForIdle()

        composeRule.onNodeWithTag("thread:Q12").assertIsDisplayed()
        composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + "Research").assertIsNotDisplayed()
        assertEquals(1, revealed)
    }

    // Re-specified for round 8: the web draws no Steelman section for a stage with no steelman step, finding or skip.
    @Test
    fun aPartWithNothingInTheRecordIsNotDrawn() {
        draw(record(stage = stage()))

        listOf("decided", "contracts", "steelman", "approach", "questions", "research", "log").forEach { name ->
            assertNoNode(DESIGN_SECTION_TAG_PREFIX + name)
        }
        assertNoNode(DESIGN_LEDGER_TAG)
        assertNoNode(DESIGN_DELEGATED_TAG)
        assertOneNode(DESIGN_SECTION_TAG_PREFIX + "now")
    }

    private fun get(id: String, left: List<ContractLeftRow>) = ContractRecordRow(
        contract = listed(id, 1L, "serious"),
        versions = emptyList(),
        states = emptyList(),
        stage = ContractStageRow(left = left),
    )

    private fun draw(
        record: DesignRecordRow,
        now: Long = NOW,
        thread: @Composable (DesignQuestionRow) -> Unit = {},
        onOpenContract: (String) -> Unit = {},
        card: DesignCardFacts = DesignCardFacts(),
        door: DesignDoor? = null,
        continuation: DesignContinuation? = null,
        reveal: String? = null,
        onRevealed: () -> Unit = {},
    ) {
        composeRule.setContent {
            MaterialTheme {
                DesignPage(
                    record = record,
                    now = now,
                    thread = thread,
                    onOpenContract = onOpenContract,
                    card = card,
                    door = door,
                    continuation = continuation,
                    reveal = reveal,
                    onRevealed = onRevealed,
                )
            }
        }
    }

    // assertStrip checks the six stages' states, in strip order: done, now or ahead.
    private fun assertStrip(vararg states: String) {
        STAGES.zip(states.toList()).forEach { (name, state) ->
            composeRule.onNodeWithTag(DESIGN_STAGE_TAG_PREFIX + name)
                .assert(SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, state))
        }
    }

    // assertNoNode checks that no node carries tag, and assertOneNode that exactly one does.
    private fun assertNoNode(tag: String) = composeRule.onAllNodesWithTag(tag).assertCountEquals(0)

    private fun assertOneNode(tag: String) = composeRule.onAllNodesWithTag(tag).assertCountEquals(1)

    // childTagsOf is the test tags of the nodes under the node tagged tag that carry one, nearest first, in drawn order.
    private fun childTagsOf(tag: String): List<String> =
        tagsUnder(composeRule.onNodeWithTag(tag, useUnmergedTree = true).fetchSemanticsNode())

    private fun tagsUnder(node: androidx.compose.ui.semantics.SemanticsNode): List<String> =
        node.children.flatMap { child -> child.config.getOrNull(SemanticsProperties.TestTag)?.let { listOf(it) } ?: tagsUnder(child) }

    // threadTags is the tags of the question threads the page drew under Questions, in drawn order.
    private fun threadTags(): List<String> =
        tagsDeep(composeRule.onNodeWithTag(DESIGN_SECTION_TAG_PREFIX + "questions", useUnmergedTree = true).fetchSemanticsNode())
            .filter { it.startsWith("thread:") }

    private fun tagsDeep(node: androidx.compose.ui.semantics.SemanticsNode): List<String> =
        node.children.flatMap { child -> listOfNotNull(child.config.getOrNull(SemanticsProperties.TestTag)) + tagsDeep(child) }
}
