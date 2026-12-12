package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.Contract
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractVersion
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Design
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignContract
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignDecision
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignDelegation
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignDraft
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignLogLine
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignOption
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignQuestion
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignRowRef
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStage
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStartAfter
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicContract
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicFailure
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicPremise
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicRequirement
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.RecordMaker
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test

// What round8-contract-fields and round8-question-threads serve, as the client maps it and sends it: a start-after's
// reason, a failure's verb, a premise's survival, a requirement's command and tests, a decision answered through
// Contracts.Answer; a question's choices, reason, concerned rows and place, a log line's place, a delegated keep's
// contract, Designs.Say, and the place an answer is given. Each field an older server leaves out reads empty.
class OrreryClientContractFieldsTest {
    private companion object {
        const val DESIGNS_GET = "/orrery.v1.Designs/Get"
        const val CONTRACTS_GET = "/orrery.v1.Contracts/Get"
        const val CONTRACTS_ANSWER = "/orrery.v1.Contracts/Answer"
        const val INBOX_SEND = "/orrery.v1.Inbox/Send"
        const val DESIGN = "example-owner/example-design"
        const val CONTRACT = "example-owner/example-alerts"
        const val FIRST = "example-owner/example-feed"
    }

    private val contractProto: Contract = Contract.newBuilder().setId(CONTRACT).setState("proposed").setVersion(2L).build()

    private val device = object : ClientDevice {
        private var seq = 0L
        override val id = "example-device"
        override val name = "example phone"
        override fun nextDeviceSeq(): Long = ++seq
    }

