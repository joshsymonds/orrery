package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.ConversationItem
import io.github.joshsymonds.orrery.api.DesignApproachRow
import io.github.joshsymonds.orrery.api.DesignLedgerItemRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.DesignStageRow
import io.github.joshsymonds.orrery.api.DesignStepRow
import io.github.joshsymonds.orrery.api.RecordMakerRow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import java.time.ZoneId

// A design's records, a refused write and a design's or a contract's tool call in the transcript, read as round 8 reads
// them (section 4; the web's recordLook, refusedDesignOf and designToolLine). The designs, steps and words are invented.
class TranscriptDesignWordsTest {
    private companion object {
        const val DESIGN = "example-repo/tide-alerts"
        const val CONTRACT = "example-repo/office-alerts"
        const val T = 1_700_000_000L
        val UTC: ZoneId = ZoneId.of("UTC")
    }

    private fun record(what: String, ids: List<String> = emptyList(), words: String = "") =
        ConvoEntry.DesignRecord(DESIGN, what, ids, words, T)

    private fun designOf(
        questions: List<DesignQuestionRow> = emptyList(),
        steps: List<DesignStepRow> = emptyList(),
        ledger: List<DesignLedgerItemRow> = emptyList(),
        approaches: List<DesignApproachRow> = emptyList(),
    ) = DesignRecordRow(
        design = DesignRow(DESIGN, "Tide alerts", "synthetic-session", T, false, "researching", emptyList()),
        approaches = approaches,
        stage = DesignStageRow(steps = steps, questions = questions, ledger = ledger),
    )

    private fun designItem(what: String, ids: List<String>, text: String = what) = ConversationItem(
        kind = "design",
        time = T,
        text = text,
        tool = "",
        input = "",
        id = "",
        error = false,
        design = DESIGN,
        designWhat = what,
        designIds = ids,
    )

    private fun fold(vararg items: ConversationItem) = foldConversation(items.toList(), now = T, zone = UTC)

    @Test
    fun aDesignItemThatIsNotAnAskingIsItsRecordWithTheWordsAfterItsFirstLine() {
        val entries = fold(designItem("proposed", listOf(CONTRACT), text = "proposed\nOffice first, then the pilots."))

        assertEquals(listOf(record("proposed", listOf(CONTRACT), "Office first, then the pilots.")), entries)
    }

    @Test
    fun anAnswerTheOwnerAcceptedReadsAsHisWithTheQuestionAsItsLink() {
        val held = designOf(
            questions = listOf(DesignQuestionRow(design = DESIGN, id = 3, answer = "Two days", accepted = true, answered = T)),
        )

        val look = designRecordLook(record("answered", listOf("Q3"), "Two days"), held)

        assertEquals(BlockTone.You, look.tone)
        assertEquals(Glyph.PERSON, look.mark)
        assertEquals("Answered", look.label)
        assertEquals("Q3 settled: Two days.", look.text)
        assertEquals("you accepted the recommendation", look.more)
        assertEquals("Q3", look.ref)
        assertEquals(RecordLink.Design(DESIGN, "Q3"), look.link)
    }

    @Test
    fun anAnswerTheDirectorGaveReadsAsTheEnginesWithHisReason() {
        val held = designOf(
            questions = listOf(
                DesignQuestionRow(
                    design = DESIGN,
                    id = 1,
                    answer = "Keep it",
                    maker = RecordMakerRow(kind = "conversation", reason = "the owner keeps pins"),
                    answered = T,
                ),
            ),
        )

        val look = designRecordLook(record("answered", listOf("Q1"), "Keep it"), held)

        assertEquals(BlockTone.Engine, look.tone)
        assertEquals(Glyph.AGENT, look.mark)
        assertEquals("the Director settled it: the owner keeps pins", look.more)
    }

    @Test
    fun anAnswerWithNoRecordHeldReadsAsTheOwnersAndSaysNothingMore() {
        val look = designRecordLook(record("answered", listOf("Q2"), "Yes."), null)

        assertEquals(BlockTone.You, look.tone)
        assertEquals("Q2 settled: Yes.", look.text)
        assertEquals("", look.more)
    }

