package io.github.joshsymonds.orrery.ui

import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.gen.orrery.v1.Contract
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignContract
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignLedgerItem
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignLogLine
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignQuestion
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStage
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsContinueRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsContinueResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsDisposeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsDisposeResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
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
// with it; words typed in a question's thread are said through Designs.Say and Accept answers through Designs.Answer,
// each with the place it was given; a finding is decided on the page through Designs.Dispose; and a design whose conversation
// ended continues in a new one through Designs.Continue. Each call is waited on
// by joining the jobs the stages started, never by a clock.
class DesignStagesTest {
    private companion object {
        const val DESIGN_ID = "example-owner/example-design"
        const val CONTRACT_ID = "example-owner/example-contract"
        const val SESSION = "example-continued-session"
        const val GET_PATH = "/orrery.v1.Designs/Get"
        const val CONTINUE_PATH = "/orrery.v1.Designs/Continue"
        const val CONTRACT_PATH = "/orrery.v1.Contracts/Get"
        const val ANSWER_PATH = "/orrery.v1.Designs/Answer"
        const val DISPOSE_PATH = "/orrery.v1.Designs/Dispose"
        const val WORDS = "what does the office do today?"
    }

    /** The device the stages' answers and says are sent from: each is an inbox message, and a message names its device. */
    private val device: ClientDevice = object : ClientDevice {
        override val id = "example-device"
        override val name = "example phone"
        override fun nextDeviceSeq(): Long = 1L
    }

    private val openQuestion = DesignQuestionRow(design = DESIGN_ID, id = 3L, text = "Every change, or the next two days?")

    private val job = SupervisorJob()
    private val scope = CoroutineScope(job + Dispatchers.Unconfined)

    // settle waits for every call the stages have started to end.
    private fun settle() = runBlocking { job.children.toList().joinAll() }

