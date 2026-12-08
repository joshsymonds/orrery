package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.Contract
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

private const val INBOX_SEND = "/orrery.v1.Inbox/Send"
private const val INBOX_TAKE = "/orrery.v1.Inbox/Take"
private const val EPICS_ANSWER = "/orrery.v1.Epics/Answer"
private const val CONTRACTS_ANSWER = "/orrery.v1.Contracts/Answer"
private const val CONTRACTS_GET = "/orrery.v1.Contracts/Get"
private const val EPIC_ID = "example-repo/example-epic"
private const val CONTRACT_ID = "example-owner/example-alerts"

private fun receiptOf(message: ClientMessage, state: ReceiptStateProto): MessageReceiptProto =
    MessageReceiptProto.newBuilder().setId(message.id).setState(state).build()

private fun failedReceiptOf(message: ClientMessage, code: Code, reason: String): MessageReceiptProto =
    MessageReceiptProto.newBuilder()
        .setId(message.id)
        .setState(ReceiptStateProto.RECEIPT_STATE_FAILED)
        .setCode(code.codeName)
        .setReason(reason)
        .build()

/** The epic and contract answers, which go through Inbox.Send and resolve on the final receipt of their message. */
class InboxEpicContractAnswerClientTest {
    private val device = object : ClientDevice {
        private var seq = 0L
        override val id = "example-device"
        override val name = "example phone"
        override fun nextDeviceSeq(): Long = ++seq
    }

