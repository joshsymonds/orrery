package io.github.joshsymonds.orrery.ui

import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.gen.orrery.v1.Contract
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignContract
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsContinueRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsContinueResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsGetResponse
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.joinAll
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

// The design stages a conversation's sheet reads through: a design's read brings each of its contracts' Contracts.Get
// with it, and a design whose conversation ended continues in a new one through Designs.Continue. Each call is waited on
// by joining the jobs the stages started, never by a clock.
class DesignStagesTest {
    private companion object {
        const val DESIGN_ID = "example-owner/example-design"
        const val CONTRACT_ID = "example-owner/example-contract"
        const val SESSION = "example-continued-session"
        const val GET_PATH = "/orrery.v1.Designs/Get"
        const val CONTINUE_PATH = "/orrery.v1.Designs/Continue"
        const val CONTRACT_PATH = "/orrery.v1.Contracts/Get"
    }

    private val job = SupervisorJob()
    private val scope = CoroutineScope(job + Dispatchers.Unconfined)

    // settle waits for every call the stages have started to end.
    private fun settle() = runBlocking { job.children.toList().joinAll() }

    private fun serveDesign(server: FakeOrreryServer) {
        val design = Design.newBuilder()
            .setId(DESIGN_ID)
            .setConversation("example-session")
            .addContracts(DesignContract.newBuilder().setId(CONTRACT_ID).setState("proposed").setPosition(1L))
            .build()
        server.respond(GET_PATH, DesignsGetResponse.newBuilder().setDesign(design).build())
        server.respond(
            CONTRACT_PATH,
            ContractsGetResponse.newBuilder().setContract(Contract.newBuilder().setId(CONTRACT_ID).setState("proposed").setVersion(2L)).build(),
        )
    }

    @Test
    fun aDesignsReadBringsEachOfItsContractsWithIt() {
        FakeOrreryServer().use { server ->
            serveDesign(server)
            val stages = DesignStages(OrreryClient(server.baseUrl), scope)

            stages.start(DESIGN_ID)
            settle()

            assertTrue(stages.loadOf(DESIGN_ID) is DesignLoad.Loaded)
            assertEquals(2L, stages.getsOf(DESIGN_ID)[CONTRACT_ID]?.contract?.version)
        }
    }

    @Test
    fun aLandedContinueReadsTheDesignAgainAndHandsOnTheSessionThatContinuesIt() {
        FakeOrreryServer().use { server ->
            serveDesign(server)
            server.respond(CONTINUE_PATH, DesignsContinueResponse.newBuilder().setSession(SESSION).build())
            val stages = DesignStages(OrreryClient(server.baseUrl), scope)
            val continued = mutableListOf<String>()

            stages.continueDesign(DESIGN_ID) { continued += it }
            settle()

            assertEquals(listOf(SESSION), continued)
            assertEquals(ThreadSend.Idle, stages.continueOf(DESIGN_ID))
            assertTrue(stages.loadOf(DESIGN_ID) is DesignLoad.Loaded)
            val sent = server.requests.filter { it.rawPath == CONTINUE_PATH }.map { DesignsContinueRequest.parseFrom(it.body).id }
            assertEquals(listOf(DESIGN_ID), sent)
        }
    }

    @Test
    fun aRefusedContinueSaysWhyAndHandsOnNothing() {
        FakeOrreryServer().use { server ->
            server.fail(CONTINUE_PATH, Code.FAILED_PRECONDITION, "the design is done")
            val stages = DesignStages(OrreryClient(server.baseUrl), scope)
            val continued = mutableListOf<String>()

            stages.continueDesign(DESIGN_ID) { continued += it }
            settle()

            assertEquals(ThreadSend.Failed("the design is done"), stages.continueOf(DESIGN_ID))
            assertEquals(emptyList<String>(), continued)
        }
    }

    @Test
    fun aThreadAskedToShowOnTheDesignIsRevealedOnceUntilThePageHasShownIt() {
        val stages = DesignStages(OrreryClient("http://127.0.0.1:1"), CoroutineScope(Job()))

        stages.revealInDesign(DESIGN_ID, "Q3")
        val reveal = stages.revealed

        assertEquals(ThreadReveal(DESIGN_ID, "Q3"), reveal)
        stages.revealDone(reveal!!)
        assertEquals(null, stages.revealed)
    }
}
