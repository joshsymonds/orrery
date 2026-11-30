package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ContractLeftRow
import io.github.joshsymonds.orrery.api.ContractLengthRow
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRefusalRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.ContractRowWriteRow
import io.github.joshsymonds.orrery.api.ContractStageRow
import io.github.joshsymonds.orrery.api.ContractStateRow
import io.github.joshsymonds.orrery.api.ContractVersionRow
import io.github.joshsymonds.orrery.api.ContractWorkingRow
import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignDelegationRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.EpicContractRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.ZoneOffset

// The contract's shared rules and words, as web/src/contracts.ts has them. Every time is a fixture read in UTC.
private val UTC = ZoneOffset.UTC

// 15:03 UTC on a fixed day, and minutes after it.
private const val T1503 = 1_700_060_580L
private fun at(minutes: Int): Long = T1503 + minutes * 60L

private fun body(steps: Int = 0) = EpicContractRow(
    title = "Synthetic title",
    approved = "",
    intent = "",
    failures = emptyList(),
    care = "limited",
    additions = emptyList(),
    premises = emptyList(),
    exclusions = emptyList(),
    approach = "",
    alternatives = emptyList(),
    releaseSteps = List(steps) { io.github.joshsymonds.orrery.api.EpicReleaseStepRow("step $it", "target", "none") },
    releaseThen = "",
    checks = "",
    base = "",
    accepted = 0L,
)

private fun version(number: Long, time: Long = T1503, readBy: List<String> = emptyList()) = ContractVersionRow(
    version = number,
    contract = body(),
    requirements = emptyList(),
    decisions = emptyList(),
    words = "",
    writer = "session",
    time = time,
    changedRows = emptyList(),
    changedSections = emptyList(),
    readBy = readBy,
)

private fun record(
    vararg versions: ContractVersionRow,
    state: String = "proposed",
    states: List<ContractStateRow> = emptyList(),
    stage: ContractStageRow = ContractStageRow(),
) = ContractRecordRow(
    contract = ContractRow(
        id = "tidepool/office-alerts",
        repository = "tidepool",
        title = "Synthetic title",
        care = "limited",
        state = state,
        version = versions.lastOrNull()?.version ?: 0L,
        openDecisions = 0L,
        conversation = "convo",
        created = T1503,
        changed = T1503,
    ),
    versions = versions.toList(),
    states = states,
    stage = stage,
)

private fun left(kind: String, ref: String) = ContractLeftRow(kind = kind, ref = ref, text = "the server's phrase")

private fun designContract(id: String, state: String = "proposed", after: List<String> = emptyList(), phase: String = "") =
    DesignContractRow(
        id = "tidepool/$id",
        title = id,
        repository = "tidepool",
        state = state,
        position = 1L,
        after = after.map { "tidepool/$it" },
        epic = if (phase.isEmpty()) "" else "tidepool/$id",
        epicPhase = phase,
    )

private fun design(vararg contracts: DesignContractRow) = DesignRow(
    id = "tidepool/alerts",
    title = "Alerts",
    conversation = "convo",
    created = T1503,
    ofOne = false,
    state = "",
    contracts = contracts.toList(),
)

class ContractModelTest {
    @Test
    fun leftGroupsTheServersItemsByKindAndKeepsTheirRefs() {
        val grouped = leftOf(
            listOf(
                left("question", "Q3"),
                left("decision", "D1"),
                left("addition", "A1"),
                left("refused", "R4"),
                left("revising", "tidepool/office-alerts"),
                left("not_shown", "S1"),
                left("not_shown", "S2"),
            ),
        )

        assertEquals(listOf("Q3", "D1"), grouped.decisions)
        assertEquals(listOf("A1"), grouped.additions)
        assertEquals(listOf("S1", "S2"), grouped.unshown)
        assertTrue(grouped.revising)
        assertEquals(listOf("R4"), grouped.refused)
    }

    @Test
    fun leftWordsAreComposedFromTheKindsAndRefsNotTheServersPhrases() {
        val grouped = leftOf(listOf(left("question", "Q3"), left("addition", "A1"), left("not_shown", "S1")))

        assertEquals(
            "3 left: 1 decision (Q3); 1 added row (A1); read “can’t be undone”. Each can be said in the conversation.",
            leftSentence(leftWords(grouped)),
        )
    }

