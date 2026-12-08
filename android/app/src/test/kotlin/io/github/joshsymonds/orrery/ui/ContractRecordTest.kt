package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.height
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.unit.dp
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.ClientDevice
import io.github.joshsymonds.orrery.api.FakeInbox
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.Contract
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractDecision
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractLeft
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractShown
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractVersion
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsAcceptRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsAcceptResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsShownRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsShownResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicAddition
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicContract
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicReleaseStep
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

// A contract's record read from a fake server: what the owner's presses send and what the page draws when they answer.
// The records are invented here at a fixed clock, and the page is read through its semantics tree.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class ContractRecordTest {
    private companion object {
        const val NOW = 1_700_060_580L
        const val ID = "tidepool/office-alerts"
        const val GET = "/orrery.v1.Contracts/Get"
        const val ACCEPT = "/orrery.v1.Contracts/Accept"
        const val SET_ASIDE = "/orrery.v1.Contracts/SetAside"
        const val SHOWN = "/orrery.v1.Contracts/Shown"
        const val KEEP = "/orrery.v1.Contracts/Keep"
    }

    private val device = object : ClientDevice {
        private var seq = 0L
        override val id = "example-device"
        override val name = "example phone"
        override fun nextDeviceSeq(): Long = ++seq
    }

    private fun deliveredReceipt(message: ClientMessage): MessageReceiptProto =
        MessageReceiptProto.newBuilder().setId(message.id).setState(ReceiptStateProto.RECEIPT_STATE_DELIVERED).build()

    private fun failedReceipt(message: ClientMessage, reason: String): MessageReceiptProto =
        MessageReceiptProto.newBuilder()
            .setId(message.id)
            .setState(ReceiptStateProto.RECEIPT_STATE_FAILED)
            .setCode(Code.FAILED_PRECONDITION.codeName)
            .setReason(reason)
            .build()

    private fun decided(number: Long, answer: String): ContractVersion = version(number).toBuilder()
        .addDecisions(
            ContractDecision.newBuilder()
                .setId("D1")
                .setQuestion("Every change, or the next two days?")
                .addAllOptions(listOf("Every change", "The next two days"))
                .setRecommendation("The next two days")
                .setAnswer(answer),
        )
        .build()

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun body(steps: Int = 0, additions: Int = 0): EpicContract = EpicContract.newBuilder()
        .setTitle("Office alerts")
        .setIntent("Alert the office.")
        .setCare("severe")
        .setApproach("Poll the endpoint.")
        .setChecks("Done: alerts arrive.")
        .addAllReleaseSteps(List(steps) { EpicReleaseStep.newBuilder().setStep("step ${it + 1}").setTarget("prod").setUndo("none").build() })
        .addAllAdditions(List(additions) { EpicAddition.newBuilder().setLocation("R4").setWhat("Retry three times").build() })
        .build()

    private fun version(number: Long, body: EpicContract = body()): ContractVersion =
        ContractVersion.newBuilder().setVersion(number).setContract(body).setWriter("session").setTime(NOW).build()

    private fun get(vararg versions: ContractVersion, state: String = "proposed", left: List<Pair<String, String>> = emptyList()) =
        ContractsGetResponse.newBuilder()
            .setContract(
                Contract.newBuilder().setId(ID).setTitle("Office alerts").setCare("severe").setState(state)
                    .setVersion(versions.last().version).setConversation("convo"),
            )
            .addAllVersions(versions.toList())
            .addAllLeft(left.map { (kind, ref) -> ContractLeft.newBuilder().setKind(kind).setRef(ref).setText("phrase").build() })
            .build()

    private fun setRecord(server: FakeOrreryServer, height: Int = 0) {
        val client = OrreryClient(server.baseUrl, device = device)
        composeRule.setContent {
            MaterialTheme {
                ContractRecord(
                    client = client,
                    id = ID,
                    design = null,
                    listed = null,
                    live = true,
                    writerOf = { "alerts chat" },
                    ways = RecordWays(onTalk = {}),
                    thread = {},
                    modifier = if (height > 0) Modifier.height(height.dp) else Modifier,
                    now = { NOW },
                )
            }
        }
    }

    private fun awaitTag(tag: String) {
        composeRule.awaitUntil("the node tagged $tag") {
            composeRule.onAllNodes(hasTestTag(tag), useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
    }

    private fun awaitNote(text: String) {
        composeRule.awaitUntil("the bar says $text") {
            composeRule.onAllNodes(hasTestTag(ACCEPT_BAR_NOTE_TAG) and hasText(text, substring = true)).fetchSemanticsNodes().isNotEmpty()
        }
    }

    @Test
    fun acceptRereadsAndSendsOneAcceptWithNoWordsWhileTheVersionDrawnIsTheNewest() {
        FakeOrreryServer().use { server ->
            val accepted = AtomicReference(false)
            server.route(GET) { Reply.Message(if (accepted.get()) get(version(1), state = "accepted") else get(version(1)), 0L) }
            server.route(ACCEPT) {
                accepted.set(true)
                Reply.Message(ContractsAcceptResponse.getDefaultInstance(), 0L)
            }
            setRecord(server)
            awaitNote("Nothing is left to settle.")

            composeRule.onNodeWithTag(ACCEPT_TAG).assertTextEquals("Accept v1").performClick()

            awaitNote("Accepted, and frozen at v1")
            val accepts = server.requests.filter { it.rawPath == ACCEPT }
            assertEquals(1, accepts.size)
            assertEquals(ID, ContractsAcceptRequest.parseFrom(accepts.single().body).id)
            assertEquals("", ContractsAcceptRequest.parseFrom(accepts.single().body).words)
            assertEquals(3, server.requests.count { it.rawPath == GET })
        }
    }

    @Test
    fun anAcceptThatFindsANewerVersionAcceptsNothingAndReadsIt() {
        FakeOrreryServer().use { server ->
            val reads = AtomicInteger(0)
            server.route(GET) { Reply.Message(if (reads.getAndIncrement() == 0) get(version(1)) else get(version(1), version(2)), 0L) }
            setRecord(server)
            awaitNote("Nothing is left to settle.")

            composeRule.onNodeWithTag(ACCEPT_TAG).performClick()

            awaitNote("v2 arrived while you were reading v1. Nothing was accepted.")
            assertEquals(0, server.requests.count { it.rawPath == ACCEPT })
            composeRule.onNodeWithTag(CONTRACT_OLDER_TAG).assertExists()
            composeRule.onNodeWithTag(READ_NEWER_TAG).assertTextEquals("Read v2").performClick()
            awaitNote("Nothing is left to settle.")
            composeRule.onNodeWithTag(ACCEPT_TAG).assertTextEquals("Accept v2")
        }
    }

    @Test
    fun aRefusedSetAsideKeepsAcceptClosedWhileThingsAreLeft() {
        FakeOrreryServer().use { server ->
            server.respond(GET, get(version(1, body(additions = 1)), left = listOf("addition" to "A1")))
            server.fail(SET_ASIDE, Code.FAILED_PRECONDITION, "the contract is being revised")
            setRecord(server)
            awaitNote("1 left: 1 added row (A1).")
            composeRule.onNodeWithTag(SET_ASIDE_TAG).performClick()
            composeRule.onNodeWithTag(SET_ASIDE_WORDS_TAG).performTextInput("not now")

            // The sheet slides up as it opens, so its controls are pressed through their click action.
            composeRule.onNodeWithTag(SET_ASIDE_CONFIRM_TAG).performSemanticsAction(SemanticsActions.OnClick)

            composeRule.awaitUntil("the refusal is drawn") {
                composeRule.onAllNodes(hasTestTag(ACCEPT_BAR_ERROR_TAG)).fetchSemanticsNodes().isNotEmpty()
            }
            composeRule.onNodeWithTag(ACCEPT_BAR_ERROR_TAG)
                .assertTextEquals("Not set aside: the contract is being revised. Nothing changed.")
            composeRule.onNodeWithTag(SET_ASIDE_KEEP_TAG).performSemanticsAction(SemanticsActions.OnClick)
            awaitNote("1 left: 1 added row (A1).")
            composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled()
        }
    }

    @Test
    fun theUnshownStepsAreMarkedByTheServersRefsOnceTheirSectionIsOnScreen() {
        FakeOrreryServer().use { server ->
            val marked = AtomicReference(false)
            server.route(GET) {
                val read = get(version(1, body(steps = 2)), left = if (marked.get()) emptyList() else listOf("not_shown" to "S1", "not_shown" to "S2"))
                Reply.Message(
                    if (marked.get()) {
                        read.toBuilder()
                            .addShown(ContractShown.newBuilder().setVersion(1).setRow("S1"))
                            .addShown(ContractShown.newBuilder().setVersion(1).setRow("S2"))
                            .build()
                    } else {
                        read
                    },
                    0L,
                )
            }
            server.route(SHOWN) {
                marked.set(true)
                Reply.Message(ContractsShownResponse.newBuilder().addRows("S1").addRows("S2").build(), 0L)
            }
            setRecord(server, height = 320)
            awaitNote("read “can’t be undone”")
            assertEquals(0, server.requests.count { it.rawPath == SHOWN })

            composeRule.onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(hasTestTag(CONTRACT_ROW_TAG_PREFIX + "S2"))

            awaitNote("Nothing is left to settle.")
            val marks = server.requests.filter { it.rawPath == SHOWN }
            assertEquals(1, marks.size)
            val request = ContractsShownRequest.parseFrom(marks.single().body)
            assertEquals(1L, request.version)
            assertEquals(listOf("S1", "S2"), request.rowsList)
            composeRule.onNodeWithTag(STEPS_READ_TAG, useUnmergedTree = true).assertTextEquals("you read this")
        }
    }

    @Test
    fun aRefusedKeepIsDrawnInItsAdditionsRow() {
        FakeOrreryServer().use { server ->
            server.respond(GET, get(version(1, body(additions = 1)), left = listOf("addition" to "A1")))
            server.fail(KEEP, Code.FAILED_PRECONDITION, "the version is not the newest")
            setRecord(server)
            awaitTag(ADDITION_KEEP_TAG_PREFIX + "A1")

            composeRule.onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(hasTestTag(ADDITION_KEEP_TAG_PREFIX + "A1"))
            composeRule.onNodeWithTag(ADDITION_KEEP_TAG_PREFIX + "A1").performClick()

            composeRule.awaitUntil("the refusal is in the row") {
                composeRule.onAllNodes(hasText("the version is not the newest"), useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
            }
            assertEquals(1, server.requests.count { it.rawPath == KEEP })
        }
    }

    @Test
    fun anAcceptedDecisionIsAnsweredThroughContractsAnswerAndDrawsSettled() {
        FakeOrreryServer().use { server ->
            val answered = AtomicReference(false)
            val inbox = FakeInbox(server)
            inbox.answerSends { message ->
                answered.set(true)
                deliveredReceipt(message)
            }
            server.route(GET) { Reply.Message(if (answered.get()) get(decided(2, "The next two days")) else get(decided(1, "")), 0L) }
            setRecord(server, height = 800)
            awaitTag(DECISION_ACCEPT_TAG_PREFIX + "D1")

            composeRule.onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(hasTestTag(DECISION_ACCEPT_TAG_PREFIX + "D1"))
            composeRule.onNodeWithTag(DECISION_ACCEPT_TAG_PREFIX + "D1").performClick()

            composeRule.awaitUntil("the decision is drawn settled") {
                composeRule.onAllNodes(hasTestTag(DECISION_BOX_TAG_PREFIX + "D1"), useUnmergedTree = true).fetchSemanticsNodes().isEmpty()
            }
            val answers = inbox.sent.map { it.contractAnswer }
            assertEquals(listOf(Triple(ID, "D1", true)), answers.map { Triple(it.id, it.decision, it.accept) })
            assertEquals("", answers.single().answer)
        }
    }

    @Test
    fun aRefusedDecisionAnswerIsDrawnInItsBlock() {
        FakeOrreryServer().use { server ->
            server.respond(GET, get(decided(1, "")))
            val inbox = FakeInbox(server)
            inbox.answerSends { message -> failedReceipt(message, "D1 is answered.") }
            setRecord(server, height = 800)
            awaitTag(CONTRACT_OPTION_TAG_PREFIX + "D1:0")

            composeRule.onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(hasTestTag(CONTRACT_OPTION_TAG_PREFIX + "D1:0"))
            composeRule.onNodeWithTag(CONTRACT_OPTION_TAG_PREFIX + "D1:0").performClick()

            awaitTag(DECISION_REFUSAL_TAG_PREFIX + "D1")
            composeRule.onNodeWithTag(DECISION_REFUSAL_TAG_PREFIX + "D1").assertTextEquals("Not answered: D1 is answered. Nothing changed.")
            val answers = inbox.sent.map { it.contractAnswer }
            assertEquals(listOf("Every change" to false), answers.map { it.answer to it.accept })
        }
    }
}