    private fun deliveredReceipt(id: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder().setId(id).setState(ReceiptStateProto.RECEIPT_STATE_DELIVERED).build()

    private fun failedReceipt(id: String, code: Code, reason: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder()
            .setId(id)
            .setState(ReceiptStateProto.RECEIPT_STATE_FAILED)
            .setCode(code.codeName)
            .setReason(reason)
            .build()

    private fun contractGet(version: ContractVersion): ContractsGetResponse =
        ContractsGetResponse.newBuilder().setContract(contractProto).addVersions(version).build()

    private fun version(contract: EpicContract.Builder, vararg requirements: EpicRequirement.Builder): ContractVersion {
        val built = ContractVersion.newBuilder().setVersion(2L).setContract(contract)
        requirements.forEach { built.addRequirements(it) }
        return built.build()
    }

    @Test
    fun aContractOfADesignCarriesEachStartAfterWithItsReason() {
        FakeOrreryServer().use { server ->
            val design = Design.newBuilder()
                .setId(DESIGN)
                .addContracts(
                    DesignContract.newBuilder()
                        .setId(CONTRACT)
                        .addAfter(FIRST)
                        .addStartsAfter(DesignStartAfter.newBuilder().setAfter(FIRST).setReason("it reads the feed's changes")),
                )
                .addContracts(DesignContract.newBuilder().setId(FIRST))
                .build()
            server.respond(DESIGNS_GET, DesignsGetResponse.newBuilder().setDesign(design).build())

            val contracts = OrreryClient(server.baseUrl).design(DESIGN)!!.design.contracts

            assertEquals(listOf(DesignStartAfterRow(FIRST, "it reads the feed's changes")), contracts[0].startsAfter)
            assertEquals(emptyList<DesignStartAfterRow>(), contracts[1].startsAfter)
        }
    }

    @Test
    fun aDraftOfADesignCarriesWhatItStartsAfterWithEachReason() {
        FakeOrreryServer().use { server ->
            val design = Design.newBuilder()
                .setId(DESIGN)
                .addContracts(DesignContract.newBuilder().setId(FIRST))
                .addDrafts(
                    DesignDraft.newBuilder()
                        .setId(CONTRACT)
                        .addAfter(FIRST)
                        .addStartsAfter(DesignStartAfter.newBuilder().setAfter(FIRST).setReason("it reads the feed's changes")),
                )
                .addDrafts(DesignDraft.newBuilder().setId("example-owner/example-quiet"))
                .build()
            server.respond(DESIGNS_GET, DesignsGetResponse.newBuilder().setDesign(design).build())

            val drafts = OrreryClient(server.baseUrl).design(DESIGN)!!.design.drafts

            assertEquals(listOf(FIRST), drafts[0].after)
            assertEquals(listOf(DesignStartAfterRow(FIRST, "it reads the feed's changes")), drafts[0].startsAfter)
            assertEquals(emptyList<String>(), drafts[1].after)
            assertEquals(emptyList<DesignStartAfterRow>(), drafts[1].startsAfter)
        }
    }

    @Test
    fun aFailureCarriesItsVerbAndAPremiseWhetherWhatWasAskedSurvives() {
        FakeOrreryServer().use { server ->
            val body = EpicContract.newBuilder()
                .addFailures(EpicFailure.newBuilder().setId("F1").setText("an alert is lost").setRating("severe").setVerb("prevent").setResponse("R4"))
                .addFailures(EpicFailure.newBuilder().setId("F2").setText("an alert is late").setRating("limited").setResponse("accept: it is rare"))
                .addPremises(EpicPremise.newBuilder().setId("P1").setText("the rota is served").setIfWrong("pushes go to nobody").setSurvives(false))
                .addPremises(EpicPremise.newBuilder().setId("P2").setText("the port is named").setIfWrong("R3 reads it").setSurvives(true))
                .addPremises(EpicPremise.newBuilder().setId("P3").setText("the office reads mail").setIfWrong("unknown"))
            server.respond(CONTRACTS_GET, contractGet(version(body)))

            val contract = OrreryClient(server.baseUrl).contract(CONTRACT)!!.versions.single().contract

            assertEquals(listOf("prevent", ""), contract.failures.map { it.verb })
            assertEquals(listOf("R4", "accept: it is rare"), contract.failures.map { it.response })
            assertEquals(listOf(false, true, null), contract.premises.map { it.survives })
        }
    }

    @Test
    fun aRequirementCarriesItsCommandAndTestsApartFromItsConclusion() {
        FakeOrreryServer().use { server ->
            val requirement = EpicRequirement.newBuilder()
                .setId("R4")
                .setText("a failed send is retried three times")
                .setConclusion("the test passes")
                .addAllCapture(listOf("go", "test", "-run", "TestRetryThrice", "./push/..."))
                .addTests("push/retry_test.go")
            val bare = EpicRequirement.newBuilder().setId("R5").setText("nothing else").setEvidence("read the diff").setKind("review")
            server.respond(CONTRACTS_GET, contractGet(version(EpicContract.newBuilder(), requirement, bare)))

            val requirements = OrreryClient(server.baseUrl).contract(CONTRACT)!!.versions.single().requirements

            assertEquals(listOf("go", "test", "-run", "TestRetryThrice", "./push/..."), requirements[0].capture)
            assertEquals(listOf("push/retry_test.go"), requirements[0].tests)
            assertEquals("the test passes", requirements[0].conclusion)
            assertEquals(emptyList<String>(), requirements[1].capture)
            assertEquals(emptyList<String>(), requirements[1].tests)
        }
    }

    @Test
    fun answerContractDecisionSendsTheOwnersWordsAndAnswersTheContract() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> deliveredReceipt(message.id) }
            server.respond(CONTRACTS_GET, ContractsGetResponse.newBuilder().setContract(contractProto).build())

            val result = OrreryClient(server.baseUrl, device = device)
                .answerContractDecision(CONTRACT, "D1", "two days then", accept = false)

            assertEquals(CONTRACT, (result as ContractCallResult.Done).contract.id)
            assertEquals(0, server.requests.count { it.rawPath == CONTRACTS_ANSWER })
            val request = server.requests.single { it.rawPath == INBOX_SEND }
            assertEquals("application/proto", request.headers["content-type"])
            val sent = inbox.sent.single().contractAnswer
            assertEquals(CONTRACT, sent.id)
            assertEquals("D1", sent.decision)
            assertEquals("two days then", sent.answer)
            assertEquals(false, sent.accept)
        }
    }

    @Test
    fun anAcceptedContractDecisionSendsAcceptWithNoWords() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> deliveredReceipt(message.id) }
            server.respond(CONTRACTS_GET, ContractsGetResponse.newBuilder().setContract(contractProto).build())

            OrreryClient(server.baseUrl, device = device).answerContractDecision(CONTRACT, "D2", "ignored", accept = true)

            val sent = inbox.sent.single().contractAnswer
            assertEquals("D2", sent.decision)
            assertEquals("", sent.answer)
            assertEquals(true, sent.accept)
        }
    }

    @Test
    fun aRefusedContractDecisionAnswerAnswersRefusedWithTheReceiptsReason() {
        for (code in listOf(Code.FAILED_PRECONDITION, Code.INVALID_ARGUMENT, Code.ABORTED, Code.PERMISSION_DENIED, Code.NOT_FOUND)) {
            FakeOrreryServer().use { server ->
                FakeInbox(server).answerSends { message -> failedReceipt(message.id, code, "D1 is answered") }

                val result = OrreryClient(server.baseUrl, device = device).answerContractDecision(CONTRACT, "D1", "", accept = true)

                assertEquals(ContractCallResult.Refused("D1 is answered"), result)
            }
        }
    }

    @Test
    fun anUnavailableContractDecisionAnswerThrows() {
        FakeOrreryServer().use { server ->
            FakeInbox(server).answerSends { message -> failedReceipt(message.id, Code.UNAVAILABLE, "unavailable") }

            assertThrows(OrreryCallException::class.java) {
                OrreryClient(server.baseUrl, device = device).answerContractDecision(CONTRACT, "D1", "", accept = true)
            }
        }
    }

    @Test
    fun aQuestionCarriesItsChoicesReasonConcernedRowsAndPlace() {
        FakeOrreryServer().use { server ->
            val question = DesignQuestion.newBuilder()
                .setId(3L)
                .setContract(CONTRACT)
                .setText("Every change, or the next two days?")
                .addAllOptions(listOf("Every change", "The next two days"))
                .addChoices(DesignOption.newBuilder().setLabel("Every change").setDescription("as drafted"))
                .addChoices(DesignOption.newBuilder().setLabel("The next two days").setDescription("what the office plans"))
                .setRecommendation("The next two days")
                .setReason("the office plans two days out")
                .addConcerns(DesignRowRef.newBuilder().setContract(CONTRACT).setRow("R1"))
                .setAnswer("The next two days")
                .setAccepted(true)
                .setMaker(RecordMaker.newBuilder().setKind("owner_serve"))
                .setAnswered(4102444130L)
                .setPlace("contract")
            val bare = DesignQuestion.newBuilder().setId(4L).setText("Which channel?").addOptions("mail")
            val response = DesignsGetResponse.newBuilder()
                .setDesign(Design.newBuilder().setId(DESIGN))
                .setStage(DesignStage.newBuilder().addQuestions(question).addQuestions(bare))
                .build()
            server.respond(DESIGNS_GET, response)

            val questions = OrreryClient(server.baseUrl).design(DESIGN)!!.stage!!.questions

            assertEquals(
                listOf(DesignOptionRow("Every change", "as drafted"), DesignOptionRow("The next two days", "what the office plans")),
                questions[0].choices,
            )
            assertEquals("the office plans two days out", questions[0].reason)
            assertEquals(listOf(DesignRowRefRow(CONTRACT, "R1")), questions[0].concerns)
            assertEquals("contract", questions[0].place)
            assertEquals(emptyList<DesignOptionRow>(), questions[1].choices)
            assertEquals(listOf("mail"), questions[1].options)
            assertEquals("", questions[1].reason)
            assertEquals(emptyList<DesignRowRefRow>(), questions[1].concerns)
            assertEquals("", questions[1].place)
        }
    }

    @Test
    fun aLogLineCarriesItsPlaceAndADelegatedKeepItsContract() {
        FakeOrreryServer().use { server ->
            val response = DesignsGetResponse.newBuilder()
                .setDesign(Design.newBuilder().setId(DESIGN))
                .addLog(DesignLogLine.newBuilder().setSeq(5L).setWhat("said").addIds("Q3").setWords("why?").setPlace("design"))
                .addDelegations(
                    DesignDelegation.newBuilder()
                        .setSeq(1L)
                        .addDecisions(DesignDecision.newBuilder().setKind("keep").setRef("A1").setContract(CONTRACT))
                        .addDecisions(DesignDecision.newBuilder().setKind("answer").setRef("Q2")),
                )
                .build()
            server.respond(DESIGNS_GET, response)

            val record = OrreryClient(server.baseUrl).design(DESIGN)!!

            assertEquals("design", record.log.single().place)
            assertEquals(listOf(CONTRACT, ""), record.delegations.single().decisions.map { it.contract })
        }
    }

    @Test
    fun sayInDesignQuestionSendsTheWordsAndPlaceAndAnswersTheStoredLine() {
        FakeOrreryServer().use { server ->
            val line = DesignLogLine.newBuilder()
                .setSeq(7L)
                .setTime(4102444200L)
                .setMaker(RecordMaker.newBuilder().setKind("owner"))
                .setWhat("said")
                .addIds("Q3")
                .setWords("what does the office do today?")
                .setPlace("phone")
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> deliveredReceipt(message.id) }
            server.respond(DESIGNS_GET, DesignsGetResponse.newBuilder().setDesign(Design.newBuilder().setId(DESIGN)).addLog(line.build()).build())

            val result = OrreryClient(server.baseUrl, device = device).sayInDesignQuestion(DESIGN, 3L, "what does the office do today?", "phone")

            assertEquals(
                DesignSayResult.Done(
                    DesignLogRow(
                        seq = 7L,
                        time = 4102444200L,
                        maker = RecordMakerRow(kind = "owner"),
                        what = "said",
                        ids = listOf("Q3"),
                        words = "what does the office do today?",
                        place = "phone",
                    ),
                ),
                result,
            )
            assertEquals(listOf(INBOX_SEND, DESIGNS_GET), server.requests.map { it.rawPath })
            val sent = inbox.sent.single().designSay
            assertEquals(DESIGN, sent.design)
            assertEquals(3L, sent.question)
            assertEquals("what does the office do today?", sent.words)
            assertEquals("phone", sent.place)
        }
    }

    @Test
    fun aSayOnASettledQuestionAnswersRefusedWithTheServersReason() {
        for (code in listOf(Code.FAILED_PRECONDITION, Code.INVALID_ARGUMENT, Code.PERMISSION_DENIED, Code.NOT_FOUND)) {
            FakeOrreryServer().use { server ->
                FakeInbox(server).answerSends { message -> failedReceipt(message.id, code, "Q3 is settled") }

                val result = OrreryClient(server.baseUrl, device = device).sayInDesignQuestion(DESIGN, 3L, "why?", "design")

                assertEquals(DesignSayResult.Refused("Q3 is settled"), result)
            }
        }
    }

    @Test
    fun anAnswerSendsThePlaceItWasGivenAndNoneWhenUnsaid() {
        FakeOrreryServer().use { server ->
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> deliveredReceipt(message.id) }
            val answered = DesignQuestion.newBuilder().setId(4L).setAnswer("mail")
            server.respond(
                DESIGNS_GET,
                DesignsGetResponse.newBuilder().setDesign(Design.newBuilder().setId(DESIGN)).setStage(DesignStage.newBuilder().addQuestions(answered)).build(),
            )
            val client = OrreryClient(server.baseUrl, device = device)

            client.answerDesignQuestion(DESIGN, 4L, "", accept = true, place = "design")
            client.answerDesignQuestion(DESIGN, 4L, "", accept = true)

            val places = inbox.sent.map { it.designAnswer.place }
            assertEquals(listOf("design", ""), places)
        }
    }

    @Test
    fun aPremiseFromAnOlderServerSaysNothingOfSurvival() {
        FakeOrreryServer().use { server ->
            val body = EpicContract.newBuilder().addPremises(EpicPremise.newBuilder().setId("P1").setText("the rota is served"))
            server.respond(CONTRACTS_GET, contractGet(version(body)))

            assertNull(OrreryClient(server.baseUrl).contract(CONTRACT)!!.versions.single().contract.premises.single().survives)
        }
    }
}
