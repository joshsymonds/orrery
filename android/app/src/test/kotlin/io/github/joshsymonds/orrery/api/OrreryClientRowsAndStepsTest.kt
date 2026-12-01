package io.github.joshsymonds.orrery.api

import io.github.joshsymonds.orrery.gen.orrery.v1.Contract
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractFailureRated
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStage
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStep
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStepBecame
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RecordMaker
import org.junit.Assert.assertEquals
import org.junit.Test

// What round8-rows-and-steps serves, as the client maps it: the contract rows a research or reproduce step became, what a
// running design step is doing, and who rated each failure of a contract. Each field an older server leaves out reads
// empty.
class OrreryClientRowsAndStepsTest {
    private companion object {
        const val DESIGNS_GET = "/orrery.v1.Designs/Get"
        const val CONTRACTS_GET = "/orrery.v1.Contracts/Get"
        const val DESIGN = "example-owner/example-design"
        const val CONTRACT = "example-owner/example-alerts"
    }

    private fun designGet(vararg steps: DesignStep.Builder): DesignsGetResponse {
        val stage = DesignStage.newBuilder()
        steps.forEach { stage.addSteps(it) }
        return DesignsGetResponse.newBuilder().setDesign(Design.newBuilder().setId(DESIGN)).setStage(stage).build()
    }

    @Test
    fun aStepCarriesTheRowsItBecameInServedOrderAndWhatItIsDoing() {
        FakeOrreryServer().use { server ->
            server.respond(
                DESIGNS_GET,
                designGet(
                    DesignStep.newBuilder().setStep("step-research").setKind("research").setStatus("done")
                        .addBecame(DesignStepBecame.newBuilder().setContract(CONTRACT).setRow("P1").setText("the office answers"))
                        .addBecame(DesignStepBecame.newBuilder().setContract(CONTRACT).setRow("F2").setText("an alert is late")),
                    DesignStep.newBuilder().setStep("step-running").setKind("research").setStatus("running").setDoing("Read push/send.go"),
                ),
            )

            val steps = OrreryClient(server.baseUrl).design(DESIGN)!!.stage!!.steps

            assertEquals(
                listOf(
                    DesignStepBecameRow(contract = CONTRACT, row = "P1", text = "the office answers"),
                    DesignStepBecameRow(contract = CONTRACT, row = "F2", text = "an alert is late"),
                ),
                steps[0].became,
            )
            assertEquals("", steps[0].doing)
            assertEquals(emptyList<DesignStepBecameRow>(), steps[1].became)
            assertEquals("Read push/send.go", steps[1].doing)
        }
    }

    @Test
    fun aContractCarriesWhoRatedEachFailureOldestFirst() {
        FakeOrreryServer().use { server ->
            server.respond(
                CONTRACTS_GET,
                ContractsGetResponse.newBuilder()
                    .setContract(Contract.newBuilder().setId(CONTRACT).setState("proposed").setVersion(2L))
                    .addRated(
                        ContractFailureRated.newBuilder().setRow("F1").setVersion(1L).setWriter("session-director")
                            .setWords("a lost alert is the worst case").setTime(1_700_000_100L),
                    )
                    .addRated(
                        ContractFailureRated.newBuilder().setRow("F2").setSeq(7L).setVersion(2L).setWriter("session-owner")
                            .setMaker(RecordMaker.newBuilder().setKind("owner_serve").setSession("session-owner"))
                            .setWords("Agreed.").setTime(1_700_000_200L),
                    )
                    .build(),
            )

            val rated = OrreryClient(server.baseUrl).contract(CONTRACT)!!.stage.rated

            assertEquals(
                listOf(
                    ContractFailureRatedRow(
                        row = "F1",
                        seq = 0L,
                        version = 1L,
                        maker = null,
                        writer = "session-director",
                        words = "a lost alert is the worst case",
                        time = 1_700_000_100L,
                    ),
                    ContractFailureRatedRow(
                        row = "F2",
                        seq = 7L,
                        version = 2L,
                        maker = RecordMakerRow(kind = "owner_serve", session = "session-owner"),
                        writer = "session-owner",
                        words = "Agreed.",
                        time = 1_700_000_200L,
                    ),
                ),
                rated,
            )
        }
    }

    @Test
    fun anOlderServerServesNoBecameNoDoingAndNoRater() {
        FakeOrreryServer().use { server ->
            server.respond(DESIGNS_GET, designGet(DesignStep.newBuilder().setStep("step-old").setKind("research").setStatus("running")))
            server.respond(
                CONTRACTS_GET,
                ContractsGetResponse.newBuilder().setContract(Contract.newBuilder().setId(CONTRACT).setState("proposed")).build(),
            )
            val client = OrreryClient(server.baseUrl)

            val step = client.design(DESIGN)!!.stage!!.steps.single()

            assertEquals(emptyList<DesignStepBecameRow>(), step.became)
            assertEquals("", step.doing)
            assertEquals(emptyList<ContractFailureRatedRow>(), client.contract(CONTRACT)!!.stage.rated)
        }
    }
}