    private fun serveDesign(server: FakeOrreryServer, log: List<DesignLogLine> = emptyList()) {
        val design = Design.newBuilder()
            .setId(DESIGN_ID)
            .setConversation("example-session")
            .addContracts(DesignContract.newBuilder().setId(CONTRACT_ID).setState("proposed").setPosition(1L))
            .build()
        server.respond(GET_PATH, DesignsGetResponse.newBuilder().setDesign(design).addAllLog(log).build())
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
    fun wordsSaidInAThreadGoThroughSayWithTheirPlaceAndReadTheDesignAgain() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSendsDelivered()
            // The line the say stored, as the design's log holds it: the question's, with the words and place said.
            val stored = DesignLogLine.newBuilder().setSeq(9L).setWhat("said").addIds("Q3").setWords(WORDS).setPlace("contract")
            serveDesign(server, log = listOf(stored.build()))
            val stages = DesignStages(OrreryClient(server.baseUrl, device = device), scope)

            stages.say(DESIGN_ID, openQuestion, WORDS, AnswerPlace.CONTRACT)
            settle()

            val sent = inbox.sent.map { it.designSay }
            assertEquals(listOf(DESIGN_ID to 3L), sent.map { it.design to it.question })
            assertEquals(listOf(WORDS to "contract"), sent.map { it.words to it.place })
            assertTrue(server.requests.none { it.rawPath == ANSWER_PATH })
            assertEquals(ThreadSend.Idle, stages.sendOf(DESIGN_ID, openQuestion))
            assertTrue(stages.loadOf(DESIGN_ID) is DesignLoad.Loaded)
        }
    }

    @Test
    fun aSayRefusedForASettledQuestionSaysWhy() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSendsFailed(Code.FAILED_PRECONDITION, "Q3 is settled")
            val stages = DesignStages(OrreryClient(server.baseUrl, device = device), scope)

            stages.say(DESIGN_ID, openQuestion, WORDS, AnswerPlace.DESIGN)
            settle()

            assertEquals(ThreadSend.Failed("Q3 is settled"), stages.sendOf(DESIGN_ID, openQuestion))
        }
    }

    @Test
    fun acceptAnswersWithTheRecommendationAndThePlaceItWasGiven() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSendsDelivered()
            val design = Design.newBuilder().setId(DESIGN_ID).build()
            val answered = DesignQuestion.newBuilder().setId(3L).setAnswer("the next two days").setAccepted(true).setPlace("phone")
            server.respond(GET_PATH, DesignsGetResponse.newBuilder().setDesign(design).setStage(DesignStage.newBuilder().addQuestions(answered)).build())
            val stages = DesignStages(OrreryClient(server.baseUrl, device = device), scope)

            stages.accept(DESIGN_ID, openQuestion, AnswerPlace.PHONE)
            settle()

            val sent = inbox.sent.filter { it.hasDesignAnswer() }.map { it.designAnswer }
            assertEquals(1, sent.size)
            assertEquals(true, sent.single().accept)
            assertEquals("", sent.single().answer)
            assertEquals("phone", sent.single().place)
            assertEquals(ThreadSend.Idle, stages.sendOf(DESIGN_ID, openQuestion))
        }
    }

    @Test
    fun aSettledQuestionSendsNothing() {
        FakeOrreryServer().use { server ->
            val stages = DesignStages(OrreryClient(server.baseUrl), scope)
            val settled = openQuestion.copy(answer = "the next two days")

            stages.say(DESIGN_ID, settled, WORDS, AnswerPlace.DESIGN)
            stages.accept(DESIGN_ID, settled, AnswerPlace.DESIGN)
            settle()

            assertEquals(emptyList<String>(), server.requests.map { it.rawPath })
        }
    }

    @Test
    fun aLandedDispositionGoesThroughDisposeWithItsWordsAndReadsTheDesignAgain() {
        FakeOrreryServer().use { server ->
            serveDesign(server)
            server.respond(DISPOSE_PATH, DesignsDisposeResponse.newBuilder().setItem(DesignLedgerItem.newBuilder().setId("S1").setDisposition("rejected")).build())
            val stages = DesignStages(OrreryClient(server.baseUrl), scope)

            stages.dispose(DESIGN_ID, "S1", "rejected", "they share one berth", "")
            settle()

            val sent = server.requests.filter { it.rawPath == DISPOSE_PATH }.map { DesignsDisposeRequest.parseFrom(it.body) }
            assertEquals(
                listOf(listOf(DESIGN_ID, "S1", "rejected", "they share one berth", "")),
                sent.map { listOf(it.design, it.item, it.disposition, it.reason, it.boundary) },
            )
            assertEquals(ThreadSend.Idle, stages.disposeOf(DESIGN_ID, "S1"))
            assertTrue(stages.loadOf(DESIGN_ID) is DesignLoad.Loaded)
        }
    }

    /** Answers each Inbox.Send as delivered, so a design's answer or say has its final receipt when the send returns. */
    private fun FakeInbox.answerSendsDelivered() {
        answerSends { message ->
            MessageReceiptProto.newBuilder().setId(message.id).setState(ReceiptStateProto.RECEIPT_STATE_DELIVERED).build()
        }
    }

    /** Answers each Inbox.Send as failed with [code] and [reason], as a failed message's receipt names them. */
    private fun FakeInbox.answerSendsFailed(code: Code, reason: String) {
        answerSends { message ->
            MessageReceiptProto.newBuilder()
                .setId(message.id)
                .setState(ReceiptStateProto.RECEIPT_STATE_FAILED)
                .setCode(code.codeName)
                .setReason(reason)
                .build()
        }
    }

    @Test
    fun aRefusedDispositionSaysWhyOnItsFindingAlone() {
        FakeOrreryServer().use { server ->
            server.fail(DISPOSE_PATH, Code.FAILED_PRECONDITION, "the ledger is frozen: S1 takes only revised_after_closure or accepted_as_risk")
            val stages = DesignStages(OrreryClient(server.baseUrl), scope)

            stages.dispose(DESIGN_ID, "S1", "adopted", "", "")
            settle()

            assertEquals(ThreadSend.Failed("the ledger is frozen: S1 takes only revised_after_closure or accepted_as_risk"), stages.disposeOf(DESIGN_ID, "S1"))
            assertEquals(ThreadSend.Idle, stages.disposeOf(DESIGN_ID, "S2"))
            assertTrue(server.requests.none { it.rawPath == GET_PATH })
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