    @Test
    fun answerEpicIsOneInboxSendOfAnEpicAnswerAndMakesNoEpicsAnswerCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { receiptOf(it, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }

            val result = OrreryClient(server.baseUrl, device = device)
                .answerEpic(EPIC_ID, "Q1", "Use lane B.", choice = "lane-b")

            assertEquals(StepCallResult.Landed, result)
            assertEquals(0, server.requests.count { it.rawPath == EPICS_ANSWER })
            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.EPIC_ANSWER, sent.bodyCase)
            assertEquals(EPIC_ID, sent.epicAnswer.epicId)
            assertEquals("Q1", sent.epicAnswer.question)
            assertEquals("lane-b", sent.epicAnswer.choice)
            assertEquals("Use lane B.", sent.epicAnswer.text)
        }
    }

    @Test
    fun answerEpicWaitsForItsFinalReceiptAndLandsWhenTheInboxDeliversIt() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            // The send is answered as sent, so the final receipt comes on the Take that the wait opens.
            inbox.answerSends { message ->
                inbox.pushReceipt(1L, receiptOf(message, ReceiptStateProto.RECEIPT_STATE_DELIVERED))
                receiptOf(message, ReceiptStateProto.RECEIPT_STATE_SENT)
            }

            val result = OrreryClient(server.baseUrl, device = device).answerEpic(EPIC_ID, "", "example note")

            assertEquals(StepCallResult.Landed, result)
            assertEquals(1, server.requests.count { it.rawPath == INBOX_TAKE })
            assertEquals(0, server.requests.count { it.rawPath == EPICS_ANSWER })
        }
    }

    @Test
    fun answerEpicAnswersRefusedWithTheReceiptsReasonWhenItFailsWithAPrecondition() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends {
                failedReceiptOf(it, Code.FAILED_PRECONDITION, "question: Q1 is closed")
            }

            val result = OrreryClient(server.baseUrl, device = device).answerEpic(EPIC_ID, "Q1", "example answer")

            assertEquals(StepCallResult.Refused("question: Q1 is closed"), result)
        }
    }

    @Test
    fun answerEpicThrowsWhenItFailsWithAnyOtherCode() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { failedReceiptOf(it, Code.INTERNAL_ERROR, "the store is down") }

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl, device = device).answerEpic(EPIC_ID, "Q1", "example answer")
            }

            assertEquals(Code.INTERNAL_ERROR, error.code)
        }
    }

    @Test
    fun answerEpicThrowsNoAnswerExceptionWhenTheSendGetsNoAnswer() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND)

            assertThrows(NoAnswerException::class.java) {
                OrreryClient(server.baseUrl, device = device).answerEpic(EPIC_ID, "Q1", "example answer")
            }

            assertEquals(0, server.requests.count { it.rawPath == EPICS_ANSWER })
        }
    }

    @Test
    fun answerContractDecisionIsOneInboxSendOfAContractAnswerAndMakesNoContractsAnswerCall() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { receiptOf(it, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }
            server.respond(CONTRACTS_GET, ContractsGetResponse.getDefaultInstance())

            OrreryClient(server.baseUrl, device = device)
                .answerContractDecision(CONTRACT_ID, "D1", "two days then", accept = false)

            assertEquals(0, server.requests.count { it.rawPath == CONTRACTS_ANSWER })
            val sent = inbox.sent.single()
            assertEquals(ClientMessage.BodyCase.CONTRACT_ANSWER, sent.bodyCase)
            assertEquals(CONTRACT_ID, sent.contractAnswer.id)
            assertEquals("D1", sent.contractAnswer.decision)
            assertEquals("two days then", sent.contractAnswer.answer)
            assertEquals(false, sent.contractAnswer.accept)
        }
    }

    @Test
    fun answerContractDecisionReadsTheContractBackOnceItsAnswerIsDelivered() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { receiptOf(it, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }
            val contract = Contract.newBuilder().setId(CONTRACT_ID).setState("accepted").setVersion(3L).build()
            server.respond(CONTRACTS_GET, ContractsGetResponse.newBuilder().setContract(contract).build())

            val result = OrreryClient(server.baseUrl, device = device)
                .answerContractDecision(CONTRACT_ID, "D2", "ignored", accept = true)

            val done = result as ContractCallResult.Done
            assertEquals(CONTRACT_ID, done.contract.id)
            assertEquals("accepted", done.contract.state)
            assertEquals(3L, done.contract.version)
            assertEquals(listOf(INBOX_SEND, CONTRACTS_GET), server.requests.map { it.rawPath })
        }
    }

    @Test
    fun answerContractDecisionAnswersRefusedWithTheReceiptsReasonWhenItFailsWithAPrecondition() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { failedReceiptOf(it, Code.FAILED_PRECONDITION, "D1 is answered") }

            val result = OrreryClient(server.baseUrl, device = device)
                .answerContractDecision(CONTRACT_ID, "D1", "", accept = true)

            assertEquals(ContractCallResult.Refused("D1 is answered"), result)
            assertEquals(0, server.requests.count { it.rawPath == CONTRACTS_GET })
        }
    }

    @Test
    fun answerContractDecisionThrowsWhenItFailsWithAnyOtherCode() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { failedReceiptOf(it, Code.UNAVAILABLE, "unavailable") }

            val error = assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl, device = device).answerContractDecision(CONTRACT_ID, "D1", "", accept = true)
            }

            assertEquals(Code.UNAVAILABLE, error.code)
        }
    }

    @Test
    fun answerContractDecisionAnswersRefusedWhenNoContractIsThereOnceItIsDelivered() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { receiptOf(it, ReceiptStateProto.RECEIPT_STATE_DELIVERED) }

            val result = OrreryClient(server.baseUrl, device = device)
                .answerContractDecision(CONTRACT_ID, "D1", "", accept = true)

            assertEquals(ContractCallResult.Refused("no contract $CONTRACT_ID"), result)
        }
    }

    @Test
    fun answerContractDecisionThrowsNoAnswerExceptionWhenTheSendGetsNoAnswer() {
        FakeOrreryServer().use { server ->
            server.drop(INBOX_SEND)

            assertThrows(NoAnswerException::class.java) {
                OrreryClient(server.baseUrl, device = device).answerContractDecision(CONTRACT_ID, "D1", "", accept = true)
            }

            assertEquals(0, server.requests.count { it.rawPath == CONTRACTS_ANSWER })
        }
    }
}