    @Test
    fun leftWordsCountManyAndNameTheWorkingCopyAndTheRefusal() {
        val grouped = leftOf(
            listOf(left("decision", "D1"), left("decision", "D2"), left("revising", "id"), left("refused", "R4")),
        )

        assertEquals(listOf("2 decisions (D1, D2)", "the version being written", "the refused R4"), leftWords(grouped))
        assertEquals(emptyList<String>(), leftWords(leftOf(emptyList())))
    }

    @Test
    fun acceptOpensOnlyForTheNewestProposedVersionWithNothingLeftAndNothingSending() {
        val ready = record(version(1), version(2))

        assertTrue(acceptable(ready, drawn = 2, sending = false))
        assertFalse(acceptable(ready, drawn = 1, sending = false))
        assertFalse(acceptable(ready, drawn = 2, sending = true))
        assertFalse(acceptable(record(version(1), state = "accepted"), drawn = 1, sending = false))
        assertFalse(acceptable(record(), drawn = 0, sending = false))
    }

    @Test
    fun anythingTheServerLeavesKeepsAcceptClosed() {
        for (kind in listOf("question", "decision", "addition", "refused", "revising", "not_shown")) {
            val held = record(version(1), stage = ContractStageRow(left = listOf(left(kind, "X1"))))
            assertFalse("left of kind $kind", acceptable(held, drawn = 1, sending = false))
        }
    }

    @Test
    fun acceptSendsOnlyWhileTheReReadIsStillProposedAtTheVersionDrawn() {
        assertEquals(AcceptStep.Send, acceptStep(1, record(version(1))))
        val newer = record(version(1), version(2))
        assertEquals(AcceptStep.Redraw(newer), acceptStep(1, newer))
        val decided = record(version(1), state = "set_aside")
        assertEquals(AcceptStep.Redraw(decided), acceptStep(1, decided))
    }

    @Test
    fun recordWordsNameTheVersionWhenAndThePassThatReadIt() {
        val steps = listOf(DesignStepRow(step = "d1", kind = "discovery"), DesignStepRow(step = "c1", kind = "closure"))

        assertEquals(
            "v1 · proposed 15:03, after the steelman’s closure",
            recordWords(record(version(1, readBy = listOf("d1", "c1"))), steps, UTC),
        )
        assertEquals(
            "v1 · proposed 15:03, after the steelman’s discovery",
            recordWords(record(version(1, readBy = listOf("d1"))), steps, UTC),
        )
        assertEquals(
            "v1 · proposed 15:03, after a steelman pass",
            recordWords(record(version(1, readBy = listOf("unknown"))), steps, UTC),
        )
        assertEquals(
            "v2 · proposed 15:07 · no steelman pass read v2",
            recordWords(record(version(1), version(2, time = at(4))), steps, UTC),
        )
    }

    @Test
    fun recordWordsForADecidedReopenedOrRefusedContract() {
        val accepted = record(
            version(1),
            state = "accepted",
            states = listOf(ContractStateRow("accepted", 1, "owner", "", "", at(1))),
        )
        assertEquals("v1 · accepted 15:04", recordWords(accepted, emptyList(), UTC))

        val reopened = record(
            version(1),
            states = listOf(
                ContractStateRow("set_aside", 1, "owner", "", "not now", at(7)),
                ContractStateRow("proposed", 1, "owner", "", "", at(37)),
            ),
        )
        assertEquals("v1 · set aside 15:10 · reopened 15:40", recordWords(reopened, emptyList(), UTC))

        val refused = record(stage = ContractStageRow(refusals = listOf(ContractRefusalRow(version = 1, field = "R4", time = T1503))))
        assertEquals("not proposed · refused 15:03", recordWords(refused, emptyList(), UTC))
        assertEquals("not proposed yet", recordWords(record(), emptyList(), UTC))
    }

    @Test
    fun aReopenIsTheLastChangeFollowingASetAsideAfterTheNewestVersion() {
        val aside = ContractStateRow("set_aside", 1, "owner", "", "not now", at(7))
        val reopen = ContractStateRow("proposed", 1, "owner", "", "", at(37))

        assertEquals(Reopened(aside, reopen), reopenedOf(record(version(1), states = listOf(aside, reopen))))
        assertNull(reopenedOf(record(version(1), version(2, time = at(40)), states = listOf(aside, reopen))))
        assertNull(reopenedOf(record(version(1), states = listOf(aside))))
    }

