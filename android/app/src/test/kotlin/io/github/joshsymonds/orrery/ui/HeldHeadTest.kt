package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractStageRow
import io.github.joshsymonds.orrery.api.ContractStateRow
import io.github.joshsymonds.orrery.api.DesignApproachRow
import io.github.joshsymonds.orrery.api.DesignChoiceRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDecisionRow
import io.github.joshsymonds.orrery.api.DesignDelegationRow
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import java.time.ZoneOffset
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The words of the phone sheet's head (round 8; audit 1 S1, S4, S5, H9, H12), as web/src/heldhead.ts reads them: a
 * contract's stand among its design's, a design's dots, a contract's and a design's pills, read at a fixed clock.
 */
class HeldHeadTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val DESIGN = "lighthouse/tide-alerts"
    }

    private fun contract(
        id: String,
        state: String = "proposed",
        position: Long = 1L,
        after: List<String> = emptyList(),
        phase: String = "",
    ) = DesignContractRow(
        id = id,
        title = "",
        repository = "lighthouse",
        state = state,
        position = position,
        after = after,
        epic = if (state == "accepted") id else "",
        epicPhase = phase,
    )

    private fun design(vararg contracts: DesignContractRow, ofOne: Boolean = false, id: String = DESIGN) = DesignRow(
        id = id,
        title = "Tide alerts",
        conversation = "conv-1",
        created = NOW - 3_600,
        ofOne = ofOne,
        state = "working",
        contracts = contracts.toList(),
    )

    private fun listed(id: String, state: String = "proposed", version: Long = 1L, changed: Long = NOW - 6 * 60) = ContractRow(
        id = id,
        repository = "lighthouse",
        title = "",
        care = "",
        state = state,
        version = version,
        openDecisions = 0L,
        conversation = "conv-1",
        created = 0L,
        changed = changed,
    )

    private fun get(contract: ContractRow, left: List<String> = emptyList(), acceptedBy: String = "") = ContractRecordRow(
        contract = contract,
        versions = emptyList(),
        states = if (acceptedBy.isEmpty()) {
            emptyList()
        } else {
            listOf(ContractStateRow("accepted", contract.version, "session", "", "", NOW, RecordMakerRow(kind = acceptedBy)))
        },
        stage = ContractStageRow(left = left.map { ContractLeftRow(kind = it) }),
    )

    private fun step(kind: String, status: String, created: Long, subject: String = "", verdict: String = "", counted: Boolean = false) =
        DesignStepRow(step = "$kind-$created", kind = kind, subject = subject, created = created, status = status, verdict = verdict, counted = counted)

    private fun record(design: DesignRow, stage: DesignStageRow? = DesignStageRow(), choice: Boolean = false, approaches: Int = 0, delegated: List<String>? = null) =
        DesignRecordRow(
            design = design,
            approaches = (1..approaches).map { DesignApproachRow(seq = it.toLong()) },
            choice = if (choice) DesignChoiceRow(approach = 1L) else null,
            delegations = delegated?.let { refs ->
                listOf(DesignDelegationRow(seq = 1L, decisions = refs.map { DesignDecisionRow(kind = "accept", ref = it) }))
            }.orEmpty(),
            stage = stage,
        )

    @Test
    fun theCombinedDeliveryStateWinsOverAReleasedMemberEverywhere() {
        val released = design(contract("lighthouse/phone", "accepted", phase = "released"))
        val expected = mapOf(
            "active" to HeldPill("active", WordTone.LIVE),
            "awaiting_owner" to HeldPill("awaiting your decision", WordTone.ATTENTION),
            "verifying" to HeldPill("verifying", WordTone.LIVE),
            "needs_work" to HeldPill("needs work", WordTone.ENGINE),
            "fulfilled" to HeldPill("fulfilled", WordTone.OK),
        )
        for ((state, pill) in expected) {
            val design = released.copy(state = state)
            assertEquals(listOf(pill), designPills(design, null, NOW, false))
            assertEquals(pill.text, designStateWords(design, null, NOW))
            assertEquals(state == "awaiting_owner", designAsks(design, null).isNotEmpty())
            assertEquals(state != "fulfilled", readsRecord(design))
            assertFalse(designNowSentence(design, null).contains("released"))
        }
    }

    @Test
    fun theStandInIsTheDesignOfOneWhoseContractHasItsIdAndARealDesignOfOneIsNot() {
        assertTrue(isStandIn(design(contract(DESIGN), ofOne = true)))
        assertFalse(isStandIn(design(contract("lighthouse/other"), ofOne = true)))
        assertFalse(isStandIn(design(contract(DESIGN))))
        assertEquals("tide-alerts", contractSlug(design().id))
    }

    @Test
    fun aContractStandsByItsStateItsEpicsPhaseAndItsGet() {
        val all = listOf(contract("lighthouse/a"))
        assertEquals("proposed", standOf(all[0], all).words)
        val get = get(listed("lighthouse/a"))
        assertEquals("proposed · nothing left", standOf(all[0], all, mapOf("lighthouse/a" to get)).words)
        val refused = get(listed("lighthouse/a"), left = listOf("refused"))
        assertEquals(StandKey.REFUSED, standOf(all[0], all, mapOf("lighthouse/a" to refused)).key)
        val open = get(listed("lighthouse/a"), left = listOf("decision", "addition"))
        assertEquals("1 decision · 1 added row", standOf(all[0], all, mapOf("lighthouse/a" to open)).blocker)
        assertEquals("building", standOf(contract("lighthouse/b", "accepted", phase = "built"), all).words)
        assertEquals("releasing", standOf(contract("lighthouse/b", "accepted", phase = "clean"), all).words)
        assertEquals("ended with gaps", standOf(contract("lighthouse/b", "accepted", phase = "ended_with_gaps"), all).words)
        assertEquals("set aside", standOf(contract("lighthouse/b", "set_aside"), all).words)
    }

    @Test
    fun aContractWaitsForItsPredecessorAndCannotStartAfterOneThatWillNotRelease() {
        val first = contract("lighthouse/first", "accepted", phase = "built")
        val second = contract("lighthouse/second", "accepted", position = 2L, after = listOf(first.id), phase = "held")
        assertEquals("waits for first", standOf(second, listOf(first, second)).words)

        val aside = contract("lighthouse/first", "set_aside")
        val blocked = standOf(second, listOf(aside, second))
        assertEquals(StandKey.BLOCKED, blocked.key)
        assertEquals("cannot start", blocked.words)
        assertEquals("starts after first, which is set aside", blocked.blocker)
    }

    // Round 8 (H9, design.js dotOf): one dot per contract in position order, each in its contract's tone.
    @Test
    fun aDesignsDotsAreItsContractsInPositionOrderEachInItsTone() {
        val dots = designDots(
            design(
                contract("lighthouse/c", "accepted", position = 3L, phase = "released"),
                contract("lighthouse/a", "proposed", position = 1L),
                contract("lighthouse/b", "accepted", position = 2L, phase = "built"),
                contract("lighthouse/d", "set_aside", position = 4L),
                contract("lighthouse/e", "accepted", position = 5L, phase = "held"),
                contract("lighthouse/f", "accepted", position = 6L, phase = "clean"),
            ),
        )

        assertEquals(
            listOf(DotTone.ATTENTION, DotTone.LIVE, DotTone.OK, DotTone.DRAFT, DotTone.QUIET, DotTone.ENGINE),
            dots,
        )
        assertEquals(emptyList<DotTone>(), designDots(design()))
    }

    // Round 8 (S5): a contract's head is its one pill, toned by where it stands.
    @Test
    fun aContractsPillSaysItsStandItsVersionAndItsAge() {
        val proposed = listed("lighthouse/a")
        assertEquals(listOf(HeldPill("proposed · v1 · 6m", WordTone.ATTENTION)), contractPills(proposed, null, null, NOW))
        assertEquals(
            listOf(HeldPill("proposed · nothing left · v1 · 6m", WordTone.ATTENTION)),
            contractPills(proposed, get(proposed), null, NOW),
        )
        assertEquals(
            listOf(HeldPill("being revised · v1 · 6m", WordTone.LIVE)),
            contractPills(proposed, get(proposed, left = listOf("revising")), null, NOW),
        )
        assertEquals(
            listOf(HeldPill("refused by the checks · not proposed", WordTone.BAD)),
            contractPills(proposed, get(proposed, left = listOf("refused")), null, NOW),
        )
        assertEquals(listOf(HeldPill("set aside · v1 · 6m", WordTone.QUIET)), contractPills(listed("lighthouse/a", "set_aside"), null, null, NOW))
    }

    @Test
    fun anAcceptedContractsPillSaysWhereItsEpicStandsAndWhenItWasAcceptedForYou() {
        val accepted = listed("lighthouse/a", "accepted", version = 2L)
        val building = contract("lighthouse/a", "accepted", phase = "built")
        val held = HeldContract(building, listOf(building))
        assertEquals(
            listOf(HeldPill("accepted · v2 · its Change is building", WordTone.OK)),
            contractPills(accepted, null, held, NOW),
        )
        assertEquals(listOf(HeldPill("accepted · v2", WordTone.OK)), contractPills(accepted, null, null, NOW))
        assertEquals(
            listOf(HeldPill("accepted for you · v2", WordTone.OK)),
            contractPills(accepted, get(accepted, acceptedBy = "conversation"), null, NOW),
        )
    }

    // Round 8 (S4, scenarios-contracts.js and scenarios-after.js): a design with contracts says where they stand.
    @Test
    fun aDesignsPillsWithContractsSayWhereTheyStand() {
        val four = (1..4).map { contract("lighthouse/c$it", position = it.toLong()) }.toTypedArray()
        assertEquals(listOf(HeldPill("4 contracts proposed", WordTone.ATTENTION)), designPills(design(*four), null, NOW, false))

        val released = design(
            contract("lighthouse/a", "accepted", position = 1L, phase = "released"),
            contract("lighthouse/b", "accepted", position = 2L, phase = "built"),
            contract("lighthouse/c", "accepted", position = 3L, phase = "built"),
            contract("lighthouse/d", "accepted", position = 4L, phase = "ended_with_gaps"),
        )
        assertEquals(
            listOf(
                HeldPill("1 of 4 released", WordTone.OK),
                HeldPill("2 building", WordTone.LIVE),
                HeldPill("d ended with gaps", WordTone.ATTENTION),
            ),
            designPills(released, null, NOW, false),
        )

        val all = design(
            contract("lighthouse/a", "accepted", position = 1L, phase = "released"),
            contract("lighthouse/b", "set_aside", position = 2L),
        )
        assertEquals(
            listOf(HeldPill("released · 1 of 2", WordTone.OK), HeldPill("b set aside", WordTone.QUIET)),
            designPills(all, null, NOW, false),
        )

        val waiting = design(contract("lighthouse/a"))
        assertEquals(
            listOf(HeldPill("1 contract proposed", WordTone.ATTENTION), HeldPill("its conversation ended", WordTone.QUIET)),
            designPills(waiting, null, NOW, conversationEnded = true),
        )
    }

    // Round 8 (S4, scenarios-delegated.js): the delegation's pills are the engine's.
    @Test
    fun aDelegatedDesignSaysSoUntilSomethingIsAcceptedForHim() {
        val proposed = design(contract("lighthouse/a"))
        assertEquals(
            listOf(HeldPill("decisions delegated", WordTone.ENGINE), HeldPill("1 contract proposed", WordTone.ATTENTION)),
            designPills(proposed, record(proposed, delegated = emptyList()), NOW, false),
        )
        val accepted = design(contract("lighthouse/a", "accepted", phase = "built"), contract("lighthouse/b", "accepted", position = 2L, phase = "built"))
        assertEquals(
            listOf(HeldPill("2 accepted for you", WordTone.ENGINE), HeldPill("2 building", WordTone.LIVE)),
            designPills(accepted, record(accepted, delegated = listOf("lighthouse/a", "lighthouse/b")), NOW, false),
        )
    }

    // Round 8 (S4, scenarios-appear.js and scenarios-edges.js): a design with no contracts yet says what its stage does.
    @Test
    fun aDesignWithNoContractsSaysWhatItsStageIsDoingAndWhatItAsks() {
        val bare = design()
        assertEquals(emptyList<HeldPill>(), designPills(bare, null, NOW, false))
        assertEquals(
            listOf(HeldPill("started 13:02", WordTone.LIVE)),
            designPills(design().copy(created = 1_699_966_920L), record(bare), NOW, false, ZoneOffset.UTC),
        )
        val researching = DesignStageRow(steps = listOf(step("research", "running", NOW - 9 * 60)))
        assertEquals(listOf(HeldPill("research · 9m", WordTone.LIVE)), designPills(bare, record(bare, researching), NOW, false))
        val again = DesignStageRow(
            steps = listOf(
                step("research", "", NOW - 600, subject = "q1"),
                step("research", "running", NOW - 60, subject = "q1"),
            ),
        )
        assertEquals(
            listOf(HeldPill("research · 10m", WordTone.LIVE), HeldPill("1 step failed · started again", WordTone.BAD)),
            designPills(bare, record(bare, again), NOW, false),
        )
        val questions = DesignStageRow(questions = listOf(DesignQuestionRow(design = DESIGN, id = 3L)))
        assertEquals(
            listOf(HeldPill("drafting", WordTone.LIVE), HeldPill("Q3 is open", WordTone.ATTENTION)),
            designPills(bare, record(bare, questions, choice = true), NOW, false),
        )
        assertEquals(
            listOf(HeldPill("2 approaches compared", WordTone.ATTENTION)),
            designPills(bare, record(bare, DesignStageRow(steps = listOf(step("research", "done", NOW - 600))), approaches = 2), NOW, false),
        )
    }

    // Round 8 (S4, scenarios-edges.js and scenarios-steelman.js): the steelman's passes by how each stands.
    @Test
    fun aDesignsSteelmanPassesSayHowTheyStand() {
        val bare = design()
        val running = DesignStageRow(steps = listOf(step("discovery", "running", NOW - 65)))
        assertEquals(listOf(HeldPill("steelman: discovery · 1:05", WordTone.LIVE)), designPills(bare, record(bare, running), NOW, false))
        val rerun = DesignStageRow(steps = listOf(step("discovery", "", NOW - 600), step("discovery", "running", NOW - 60)))
        assertEquals(
            listOf(HeldPill("steelman: the step failed", WordTone.BAD), HeldPill("running again", WordTone.LIVE)),
            designPills(bare, record(bare, rerun), NOW, false),
        )
        val needs = DesignStageRow(
            steps = listOf(step("discovery", "done", NOW - 600, verdict = "NEEDS_DECISION", counted = true)),
            ledger = listOf(DesignLedgerItemRow(id = "F1", disposition = "open")),
        )
        assertEquals(listOf(HeldPill("steelman: needs your decision", WordTone.ATTENTION)), designPills(bare, record(bare, needs), NOW, false))
        val ready = DesignStageRow(steps = listOf(step("closure", "done", NOW - 600, verdict = "READY", counted = true)))
        assertEquals(listOf(HeldPill("steelman: ready", WordTone.OK)), designPills(bare, record(bare, ready), NOW, false))
    }
}