    @Test
    fun aContractRecordLinksTheContractByItsSlug() {
        val proposed = designRecordLook(record("proposed", listOf(CONTRACT)), null)
        val accepted = designRecordLook(record("accepted", listOf(CONTRACT), "ship it"), null)
        val setAside = designRecordLook(record("set aside", listOf(CONTRACT)), null)
        val revised = designRecordLook(record("revised to version 3", listOf(CONTRACT)), null)

        assertEquals(BlockTone.Attention, proposed.tone)
        assertEquals("Proposed office-alerts.", proposed.text)
        assertEquals("office-alerts", proposed.ref)
        assertEquals(RecordLink.Contract(CONTRACT), proposed.link)
        assertEquals(BlockTone.Ok, accepted.tone)
        assertEquals("“ship it”", accepted.more)
        assertEquals(BlockTone.Quiet, setAside.tone)
        assertEquals(Glyph.ARCHIVE, setAside.mark)
        assertEquals("Recorded", revised.label)
        assertEquals("office-alerts is now v3.", revised.text)
    }

    @Test
    fun aStageRecordReadsItsKindFromTheRecordAndLinksTheDesignByItsShortName() {
        val held = designOf(
            steps = listOf(DesignStepRow(step = "step-9", kind = "closure")),
            ledger = listOf(DesignLedgerItemRow(id = "F2", disposition = "adopted")),
            approaches = listOf(DesignApproachRow(seq = 2, name = "Office first")),
        )

        val steelman = designRecordLook(record("steelman started", listOf("step-9")), held)
        val disposed = designRecordLook(record("disposed", listOf("F2"), "it holds"), held)
        val chosen = designRecordLook(record("approach chosen", listOf("2"), "go"), held)
        val scout = designRecordLook(record("research started", listOf("step-1"), "How is a table published?"), held)

        assertEquals("Steelman", steelman.label)
        assertEquals(Glyph.STEEL, steelman.mark)
        assertEquals("Closure started.", steelman.text)
        assertEquals("tide-alerts", steelman.ref)
        assertEquals(RecordLink.Design(DESIGN), steelman.link)
        assertEquals("F2 adopted.", disposed.text)
        assertEquals("The approach is yours: Office first.", chosen.text)
        assertEquals("“go”", chosen.more)
        assertEquals("A scout is out.", scout.text)
        assertEquals("How is a table published?", scout.more)
    }

    @Test
    fun aRecordOfAWhatNotKnownReadsItsWhatAndIdsWithItsWords() {
        val look = designRecordLook(record("split", listOf("a", "b"), "two halves"), null)

        assertEquals("Design", look.label)
        assertEquals("split · a · b", look.text)
        assertEquals("two halves", look.more)
    }

    @Test
    fun aCallRefusedBecauseAnotherConversationWorksTheDesignIsFollowedByTheLineThatSaysSo() {
        val refusal = "design_answer: session abc is not the working conversation def of design $DESIGN."
        val entries = fold(
            ConversationItem("tool", T, "", "mcp__orrery__design_answer", "{}", "call-1", false),
            ConversationItem("result", T, refusal, "", "", "call-1", true),
        )

        assertEquals(ConvoEntry.DesignRefused(DESIGN, "call-1", T), entries.last())
        assertEquals(2, entries.size)
        val look = refusedLook(DESIGN)
        assertEquals(BlockTone.Bad, look.tone)
        assertEquals("This conversation cannot change tide-alerts: another conversation works it.", look.text)
        assertEquals(RecordLink.Design(DESIGN), look.link)
    }

    @Test
    fun aRefusedCallNeverJoinsARunOfCalls() {
        val refusal = "not the working conversation def of design $DESIGN"
        val entries = fold(
            ConversationItem("tool", T, "", "Read", "{}", "a", false),
            ConversationItem("tool", T, "", "Read", "{}", "b", false),
            ConversationItem("tool", T, "", "mcp__orrery__design_answer", "{}", "c", false),
            ConversationItem("result", T, refusal, "", "", "c", true),
            ConversationItem("tool", T, "", "Read", "{}", "d", false),
        )

        assertEquals(
            listOf("tool:a", "tool:b", "tool:c", "design-refused:c", "tool:d"),
            entryKeys(entries),
        )
    }

