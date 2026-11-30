package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignDisposition
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignLedgerItem
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignRowRef
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStage
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignSteelmanConcern
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignSteelmanFinding
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignSteelmanReturn
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignSteelmanWord
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStep
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsDisposeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsDisposeResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RecordMaker
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

// What round8-steelman-records serves, as the client maps it and sends it: a pass's typed return with what it did not
// inspect, what closure asks for and what blocked it, each finding's and concern's rows; a ledger item's rows, its
// question, every disposition with its maker and time, its revision note and when it was disposed; and Designs.Dispose,
// the owner's disposition from the page, with its refusal. Each field an older server leaves out reads empty. The design
// and its words are invented.
class OrreryClientSteelmanRecordsTest {
    private companion object {
        const val DESIGNS_GET = "/orrery.v1.Designs/Get"
        const val DESIGNS_DISPOSE = "/orrery.v1.Designs/Dispose"
        const val DESIGN = "example-owner/example-design"
        const val SCHEDULE = "example-owner/lock-schedule"
        const val ALARM = "example-owner/gate-alarm"
    }

    private fun ref(contract: String, row: String) = DesignRowRef.newBuilder().setContract(contract).setRow(row)

    private fun serve(server: FakeOrreryServer, stage: DesignStage.Builder) {
        server.respond(DESIGNS_GET, DesignsGetResponse.newBuilder().setDesign(Design.newBuilder().setId(DESIGN)).setStage(stage).build())
    }

    @Test
    fun aPassCarriesItsTypedReturnWholeAndAStepWithNoneCarriesNull() {
        FakeOrreryServer().use { server ->
            val discovery = DesignSteelmanReturn.newBuilder()
                .setStatus("done")
                .setPass("discovery")
                .setVerdict("REVISE")
                .setStrongestCase("one schedule serves both gates")
                .setStrongestAlternative("a printed board, if the schedule cannot be shared")
                .setEvidenceAndCoverage("read schedule.go")
                .setNotInspected("the gate's firmware")
                .addFindings(
                    DesignSteelmanFinding.newBuilder().setId("S1").setContract("R1").setImpact("a moved berth still shows")
                        .setEvidence("schedule.go:12").setChange("redraw on move").addAffects(ref(SCHEDULE, "R1")),
                )
            val closure = DesignSteelmanReturn.newBuilder()
                .setStatus("done")
                .setPass("closure")
                .setVerdict("CHANGE_INDUCED_CONCERN")
                .setAsksFor("whether a late send is sent or reported")
                .addLedger(DesignSteelmanWord.newBuilder().setId("S1").setWord("satisfied").setNote("R1 holds"))
                .addConcerns(
                    DesignSteelmanConcern.newBuilder().setId("C1").setContract("R2").setText("a late send comes all at once")
                        .setEvidence("send.go:44").setChange("send each in order").addAffects(ref(ALARM, "R2")),
                )
            val blocked = DesignSteelmanReturn.newBuilder().setStatus("blocked").setPass("discovery").setVerdict("BLOCKED")
                .setBlockedOn("the gate's log has no rows")
            serve(
                server,
                DesignStage.newBuilder()
                    .addSteps(DesignStep.newBuilder().setStep("d1").setKind("discovery").setSteelman(blocked))
                    .addSteps(DesignStep.newBuilder().setStep("d2").setKind("discovery").setSteelman(discovery))
                    .addSteps(DesignStep.newBuilder().setStep("c1").setKind("closure").setSteelman(closure))
                    .addSteps(DesignStep.newBuilder().setStep("r1").setKind("research")),
            )

            val steps = OrreryClient(server.baseUrl).design(DESIGN)!!.stage!!.steps

            assertEquals(DesignSteelmanReturnRow(status = "blocked", pass = "discovery", verdict = "BLOCKED", blockedOn = "the gate's log has no rows"), steps[0].steelman)
            assertEquals(
                DesignSteelmanReturnRow(
                    status = "done",
                    pass = "discovery",
                    verdict = "REVISE",
                    strongestCase = "one schedule serves both gates",
                    strongestAlternative = "a printed board, if the schedule cannot be shared",
                    evidenceAndCoverage = "read schedule.go",
                    notInspected = "the gate's firmware",
                    findings = listOf(
                        DesignSteelmanFindingRow("S1", "R1", "a moved berth still shows", "schedule.go:12", "redraw on move", listOf(DesignRowRefRow(SCHEDULE, "R1"))),
                    ),
                ),
                steps[1].steelman,
            )
            assertEquals("whether a late send is sent or reported", steps[2].steelman?.asksFor)
            assertEquals(listOf(DesignSteelmanWordRow("S1", "satisfied", "R1 holds")), steps[2].steelman?.ledger)
            assertEquals(
                listOf(DesignSteelmanConcernRow("C1", "R2", "a late send comes all at once", "send.go:44", "send each in order", listOf(DesignRowRefRow(ALARM, "R2")))),
                steps[2].steelman?.concerns,
            )
            assertNull(steps[3].steelman)
        }
    }

