package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.DesignContractRow
import io.github.joshsymonds.orrery.api.DesignLogRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import org.junit.Assert.assertEquals
import org.junit.Test

// A design starting, its idea rewritten, its split into contracts and each pass returning or ending, as one-line design
// blocks in the conversation (round8-design-records R2; the web's DesignBlockWeb tests over recordLook). The designs,
// contracts and steps are invented, at fixed times.
class TranscriptDesignLifeTest {
    private companion object {
        const val DESIGN = "example-repo/tide-alerts"
        const val T = 1_700_000_000L
        val NAMES = listOf("change-feed", "office-alerts", "pilot-push", "alert-history")
    }

    private fun id(name: String) = "example-repo/$name"

    private fun contract(name: String, position: Long) =
        DesignContractRow(id(name), name, "example-repo", "proposed", position, emptyList(), "", "")

    private val first = DesignLogRow(seq = 2L, time = T + 60, what = "ordered", ids = listOf(id("change-feed")))
    private val second = DesignLogRow(seq = 3L, time = T + 60, what = "ordered", ids = listOf(id("office-alerts"), id("change-feed")))
    private val reordered = DesignLogRow(seq = 4L, time = T + 120, what = "ordered", ids = listOf(id("change-feed")))

    private fun held(steps: List<DesignStepRow> = emptyList()) = DesignRecordRow(
        design = DesignRow(DESIGN, "Tide alerts", "synthetic-session", T, false, "", NAMES.mapIndexed { index, name -> contract(name, index + 1L) }),
        log = listOf(DesignLogRow(seq = 1L, time = T, what = "created", ids = listOf(DESIGN)), first, second, reordered),
        stage = DesignStageRow(steps = steps),
    )

    private fun entryOf(line: DesignLogRow, words: String = line.words) = ConvoEntry.DesignRecord(DESIGN, line.what, line.ids, words, line.time)

    private fun record(what: String, ids: List<String>, words: String = "") = ConvoEntry.DesignRecord(DESIGN, what, ids, words, T)

    private fun parts(look: RecordLook) = listOf(look.tone, look.mark, look.label, look.text, look.more)

    @Test
    fun aDesignStartedFromTheConversationIsAStartedLineThatOpensTheDesign() {
        val look = designRecordLook(record("created", listOf(DESIGN), "Alert the office."), null)

        assertEquals(listOf(BlockTone.Engine, Glyph.DESIGN, "Design", "Started a design from this conversation.", ""), parts(look))
        assertEquals(RecordLink.Design(DESIGN), look.link)
        assertEquals("tide-alerts", look.ref)
    }

    @Test
    fun theIdeaWrittenLineIsQuietAsTheDirectorRewritingWhatWasAsked() {
        val look = designRecordLook(record("idea written", listOf(DESIGN), "Alert the office and the pilots."), null)

        assertEquals(
            listOf(BlockTone.Quiet, Glyph.DESIGN, "Design", "The Director rewrote what you asked for.", "Alert the office and the pilots."),
            parts(look),
        )
    }

    @Test
    fun theFirstOrderedLineOfAHeldRecordSplitsIntoTheContractsWithTheirShortNames() {
        val look = designRecordLook(entryOf(first), held())

        assertEquals(
            listOf(BlockTone.Engine, Glyph.DESIGN, "Design", "Split into 4 contracts.", NAMES.joinToString(" · ")),
            parts(look),
        )
        assertEquals(RecordLink.Design(DESIGN), look.link)
    }

    @Test
    fun aLaterOrderedLineReadsOrderedAfterWhatItStartsAfterAndTheFirstDoesWithNoRecordHeld() {
        val later = designRecordLook(entryOf(second), held())
        assertEquals(listOf(BlockTone.Engine, Glyph.DESIGN, "Design", "Ordered office-alerts after change-feed.", ""), parts(later))
        assertEquals(RecordLink.Contract(id("office-alerts")), later.link)

        assertEquals(
            listOf(BlockTone.Engine, Glyph.DESIGN, "Design", "Ordered change-feed.", ""),
            parts(designRecordLook(entryOf(first), null)),
        )
    }

    @Test
    fun orderingTheSameContractAgainAfterTheFirstReadsOrderedAndNotSplit() {
        assertEquals("Ordered change-feed.", designRecordLook(entryOf(reordered), held()).text)
    }

    @Test
    fun anUnorderedLineReadsThatItsContractNoLongerStartsAfterTheRemovedEdge() {
        val unordered = DesignLogRow(seq = 5L, time = T + 180, what = "unordered", ids = listOf(id("office-alerts"), id("change-feed")))
        val look = designRecordLook(entryOf(unordered), held())

        assertEquals(
            listOf(BlockTone.Engine, Glyph.DESIGN, "Design", "office-alerts no longer starts after change-feed.", ""),
            parts(look),
        )
        assertEquals(RecordLink.Contract(id("office-alerts")), look.link)
    }

    @Test
    fun aDiscoveryPassThatReturnedSaysItsVerdictInItsTone() {
        fun returned(verdict: String) = designRecordLook(
            record("discovery returned", listOf("s1")),
            held(listOf(DesignStepRow(step = "s1", kind = "discovery", subject = DESIGN, status = "done", verdict = verdict))),
        )

        assertEquals(listOf(BlockTone.Attention, Glyph.STEEL, "Steelman", "Discovery returned: needs your decision.", ""), parts(returned("NEEDS_DECISION")))
        assertEquals(listOf(BlockTone.Bad, Glyph.STEEL, "Steelman", "Discovery returned: blocked.", ""), parts(returned("BLOCKED")))
        assertEquals(listOf(BlockTone.Engine, Glyph.STEEL, "Steelman", "Discovery returned: ready.", ""), parts(returned("READY")))
    }

    @Test
    fun aClosurePassThatReturnedWithNoRecordHeldSaysNoVerdict() {
        assertEquals(
            listOf(BlockTone.Engine, Glyph.STEEL, "Steelman", "Closure returned.", ""),
            parts(designRecordLook(record("closure returned", listOf("s2")), null)),
        )
    }

    @Test
    fun aScoutOrAReproductionThatCameBackIsQuietAndAStepThatEndedSaysItsReasonInTheBadTone() {
        assertEquals(
            listOf(BlockTone.Quiet, Glyph.DESIGN, "Design", "The scout came back.", ""),
            parts(designRecordLook(record("research returned", listOf("r1")), null)),
        )
        assertEquals(
            listOf(BlockTone.Quiet, Glyph.DESIGN, "Design", "The reproduction came back.", ""),
            parts(designRecordLook(record("reproduce returned", listOf("r2")), null)),
        )
        assertEquals(
            listOf(BlockTone.Bad, Glyph.CROSS, "Design", "The scout ended without a return.", "the API refused the request"),
            parts(designRecordLook(record("research ended", listOf("r1"), "the API refused the request"), null)),
        )
        assertEquals(
            listOf(BlockTone.Bad, Glyph.CROSS, "Design", "The reproduction ended without a return.", ""),
            parts(designRecordLook(record("reproduce ended", listOf("r2")), null)),
        )
        assertEquals(
            listOf(BlockTone.Bad, Glyph.CROSS, "Steelman", "Discovery ended without a return.", ""),
            parts(designRecordLook(record("discovery ended", listOf("s1")), null)),
        )
        assertEquals(
            listOf(BlockTone.Bad, Glyph.CROSS, "Steelman", "Closure ended without a return.", ""),
            parts(designRecordLook(record("closure ended", listOf("s2")), null)),
        )
    }
}