    @Test
    fun aFailedResultThatSaysNothingOfAnotherConversationIsNoRefusal() {
        assertEquals("", refusedDesignOf("design_answer: no such question", error = true))
        assertEquals("", refusedDesignOf("not the working conversation def of design $DESIGN", error = false))
    }

    @Test
    fun aDesignsCallIsItsShortNameAndTheInputsAReaderNeeds() {
        assertEquals(
            CompactTool("design_answer", "Q3 · Two days then."),
            compactToolOf("mcp__orrery__design_answer", """{"design":"$DESIGN","question":3,"answer":"Two days then."}"""),
        )
        assertEquals(
            CompactTool("design_research", "How is a table published?"),
            compactToolOf("mcp__orrery__design_research", """{"design":"$DESIGN","question":"How is a table published?","repository":"r"}"""),
        )
        assertEquals(
            CompactTool("design_steelman", "discovery"),
            compactToolOf("mcp__orrery__design_steelman", """{"design":"$DESIGN"}"""),
        )
        assertEquals(
            CompactTool("design_steelman", "closure skipped"),
            compactToolOf("mcp__orrery__design_steelman", """{"design":"$DESIGN","skipClosure":true}"""),
        )
        assertEquals(
            CompactTool("design_guide", "tide-alerts"),
            compactToolOf("mcp__orrery__design_guide", """{"design":"$DESIGN"}"""),
        )
        assertEquals(
            CompactTool("contract_keep", "office-alerts · R4"),
            compactToolOf("mcp__orrery__contract_keep", """{"id":"$CONTRACT","row":"R4","maker":"owner"}"""),
        )
    }

    @Test
    fun aCutInputEndsInAnEllipsisAndInputThatIsNoObjectStaysAsItIs() {
        assertEquals(
            CompactTool("design_ask", "Which office goes"),
            compactToolOf("mcp__orrery__design_ask", "Which office goes"),
        )
        assertEquals(
            CompactTool("design_ask", "Which office goes fir…"),
            compactToolOf("mcp__orrery__design_ask", """{"design":"$DESIGN","text":"Which office goes fir"""),
        )
    }

    @Test
    fun anyOtherToolIsNotCompact() {
        assertNull(compactToolOf("Read", """{"file_path":"a"}"""))
        assertNull(compactToolOf("mcp__orrery__epic_get", """{"id":"a"}"""))
        assertNull(compactToolOf("mcp__other__design_answer", """{"design":"a"}"""))
    }

    @Test
    fun aResearchStepsEndIsNamedByItsKindAndTheFirstLineOfItsSubject() {
        val held = designOf(
            steps = listOf(
                DesignStepRow(step = "step-1", kind = "research", subject = "How many tables change on a normal day?\nMore."),
                DesignStepRow(step = "step-2", kind = "discovery", subject = DESIGN),
            ),
        )

        assertEquals("research · How many tables change on a normal day?", designStepNameOf("step-1", listOf(held)))
        assertEquals("discovery", designStepNameOf("step-2", listOf(held)))
        assertNull(designStepNameOf("step-3", listOf(held)))
        assertNull(designStepNameOf("", listOf(held)))
    }

    @Test
    fun aStepsEndCarriesTheStepIdItsDesignRecordNamesItBy() {
        val end = "<orrery-event kind=\"step_end\" id=\"step:step-1\" task=\"synthetic task\" end=\"returned\" status=\"ok\">\n" +
            "Found it.\n</orrery-event>"
        val entries = fold(ConversationItem("prompt", T, end, "", "", "", false, sender = "event"))

        val stepEnd = entries.single() as ConvoEntry.StepEnd
        assertEquals("step-1", stepEnd.step)
        assertEquals("synthetic task", stepEnd.who)
    }

    @Test
    fun theStepADesignsCallStartedIsReadFromItsResult() {
        assertEquals("step-7", startedStepOf("""{"step":{"step":"step-7","kind":"research"},"design":"x"}"""))
        assertEquals("", startedStepOf("""{"answer":"x"}"""))
    }
}