    @Test
    fun aLedgerItemCarriesItsRowsItsQuestionEachDispositionInOrderAndWhenItWasDisposed() {
        FakeOrreryServer().use { server ->
            val director = RecordMaker.newBuilder().setKind("conversation").setReason("only the text changes")
            val owner = RecordMaker.newBuilder().setKind("owner_serve")
            val settled = DesignLedgerItem.newBuilder()
                .setId("S1")
                .setDisposition("adopted")
                .setMaker(director)
                .addAffects(ref(SCHEDULE, "R1"))
                .addAffects(ref(ALARM, "R3"))
                .addDispositions(DesignDisposition.newBuilder().setDisposition("rejected").setReason("one light by design").setMaker(owner).setTime(4102444000L))
                .addDispositions(
                    DesignDisposition.newBuilder().setDisposition("adopted").setRevised("each berth has its light").setMaker(director).setTime(4102444200L),
                )
                .setRevised("each berth has its light")
                .setDisposed(4102444200L)
            val open = DesignLedgerItem.newBuilder().setId("S2").setDisposition("open").setQuestion(3L)
            serve(server, DesignStage.newBuilder().addLedger(settled).addLedger(open))

            val ledger = OrreryClient(server.baseUrl).design(DESIGN)!!.stage!!.ledger

            assertEquals(listOf(DesignRowRefRow(SCHEDULE, "R1"), DesignRowRefRow(ALARM, "R3")), ledger[0].affects)
            assertEquals(
                listOf(
                    DesignDispositionRow("rejected", reason = "one light by design", maker = RecordMakerRow(kind = "owner_serve"), time = 4102444000L),
                    DesignDispositionRow(
                        "adopted",
                        revised = "each berth has its light",
                        maker = RecordMakerRow(kind = "conversation", reason = "only the text changes"),
                        time = 4102444200L,
                    ),
                ),
                ledger[0].dispositions,
            )
            assertEquals("each berth has its light", ledger[0].revised)
            assertEquals(4102444200L, ledger[0].disposed)
            assertEquals(0L, ledger[0].question)
            assertEquals(3L, ledger[1].question)
            assertEquals(emptyList<DesignDispositionRow>(), ledger[1].dispositions)
            assertEquals(0L, ledger[1].disposed)
        }
    }

    @Test
    fun disposeSendsTheOwnersDispositionWithItsWordsAndAnswersTheItem() {
        FakeOrreryServer().use { server ->
            val item = DesignLedgerItem.newBuilder().setId("S1").setDisposition("deferred").setBoundary("the gate is rebuilt")
                .setMaker(RecordMaker.newBuilder().setKind("owner_serve")).setDisposed(4102444200L)
            server.respond(DESIGNS_DISPOSE, DesignsDisposeResponse.newBuilder().setItem(item).build())

            val result = OrreryClient(server.baseUrl).disposeDesignFinding(DESIGN, "S1", "deferred", "", "the gate is rebuilt")

            assertEquals(
                DesignDisposeResult.Done(
                    DesignLedgerItemRow(
                        id = "S1",
                        disposition = "deferred",
                        boundary = "the gate is rebuilt",
                        maker = RecordMakerRow(kind = "owner_serve"),
                        disposed = 4102444200L,
                    ),
                ),
                result,
            )
            val request = server.requests.single()
            assertEquals(DESIGNS_DISPOSE, request.rawPath)
            val sent = DesignsDisposeRequest.parseFrom(request.body)
            assertEquals(listOf(DESIGN, "S1", "deferred", "", "the gate is rebuilt"), listOf(sent.design, sent.item, sent.disposition, sent.reason, sent.boundary))
        }
    }

    @Test
    fun aDispositionAFreezeRuleRefusesAnswersRefusedWithTheServersReason() {
        for (code in listOf(Code.FAILED_PRECONDITION, Code.INVALID_ARGUMENT, Code.PERMISSION_DENIED, Code.NOT_FOUND)) {
            FakeOrreryServer().use { server ->
                server.fail(DESIGNS_DISPOSE, code, "the ledger is frozen: only revised_after_closure or accepted_as_risk")

                val result = OrreryClient(server.baseUrl).disposeDesignFinding(DESIGN, "S1", "adopted", "", "")

                assertEquals(DesignDisposeResult.Refused("the ledger is frozen: only revised_after_closure or accepted_as_risk"), result)
            }
        }
    }
}
