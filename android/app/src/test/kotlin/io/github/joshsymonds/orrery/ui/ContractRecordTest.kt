package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.height
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.unit.dp
import com.connectrpc.Code
import com.google.protobuf.ByteString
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
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsShownRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsShownResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryChange
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryDecideRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryDecideResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryDecision
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryPlan
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryProof
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryRecord
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryRequirement
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryVerdict
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicAddition
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicContract
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicReleaseStep
import io.github.joshsymonds.orrery.gen.orrery.v1.EvidenceArtifactRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EvidenceArtifactResponse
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
        const val DELIVERY = "/orrery.v1.Delivery/Get"
        const val ACCEPT = "/orrery.v1.Delivery/Decide"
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

    private fun delivery(version: Long = 1) = DeliveryRecord.newBuilder()
        .setContract(ID).setDesign("alerts").setVersion(version).setState("proposed")
        .setPlan(
            DeliveryPlan.newBuilder().setVersion(version).setRevision(7).setReason("Split by repository")
                .addChanges(DeliveryChange.newBuilder().setId("agent").setTitle("Collect").addOwns("R8"))
                .addChanges(DeliveryChange.newBuilder().setId("phone").setTitle("Display").addContributes("R8")),
        )
        .build()

    private fun setRecord(server: FakeOrreryServer, height: Int = 0, ways: RecordWays = RecordWays(onTalk = {})) {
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
                    ways = ways,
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

    // A cumulative proposal can span multiple screens. Put the actual control in the middle of the
    // scrollable page, clear of the fixed footer, before injecting the pointer tap.
    private fun pressDelivery(matcher: SemanticsMatcher) {
        val page = composeRule.onNodeWithTag(CONTRACT_PAGE_TAG)
        val target = composeRule.onNode(matcher).performScrollTo()
        val viewport = page.fetchSemanticsNode().boundsInRoot
        val node = target.fetchSemanticsNode()
        val distance = node.positionInRoot.y + node.size.height / 2f - viewport.center.y
        page.performSemanticsAction(SemanticsActions.ScrollBy) { scroll -> scroll(0f, distance) }
        target.assertIsDisplayed().assertIsEnabled().performClick()
    }

    private fun awaitNote(text: String) {
        composeRule.awaitUntil("the bar says $text") {
            composeRule.onAllNodes(hasTestTag(ACCEPT_BAR_NOTE_TAG) and hasText(text, substring = true)).fetchSemanticsNodes().isNotEmpty()
        }
    }

    @Test
    fun acceptRereadsAndBeginsExactlyTheDisplayedAgreementAndPlanOnce() {
        FakeOrreryServer().use { server ->
            val accepted = AtomicReference(false)
            server.route(GET) { Reply.Message(if (accepted.get()) get(version(1), state = "accepted") else get(version(1)), 0L) }
            val active = delivery().toBuilder().setOwnerVersion(1).setAcceptedPlan(7).setState("active").build()
            server.route(DELIVERY) { Reply.Message(DeliveryGetResponse.newBuilder().setRecord(if (accepted.get()) active else delivery()).build(), 0L) }
            server.route(ACCEPT) {
                accepted.set(true)
                Reply.Message(DeliveryDecideResponse.newBuilder().setRecord(active).build(), 0L)
            }
            setRecord(server)
            awaitNote("Nothing is left to settle.")

            composeRule.onNodeWithTag("delivery-begin-scope").assertTextEquals(
                "Accept covers all of agreement v1 and Plan 7. It starts 2 Changes in dependency order.",
            )
            composeRule.onNodeWithTag(ACCEPT_TAG).assertTextEquals("Accept v1 and start Plan 7").performClick()

            awaitNote("Agreement v1 · Plan 7 · active")
            val accepts = server.requests.filter { it.rawPath == ACCEPT }
            assertEquals(1, accepts.size)
            val request = DeliveryDecideRequest.parseFrom(accepts.single().body)
            assertEquals(ID, request.contract)
            assertEquals("begin", request.action)
            assertEquals(1L, request.version)
            assertEquals(7L, request.plan)
            assertEquals("", request.quote)
            assertEquals(0, server.requests.count { it.rawPath == "/orrery.v1.Contracts/Accept" })
            assertEquals(3, server.requests.count { it.rawPath == GET })
        }
    }

    @Test
    fun anAcceptThatFindsANewerVersionAcceptsNothingAndReadsIt() {
        FakeOrreryServer().use { server ->
            val reads = AtomicInteger(0)
            server.route(DELIVERY) { Reply.Message(DeliveryGetResponse.newBuilder().setRecord(delivery(reads.get().toLong())).build(), 0L) }
            server.route(GET) { Reply.Message(if (reads.getAndIncrement() == 0) get(version(1)) else get(version(1), version(2)), 0L) }
            setRecord(server)
            awaitNote("Nothing is left to settle.")

            composeRule.onNodeWithTag(ACCEPT_TAG).performClick()

            awaitNote("v2 arrived while you were reading v1. Nothing was accepted.")
            assertEquals(0, server.requests.count { it.rawPath == ACCEPT })
            composeRule.onNodeWithTag(CONTRACT_OLDER_TAG).assertExists()
            composeRule.onNodeWithTag(READ_NEWER_TAG).assertTextEquals("Read v2").performClick()
            awaitNote("Nothing is left to settle.")
            composeRule.onNodeWithTag(ACCEPT_TAG).assertTextEquals("Accept v2 and start Plan 7")
        }
    }

    @Test
    fun changeDoorResolvesTheActualAgreementEvenWhenTheIdsDiffer() {
        FakeOrreryServer().use { server ->
            val opened = AtomicReference("")
            server.respond(DELIVERY, DeliveryGetResponse.newBuilder().setRecord(delivery()).build())
            val client = OrreryClient(server.baseUrl)
            composeRule.setContent {
                MaterialTheme {
                    ContractScreen(client, "phone", {}, {}, onOpenContract = opened::set)
                }
            }
            composeRule.awaitUntil("resolve the parent") { opened.get() == ID }
            val request = DeliveryGetRequest.parseFrom(server.requests.single { it.rawPath == DELIVERY }.body)
            assertEquals("phone", request.change)
            assertEquals("", request.contract)
        }
    }

    @Test
    fun noPlanMeansNoStart() {
        FakeOrreryServer().use { server ->
            server.respond(GET, get(version(1)))
            server.respond(DELIVERY, DeliveryGetResponse.newBuilder().setRecord(delivery().toBuilder().clearPlan()).build())
            setRecord(server)
            awaitNote("Waiting for a Plan")
            composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled()
            server.respond(DELIVERY, DeliveryGetResponse.newBuilder().setRecord(delivery()).build())
            composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).performClick()
            awaitNote("Nothing is left to settle.")
            composeRule.onNodeWithTag(ACCEPT_TAG).assertTextEquals("Accept v1 and start Plan 7")
            assertEquals(0, server.requests.count { it.rawPath == ACCEPT })
        }
    }

    @Test
    fun beginNamesOnlyExceptionsTheOwnerExplicitlySelected() {
        FakeOrreryServer().use { server ->
            val open = delivery().toBuilder()
                .addOpenItems(ContractLeft.newBuilder().setKind("discovery").setRef("discovery").setText("No counted discovery"))
                .addOpenItems(ContractLeft.newBuilder().setKind("item").setRef("F3").setText("Offline clients may miss alerts"))
                .addOpenItems(ContractLeft.newBuilder().setKind("question").setRef("Q4").setText("What about weekends?"))
                .build()
            server.respond(GET, get(version(1), left = listOf("question" to "Q4")))
            server.respond(DELIVERY, DeliveryGetResponse.newBuilder().setRecord(open).build())
            server.respond(ACCEPT, DeliveryDecideResponse.newBuilder().setRecord(open).build())
            setRecord(server)
            awaitTag("delivery-open:Q4")
            fun toggle(ref: String) {
                composeRule.onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(hasTestTag("delivery-open:$ref"))
                composeRule.onNodeWithTag("delivery-open:$ref").performClick()
            }
            composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled()
            toggle("Q4")
            toggle("F3")
            composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled()
            toggle("discovery")
            composeRule.onNodeWithTag(ACCEPT_TAG).assertIsEnabled()
            toggle("F3")
            composeRule.onNodeWithTag(ACCEPT_TAG).assertIsNotEnabled()
            assertEquals(0, server.requests.count { it.rawPath == ACCEPT })
            toggle("F3")
            composeRule.onNodeWithTag(ACCEPT_TAG).performClick()
            composeRule.awaitUntil("Begin sent with exceptions") { server.requests.any { it.rawPath == ACCEPT } }
            val request = DeliveryDecideRequest.parseFrom(server.requests.single { it.rawPath == ACCEPT }.body)
            assertEquals("begin", request.action)
            assertEquals(listOf("discovery", "F3", "Q4"), request.acceptingList)
        }
    }

    @Test
    fun stalePlanRefusalRefreshesWithoutStartingItsReplacement() {
        FakeOrreryServer().use { server ->
            val initial = delivery()
            val newer = initial.toBuilder().setPlan(initial.plan.toBuilder().setRevision(8)).build()
            val reads = AtomicInteger(0)
            server.respond(GET, get(version(1)))
            server.route(DELIVERY) {
                val record = if (reads.getAndIncrement() == 0) initial else newer
                Reply.Message(DeliveryGetResponse.newBuilder().setRecord(record).build(), 0L)
            }
            server.fail(ACCEPT, Code.ABORTED, "Plan moved")
            setRecord(server)
            awaitNote("Nothing is left to settle.")
            composeRule.onNodeWithTag(ACCEPT_TAG).performClick()
            composeRule.awaitUntil("new plan drawn") {
                composeRule.onAllNodes(hasText("Accept v1 and start Plan 8")).fetchSemanticsNodes().isNotEmpty()
            }
            composeRule.onNodeWithTag(ACCEPT_BAR_ERROR_TAG).assertTextEquals("Decision not confirmed: Plan moved")
            assertEquals(7L, DeliveryDecideRequest.parseFrom(server.requests.single { it.rawPath == ACCEPT }.body).plan)
        }
    }

    @Test
    fun previousPlanLoadsOnDemandAndCannotReplaceTheCurrentPlan() {
        FakeOrreryServer().use { server ->
            val current = delivery().toBuilder().setState("active").setOwnerVersion(1).setAcceptedPlan(4)
                .addDecisions(DeliveryDecision.newBuilder().setAction("begin").setActor("owner").setVersion(1).setPlan(4)).build()
            val old = current.toBuilder().setPlan(current.plan.toBuilder().setRevision(4).setReason("Original plan")).build()
            server.respond(GET, get(version(1), state = "accepted"))
            server.route(DELIVERY) { request ->
                val lookup = DeliveryGetRequest.parseFrom(request.body)
                Reply.Message(DeliveryGetResponse.newBuilder().setRecord(if (lookup.plan == 4L) old else current).build(), 0L)
            }
            setRecord(server)
            awaitNote("Agreement v1 · Plan 7 · active")
            assertEquals(1, server.requests.count { it.rawPath == DELIVERY })
            composeRule.onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(hasText("Read Plan 4"))
            composeRule.onNode(hasText("Read Plan 4")).performClick()
            composeRule.awaitUntil("historical plan drawn") {
                composeRule.onAllNodes(hasText("Original plan")).fetchSemanticsNodes().isNotEmpty()
            }
            val request = DeliveryGetRequest.parseFrom(server.requests.last { it.rawPath == DELIVERY }.body)
            assertEquals(ID, request.contract)
            assertEquals(4L, request.plan)
            composeRule.onNodeWithTag(ACCEPT_BAR_NOTE_TAG).assertTextEquals("Agreement v1 · Plan 7 · active")
            assertEquals(0, server.requests.count { it.rawPath == ACCEPT })
        }
    }

    @Test
    fun judgmentsOnTheSamePlanOpenTheirOwnFrozenCitations() {
        FakeOrreryServer().use { server ->
            val decisions = listOf("first", "second").map { snapshot ->
                DeliveryDecision.newBuilder().setAction("judge").setActor("judge").setVersion(1).setPlan(7).setSnapshot(snapshot).build()
            }
            val active = delivery().toBuilder().setState("fulfilled").setAcceptedPlan(7).addAllDecisions(decisions).build()
            server.respond(GET, get(version(1), state = "accepted"))
            server.route(DELIVERY) { request ->
                val key = DeliveryGetRequest.parseFrom(request.body)
                val record = if (key.snapshot.isEmpty()) active else active.toBuilder().addRequirements(
                    DeliveryRequirement.newBuilder().setId("R8").setVerdict(DeliveryVerdict.newBuilder().addRuns("run-${key.snapshot}"))
                        .addEvidence(DeliveryProof.newBuilder().setRun("run-${key.snapshot}").setApplicable(true)),
                ).build()
                Reply.Message(DeliveryGetResponse.newBuilder().setRecord(record).build(), 0L)
            }
            setRecord(server)
            awaitTag("delivery-judgment:first")
            for (snapshot in listOf("first", "second")) {
                val tag = "delivery-judgment:$snapshot"
                composeRule.onNodeWithTag(CONTRACT_PAGE_TAG).performScrollToNode(hasTestTag(tag))
                composeRule.onNodeWithTag(tag).performClick()
                composeRule.awaitUntil("the exact frozen citation") {
                    composeRule.onAllNodes(hasText("Cited · run-$snapshot")).fetchSemanticsNodes().isNotEmpty()
                }
                val request = DeliveryGetRequest.parseFrom(server.requests.last { it.rawPath == DELIVERY }.body)
                assertEquals(snapshot, request.snapshot)
                assertEquals(7L, request.plan)
                assertEquals(1L, request.version)
            }
            assertEquals(0, server.requests.count { it.rawPath == ACCEPT })
        }
    }

    @Test
    fun aThreatWithoutAReplacementDoesNotOfferToApplyANewPlan() {
        FakeOrreryServer().use { server ->
            val threat = delivery().toBuilder().setState("awaiting_owner").setOwnerVersion(1).setAcceptedPlan(7).setPendingSeq(6)
                .addDecisions(DeliveryDecision.newBuilder().setActor("director").setAction("ask").setReason("Proceed despite the delay?"))
            server.respond(GET, get(version(1), state = "accepted"))
            server.respond(DELIVERY, DeliveryGetResponse.newBuilder().setRecord(threat).build())
            setRecord(server)
            awaitTag("delivery-accept")
            composeRule.onNodeWithTag("delivery-accept").assertTextEquals("Accept the stated risk")
            composeRule.onNodeWithTag("delivery-proposal-scope").assertTextEquals(
                "Your answer addresses only this risk. Neither answer changes the agreement or Plan.",
            )
        }
    }

    @Test
    fun aProspectivePlanNumberDoesNotAuthorizeAChangeOrCreateAnExecutionLink() {
        FakeOrreryServer().use { server ->
            val proposal = delivery().toBuilder().setPlan(
                delivery().plan.toBuilder().addChanges(
                    DeliveryChange.newBuilder().setId("tablet").setTitle("Display on tablet")
                        .setAuthorizedVersion(1).setAuthorizedPlan(7),
                ),
            )
            server.respond(GET, get(version(1)))
            server.respond(DELIVERY, DeliveryGetResponse.newBuilder().setRecord(proposal).build())
            setRecord(server, ways = RecordWays(onOpenEpic = { error("A proposal has no execution") }))
            awaitTag("delivery-begin-scope")
            composeRule.onNode(hasText("Change tablet · Display on tablet")).assertExists()
            composeRule.onNodeWithTag("delivery-change:tablet").assertDoesNotExist()
            composeRule.onNode(hasText("Authorized by", substring = true)).assertDoesNotExist()
        }
    }

    @Test
    fun aQuestionShowsItsReasonProofAndLinksAndRejectsOnlyThatProposal() {
        FakeOrreryServer().use { server ->
            val pending = delivery().toBuilder().setState("awaiting_owner").setPendingSeq(13)
                .setOwnerVersion(1).setAcceptedPlan(7).setPendingBody("Proposed scope")
                .setPlan(delivery().plan.toBuilder().setChanges(1, delivery().plan.getChanges(1).toBuilder()
                    .setPhase("released").setAuthorizedVersion(1).setAuthorizedPlan(7)))
                .setPendingPlan(delivery().plan.toBuilder().setRevision(8).addChanges(
                    DeliveryChange.newBuilder().setId("tablet").setAuthorizedVersion(2).setAuthorizedPlan(8),
                ))
                .addDecisions(DeliveryDecision.newBuilder().setActor("director").setAction("ask").setReason("Drops mobile alerts"))
                .addRequirements(
                    DeliveryRequirement.newBuilder().setId("R8").setClaim("Alert the office").setOwner("agent").addContributors("phone")
                        .setVerdict(DeliveryVerdict.newBuilder().setVerdict("fails").setReason("No mobile notification"))
                        .addEvidence(DeliveryProof.newBuilder().setChange("phone").setRun("run-5").setRevision("abc").setApplicable(true)),
                ).build()
            server.respond(GET, get(version(1), state = "accepted"))
            server.respond(DELIVERY, DeliveryGetResponse.newBuilder().setRecord(pending).build())
            server.respond(ACCEPT, DeliveryDecideResponse.newBuilder().setRecord(delivery()).build())
            val artifact = "/orrery.v1.Evidence/Artifact"
            server.respond(artifact, EvidenceArtifactResponse.newBuilder().setData(ByteString.copyFromUtf8("Signal received")).build())
            val opened = mutableListOf<String>()
            setRecord(server, ways = RecordWays(onOpenEpic = { opened.add(it) }, onOpenDesign = { opened.add("alerts") }))
            awaitTag("delivery-reject")
            composeRule.onNodeWithTag("delivery-question").assertTextEquals("Drops mobile alerts")
            composeRule.onNode(hasText("Authorized by v1 · Plan 7")).assertExists()
            composeRule.onNode(hasText("Authorized by v2 · Plan 8")).assertDoesNotExist()
            composeRule.onNodeWithTag("delivery-change:tablet").assertDoesNotExist()
            composeRule.onNodeWithTag("delivery-change:agent").assertDoesNotExist()
            composeRule.onNode(hasText("No mobile notification")).assertExists()
            composeRule.onNode(hasText("run-5", substring = true)).assertExists()
            pressDelivery(hasTestTag("delivery-design"))
            pressDelivery(hasTestTag("delivery-change:phone"))
            assertEquals(listOf("alerts", "phone"), opened)
            assertEquals(0, server.requests.count { it.rawPath == artifact })
            pressDelivery(hasText("Read evidence"))
            composeRule.awaitUntil("evidence by run id") {
                composeRule.onAllNodes(hasText("Signal received")).fetchSemanticsNodes().isNotEmpty()
            }
            assertEquals("run-5", EvidenceArtifactRequest.parseFrom(server.requests.single { it.rawPath == artifact }.body).run)
            pressDelivery(hasTestTag("delivery-reject"))
            composeRule.awaitUntil("the owner response") { server.requests.any { it.rawPath == ACCEPT } }
            val request = DeliveryDecideRequest.parseFrom(server.requests.single { it.rawPath == ACCEPT }.body)
            assertEquals("reject", request.action)
            assertEquals(13L, request.pendingSeq)
            assertEquals(7L, request.plan)
            assertEquals(1L, request.version)
            assertEquals(ID, DeliveryGetRequest.parseFrom(server.requests.first { it.rawPath == DELIVERY }.body).contract)
        }
    }

    @Test
    fun acceptingAnEscalationShowsOwnerAndEffectiveTermsAndSendsOnlyTheAnswer() {
        FakeOrreryServer().use { server ->
            val pending = delivery(2).toBuilder().setState("awaiting_owner").setPendingSeq(14)
                .setOwnerVersion(1).setAcceptedPlan(7)
                .setPendingPlan(delivery(3).plan.toBuilder().setRevision(8))
                .setOwnerBody("""{"requirements":[{"id":"R8","text":"Mobile"}],"releaseSteps":[{"undo":"Rollback"}]}""")
                .setBody("""{"requirements":[{"id":"R8","text":"Mobile and tablet"}],"releaseSteps":[{"undo":"Restore"}]}""")
                .setPendingBody("""{"requirements":[{"id":"R8","text":"Tablet only"}],"releaseSteps":[{"undo":"Cannot undo"}]}""")
                .addDecisions(DeliveryDecision.newBuilder().setAction("begin").setActor("owner").setVersion(1).setPlan(5))
                .addDecisions(DeliveryDecision.newBuilder().setAction("revise").setActor("director").setVersion(2).setPlan(6)
                    .setSession("session-2").addChangedRows("R8").setReason("Cover tablets too"))
                .addDecisions(DeliveryDecision.newBuilder().setAction("plan").setActor("orchestrator").setVersion(2).setPlan(7)
                    .setSession("session-3").setReason("Split the clients"))
                .addDecisions(DeliveryDecision.newBuilder().setAction("ask").setActor("director").setVersion(2).setPlan(7))
                .addDecisions(DeliveryDecision.newBuilder().setAction("accept").setActor("owner").setVersion(2).setPlan(7))
                .addDecisions(DeliveryDecision.newBuilder().setAction("ask").setActor("director").setReason("Drop mobile?"))
                .build()
            val revised = version(2).toBuilder().addChangedSections("releaseSteps").build()
            server.respond(GET, get(version(1), revised, state = "accepted"))
            server.respond(DELIVERY, DeliveryGetResponse.newBuilder().setRecord(pending).build())
            server.respond(ACCEPT, DeliveryDecideResponse.newBuilder().setRecord(delivery()).build())
            setRecord(server)
            awaitTag("delivery-accept")
            composeRule.onNode(hasText("Owner baseline · Mobile")).assertExists()
            composeRule.onNode(hasText("Current · Mobile and tablet")).assertExists()
            composeRule.onNode(hasText("Proposed · Tablet only")).assertExists()
            composeRule.onNode(hasText("Owner baseline · Rollback")).assertExists()
            composeRule.onNode(hasText("Current · Restore")).assertExists()
            composeRule.onNode(hasText("Proposed · Cannot undo")).assertExists()
            composeRule.onNodeWithTag("delivery-since:0").assertTextEquals("director · session-2 · revise · v2 · Plan 6 · R8, releaseSteps", "Cover tablets too")
            composeRule.onNodeWithTag("delivery-since:1").assertTextEquals("orchestrator · session-3 · plan · v2 · Plan 7", "Split the clients")
            composeRule.onNodeWithTag("delivery-proposal-scope").assertTextEquals(
                "Accept applies the entire proposed agreement and Plan, including changes since your v1 baseline. Reject leaves v2 and Plan 7 in effect.",
            )
            composeRule.onNodeWithTag("delivery-words").performScrollTo().assertIsDisplayed().performTextInput("Tablets only this year")
            pressDelivery(hasTestTag("delivery-accept"))
            composeRule.awaitUntil("the owner response") { server.requests.any { it.rawPath == ACCEPT } }
            val request = DeliveryDecideRequest.parseFrom(server.requests.single { it.rawPath == ACCEPT }.body)
            assertEquals("accept", request.action)
            assertEquals(14L, request.pendingSeq)
            assertEquals("Tablets only this year", request.quote)
            assertEquals("", request.body)
            assertEquals(false, request.hasProposed())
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
            server.respond(DELIVERY, DeliveryGetResponse.newBuilder().setRecord(delivery()).build())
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