    @Test
    fun aRowWriteWithNoMakerIsTheDirectorsNeverOrreryd() {
        val write = ContractRowWriteRow(row = "A1", action = "keep", words = "kept by the session", time = at(6))

        assertEquals(
            MadeBy(WHO_DIRECTOR, "Kept", "15:09", where = "", words = "kept by the session", via = ""),
            writeMark(write, "Kept", emptyList(), UTC),
        )
    }

    @Test
    fun aChangeYouMadeSaysWhereAndQuotesYou() {
        val serve = ContractStateRow("accepted", 1, "owner", "", "", at(1), maker = RecordMakerRow(kind = "owner_serve"))
        assertEquals(
            MadeBy(WHO_YOU, "Accepted", "15:04", where = "", words = "", via = "the app"),
            byMarkOf(serve, "Accepted", emptyList(), UTC),
        )

        val said = serve.copy(maker = RecordMakerRow(kind = "owner_conversation", quote = "Yes, accepted."))
        assertEquals(
            MadeBy(WHO_YOU, "Accepted", "15:04", where = "in the conversation", words = "Yes, accepted.", via = "the conversation"),
            byMarkOf(said, "Accepted", emptyList(), UTC),
        )

        val unmade = serve.copy(maker = null)
        assertEquals(WHO_YOU, byMarkOf(unmade, "Accepted", emptyList(), UTC).who)
        assertEquals(WHO_DIRECTOR, byMarkOf(unmade.copy(by = "session"), "Accepted", emptyList(), UTC).who)
    }

    @Test
    fun theDirectorsChangeSaysItWasForYouUnderYourWordsAndWhyWithTheirTime() {
        val delegations = listOf(DesignDelegationRow(seq = 1, message = "Decide the rest for me.", time = at(-65)))
        val change = ContractStateRow(
            "accepted",
            1,
            "session",
            "s",
            "",
            at(5),
            maker = RecordMakerRow(kind = "conversation", delegation = "Decide the rest for me.", reason = "Nothing was left."),
        )

        assertEquals(
            "for you, under your words of 13:58: “Decide the rest for me.” Nothing was left.",
            byMarkOf(change, "Accepted", delegations, UTC).words,
        )
        val unended = change.copy(maker = change.maker?.copy(delegation = "decide for me", reason = "It was ready."))
        assertEquals("for you, under your words: “decide for me”. It was ready.", byMarkOf(unended, "Accepted", delegations, UTC).words)
    }

    @Test
    fun aVersionsPassIsClosureOverDiscoveryOverAnyOtherStep() {
        val steps = listOf(DesignStepRow(step = "d1", kind = "discovery"), DesignStepRow(step = "c1", kind = "closure"))

        assertEquals(VersionPass.CLOSURE, passOf(listOf("d1", "c1"), steps))
        assertEquals(VersionPass.DISCOVERY, passOf(listOf("d1"), steps))
        assertEquals(VersionPass.A_PASS, passOf(listOf("x"), steps))
        assertEquals(VersionPass.NONE, passOf(emptyList(), steps))
        assertEquals("no pass read it", passWords(VersionPass.NONE))
        assertEquals("read by closure", passWords(VersionPass.CLOSURE))
    }

    // The band's chips read a contract's stand as the design page does (standOf): a proposed one by what its Get leaves.
    @Test
    fun aProposedChipStandsByItsGet() {
        val contract = designContract("office-alerts")
        fun stand(get: ContractRecordRow?) = standOf(contract, listOf(contract), get?.let { mapOf(contract.id to it) }.orEmpty())

        assertEquals("proposed" to WordTone.ATTENTION, stand(null).let { it.words to it.tone })
        assertEquals("proposed · nothing left" to WordTone.ATTENTION, stand(record(version(1))).let { it.words to it.tone })
        val held = record(version(1), stage = ContractStageRow(left = listOf(left("addition", "A1"))))
        assertEquals("proposed" to WordTone.ATTENTION, stand(held).let { it.words to it.tone })
        val revising = record(
            version(1),
            stage = ContractStageRow(working = ContractWorkingRow(version = 1, contract = body()), left = listOf(left("revising", ""))),
        )
        assertEquals("being revised" to WordTone.LIVE, stand(revising).let { it.words to it.tone })
        val refused = record(
            version(1),
            stage = ContractStageRow(refusals = listOf(ContractRefusalRow(version = 2, field = "R4")), left = listOf(left("refused", "R4"))),
        )
        assertEquals("refused by the checks" to WordTone.BAD, stand(refused).let { it.words to it.tone })
    }

    @Test
    fun anAcceptedChipStandsByItsEpicAndWhatItStartsAfter() {
        val feed = designContract("change-feed", state = "accepted", phase = "building")
        val history = designContract("alert-history", state = "accepted", after = listOf("change-feed"), phase = "held")
        fun stand(contract: DesignContractRow, vararg all: DesignContractRow) = standOf(contract, all.toList()).let { it.words to it.tone }

        assertEquals("building" to WordTone.LIVE, stand(feed, feed, history))
        assertEquals("waits for change-feed" to WordTone.QUIET, stand(history, feed, history))
        assertEquals("cannot start" to WordTone.ATTENTION, stand(history, feed.copy(state = "set_aside"), history))
        assertEquals("released" to WordTone.OK, stand(feed.copy(epicPhase = "released"), feed, history))
        assertEquals("set aside" to WordTone.QUIET, stand(feed.copy(state = "set_aside"), feed, history))
    }

    @Test
    fun afterChipsAreMetOnceTheirEpicShippedAndBrokenOnceItWillNot() {
        val shipped = designContract("change-feed", state = "accepted", phase = "released")
        val aside = designContract("pilot-push", state = "set_aside")
        val waiting = designContract("office-alerts", after = listOf("change-feed", "pilot-push", "elsewhere"))

        assertEquals(
            listOf(
                AfterChip("tidepool/change-feed", "change-feed", met = true, broken = false),
                AfterChip("tidepool/pilot-push", "pilot-push", met = false, broken = true),
                AfterChip("tidepool/elsewhere", "elsewhere", met = false, broken = false),
            ),
            afterChipsOf(waiting, design(shipped, aside, waiting).contracts),
        )
    }

    @Test
    fun setAsideSaysWhatFollowsForTheContractsThatStartAfterIt() {
        val lead = "Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again."
        val feed = designContract("change-feed")
        val history = designContract("alert-history", after = listOf("change-feed"))
        val office = designContract("office-alerts")

        assertEquals(
            "$lead alert-history starts after it, and cannot start while it is set aside.",
            asideSentence(feed.id, design(feed, history, office)),
        )
        assertEquals("$lead The other two contracts do not start after it.", asideSentence(office.id, design(feed, history, office)))
        assertEquals("$lead The other contract does not start after it.", asideSentence(office.id, design(feed, office)))
        assertEquals(lead, asideSentence(feed.id, null))
    }

    @Test
    fun theLengthMeterIsLongFromTheWarningAndVeryLongFromTheStrongCount() {
        val ok = lengthStatOf(ContractLengthRow(lines = 40, warn = 41, strong = 61))
        assertEquals("40 lines", ok.value)
        assertEquals(LengthLevel.OK, ok.level)
        assertEquals(LengthLevel.WARN, lengthStatOf(ContractLengthRow(lines = 41, warn = 41, strong = 61)).level)
        val crit = lengthStatOf(ContractLengthRow(lines = 61, warn = 41, strong = 61))
        assertEquals("61 lines · very long", crit.value)
        assertEquals(LengthLevel.CRIT, crit.level)
        assertEquals(75, crit.percent)
        assertEquals(
            "61 lines of rows and prose above the checks. Long from 41, very long from 61; never refused.",
            crit.title,
        )
    }

    @Test
    fun aRowIsNamedAcrossItsDesignByItsContract() {
        assertEquals("office-alerts R4", rowName("tidepool/office-alerts", "R4"))
        assertEquals("About office-alerts R4: text\n\ndraft", aboutMessage("office-alerts R4", "text", "draft"))
    }

    @Test
    fun aListedContractsBandWordsCountItsDecisionsAndItsCare() {
        assertEquals("nothing left to settle", listedLeftWords(0, "limited"))
        assertEquals("1 decision is yours", listedLeftWords(1, "serious"))
        assertEquals("2 decisions are yours; read “can’t be undone” before Accept", listedLeftWords(2, "severe"))
    }
}
