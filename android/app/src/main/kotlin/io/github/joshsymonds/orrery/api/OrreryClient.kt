package io.github.joshsymonds.orrery.api

import androidx.annotation.VisibleForTesting
import io.github.joshsymonds.orrery.gen.orrery.v1.TabsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.TabsSyncRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.TabsSyncResponse
import com.connectrpc.Code
import com.connectrpc.ConnectException
import com.connectrpc.ProtocolClientConfig
import com.connectrpc.ResponseMessage
import com.connectrpc.ServerOnlyStreamInterface
import com.connectrpc.extensions.GoogleJavaLiteProtobufStrategy
import com.connectrpc.impl.ProtocolClient
import com.connectrpc.okhttp.ConnectOkHttpClient
import com.connectrpc.protocols.NetworkProtocol
import io.github.joshsymonds.orrery.gen.orrery.v1.Account as AccountProto
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsAddRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsListRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsRemoveRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsRenameRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsSetDefaultRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.Alert as AlertProto
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertAck as AlertAckProto
import io.github.joshsymonds.orrery.gen.orrery.v1.AlertAckState as AlertAckStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.AnswerRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.BackgroundTask as BackgroundTaskProto
import io.github.joshsymonds.orrery.gen.orrery.v1.BlockingCall as BlockingCallProto
import io.github.joshsymonds.orrery.gen.orrery.v1.BringBackRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.Contract as ContractProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractDecision as ContractDecisionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractFailureRated as ContractFailureRatedProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractLeft as ContractLeftProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractRefusal as ContractRefusalProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractRequirementTask as ContractRequirementTaskProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractRequirementWork as ContractRequirementWorkProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractRowWrite as ContractRowWriteProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractShown as ContractShownProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractStateChange as ContractStateChangeProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractVersion as ContractVersionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractWorking as ContractWorkingProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsAcceptRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsAnswerRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsKeepRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsListRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsReopenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsSetAsideRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsShownRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsStrikeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ControlClient
import io.github.joshsymonds.orrery.gen.orrery.v1.ClientMessage as ClientMessageProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationAck as ConversationAckProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationContext as ConversationContextProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState as ConversationStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DeclineRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeviceKind
import io.github.joshsymonds.orrery.gen.orrery.v1.DevicesClient
import io.github.joshsymonds.orrery.gen.orrery.v1.DevicesRegisterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryClient
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryDecideRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DeliveryRecord
import io.github.joshsymonds.orrery.gen.orrery.v1.Design as DesignProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignApproach as DesignApproachProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignChoice as DesignChoiceProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignContract as DesignContractProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignDecision as DesignDecisionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignDelegation as DesignDelegationProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignDisposition as DesignDispositionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignDraft as DesignDraftProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignLedgerItem as DesignLedgerItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignLogLine as DesignLogLineProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignQuestion as DesignQuestionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStage as DesignStageProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignSteelmanReturn as DesignSteelmanReturnProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignStep as DesignStepProto
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsAnswerRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsContinueRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsDisposeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsListRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsSayRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EngineText as EngineTextProto
import io.github.joshsymonds.orrery.gen.orrery.v1.Epic as EpicProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicAddition as EpicAdditionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicAlternative as EpicAlternativeProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicBuildTask as EpicBuildTaskProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicContract as EpicContractProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicDecision as EpicDecisionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicFailure as EpicFailureProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicHistoryEntry as EpicHistoryEntryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicPremise as EpicPremiseProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicQuestion as EpicQuestionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicReleaseStep as EpicReleaseStepProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicRequirement as EpicRequirementProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicStep as EpicStepProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicStepCheck as EpicStepCheckProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicStepVerdict as EpicStepVerdictProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicTaskFinding as EpicTaskFindingProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicTaskReview as EpicTaskReviewProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicTell as EpicTellProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicTrigger as EpicTriggerProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicTurn as EpicTurnProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsAnswerRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsArchiveRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsCloseRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsContinueRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsHistoryRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsMoveRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsPauseRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsReleaseRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsResumeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsRetryRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsSeenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsStopRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsUnarchiveRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EventsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.EvidenceArtifact as EvidenceArtifactProto
import io.github.joshsymonds.orrery.gen.orrery.v1.EvidenceArtifactRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EvidenceClient
import io.github.joshsymonds.orrery.gen.orrery.v1.EvidenceRun as EvidenceRunProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostClient
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStat as HostStatProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession as HeadlessSessionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.OpenRequest as OpenRequestProto
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxAckRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxClient
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxListRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxSendRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxTakeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.InboxTakeResponse as InboxTakeResponseProto
import io.github.joshsymonds.orrery.gen.orrery.v1.InterruptRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ListRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.MarkSeenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.MessageReceipt as MessageReceiptProto
import io.github.joshsymonds.orrery.gen.orrery.v1.NotNowRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesClient
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesRenameRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PendingEvent as PendingEventProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PickerClient
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolHold as PoolHoldProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolHolder as PoolHolderProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolMemberStatus as PoolMemberStatusProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolStatus as PoolStatusProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolWaiter as PoolWaiterProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolsFreeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolsHoldRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PoolsStatusRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ProposeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PresenceClient
import io.github.joshsymonds.orrery.gen.orrery.v1.PresenceReportRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ProofsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.ProofsGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ProofsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PullQueuedRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PushClient
import io.github.joshsymonds.orrery.gen.orrery.v1.QueuedMessage as QueuedMessageProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
import io.github.joshsymonds.orrery.gen.orrery.v1.RecordMaker as RecordMakerProto
import io.github.joshsymonds.orrery.gen.orrery.v1.RegisterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.RenameRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ResumeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.RouteContext as RouteContextProto
import io.github.joshsymonds.orrery.gen.orrery.v1.RouteRegistry as RouteRegistryProto
import io.github.joshsymonds.orrery.gen.orrery.v1.RouteSeat as RouteSeatProto
import io.github.joshsymonds.orrery.gen.orrery.v1.RoutesClient
import io.github.joshsymonds.orrery.gen.orrery.v1.RoutesGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SayRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SeenRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SendKeysRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsOlderRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SendTextRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StartRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StepFacts as StepFactsProto
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsHoldRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsNudgeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsStopRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StopRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UnregisterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageAccountSnapshot
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageClient
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageEpicSession as UsageEpicSessionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageEpicTotalsRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageReading as UsageReadingProto
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageReadingsRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSeatSpend as UsageSeatSpendProto
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSessionTotal as UsageSessionTotalProto
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSessionTotalsRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSpendRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.WaitingMessage
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.WithdrawRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchConversationRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.WatchConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.OlderRequest
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import okhttp3.EventListener
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONException
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.net.MalformedURLException
import java.util.UUID
import java.util.concurrent.TimeUnit
import javax.net.SocketFactory
import kotlin.time.Duration
import kotlin.time.Duration.Companion.milliseconds

private const val TIMEOUT_MS = 10_000
private const val CLIENT_HEADER = "orrery-android"
private val CLIENT_HEADERS: Map<String, List<String>> = mapOf("X-Orrery-Client" to listOf(CLIENT_HEADER))

/** The header that names the device a request is from, by the id the device minted. A client that names no device sends none. */
private const val DEVICE_HEADER = "X-Orrery-Device"

/** The Connect code that refuses a call as unregistered: the device it names is not registered, so the client registers it once. */
private val UNREGISTERED = Code.UNAUTHENTICATED

/** The choice an answer to a question names when the owner types the answer rather than picking a declared option. */
private const val CHOICE_OTHER = "other"

/** The answers to a list call (ListHeadless, Sessions.List) that mean the server has no such rows to list. */
private val ABSENT_LIST = setOf(Code.UNAVAILABLE, Code.UNIMPLEMENTED, Code.NOT_FOUND)

/**
 * The answers to Contracts.List that mean the server has no contracts to list. Unavailable is not among them: a
 * failed call keeps what the caller showed, so it throws.
 */
private val CONTRACTS_ABSENT = setOf(Code.UNIMPLEMENTED, Code.NOT_FOUND)

/** The answers to a move or a continue that mean no answer came back, so the write may or may not have landed. */
private val STEER_NO_ANSWER = setOf(Code.UNAVAILABLE, Code.DEADLINE_EXCEEDED, Code.UNKNOWN)

/** The answers to an accept, set aside or reopen that mean the server refused it, with its reason. */
private val CONTRACT_REFUSED = setOf(
    Code.FAILED_PRECONDITION,
    Code.INVALID_ARGUMENT,
    Code.ABORTED,
    Code.PERMISSION_DENIED,
    Code.NOT_FOUND,
)

/** The answers to a design's answer that mean the server refused it, with its reason: the codes its stage refuses with. */
private val DESIGN_REFUSED = setOf(
    Code.FAILED_PRECONDITION,
    Code.INVALID_ARGUMENT,
    Code.PERMISSION_DENIED,
    Code.NOT_FOUND,
)

/** The kind of a design question's thread line that the owner's words are logged as, as the stage logs them. */
private const val SAID_LINE = "said"

/** The provider every account added from the phone is with. */
private const val LLM_PROVIDER = "anthropic"

/** The answers to an account or route write that mean the server refused it, with its reason. */
private val LLM_REFUSED = setOf(Code.INVALID_ARGUMENT, Code.NOT_FOUND, Code.FAILED_PRECONDITION)

data class Pane(
    val id: String,
    val host: String,
    val session: String,
    val window: Int,
    val pane: Int,
    val cwd: String,
    val command: String,
    val state: String,
    val summary: String,
    val label: String,
    val changed: Long,
    val seen: Long,
    val question: String,
    val questionHash: String,
    val tool: String = "",
    /** Unix seconds of the pane's newest reply or question; 0 when the server predates the key. */
    val newestReply: Long = 0L,
    /** Unix seconds the pane's last turn ended; 0 when unknown or when the server predates the key. */
    val lastTurnEnd: Long = 0L,
    /** True for a headless session, whose [id] is the session's id; false for a tmux pane. */
    val headless: Boolean = false,
    /** The pane's @orrery_id option, the id its session carries; "" when unset. A headless session's is its [id]. */
    val orreryId: String = "",
    /** True while a headless session is archived, by its own flag; a tmux pane's flag comes from Sessions.List. */
    val archived: Boolean = false,
    /** True while the owner has put this question off and not brought it back. */
    val putOff: Boolean = false,
    /**
     * Serve's ended flag for the pane's tracked session: the conversation ended and the owner has not unarchived it since.
     */
    val ended: Boolean = false,
    /** Unix seconds the pane's tracked session ended, from serve's ended_at; 0 when it has not ended or is unknown. */
    val endedAt: Long = 0L,
    /** Unix seconds the conversation started, from its tracked session or a headless session; 0 when unknown. */
    val started: Long = 0L,
    /** True when claude runs in the pane and no Claude session is bound to it. */
    val unbound: Boolean = false,
    /** The pane's @orrery_claude_session option, the Claude session bound to it; "" when unset. */
    val claudeSession: String = "",
    /** True when the pane's host did not answer within its bound, so the pane is listed from its stored row alone. */
    val unreachable: Boolean = false,
    /** The conversation's stored summary of what it is about and where it stands, at most two lines; "" when it has none. */
    val conversationSummary: String = "",
    /** The row's context figure, read from its transcript; null when none was read, or from an older server. */
    val context: ConversationContext? = null,
    /** A headless session's harness and native model, empty when unknown. */
    val harness: String = "",
    val model: String = "",
)

/**
 * One tracked session's marks from Sessions.List: its [id], whether the owner archived it, whether its conversation ended
 * and when, when the conversation [started], 0 when unknown, its stored [conversationSummary], "" when it has none, and
 * its row's [context] figure, null when none was read.
 */
data class SessionMark(
    val id: String,
    val archived: Boolean,
    val ended: Boolean,
    val endedAt: Long,
    val started: Long,
    val conversationSummary: String,
    val context: ConversationContext? = null,
)

/** One Sessions.List answer: every tracked session's [marks], and the newest event [seq] the sessions reflect. */
class SessionList(val marks: List<SessionMark>, val seq: Long)

data class PaneTool(val id: String, val name: String, val input: String, val start: Long)

fun Pane.currentTool(): PaneTool? {
    if (tool.isEmpty()) return null
    val json = try {
        JSONObject(tool)
    } catch (e: JSONException) {
        return null
    }
    return PaneTool(
        id = json.optString("id", ""),
        name = json.optString("name", ""),
        input = json.optString("input", ""),
        start = json.optLong("start", 0L),
    )
}

data class ConversationItem(
    val kind: String,
    val time: Long,
    val text: String,
    val tool: String,
    val input: String,
    val id: String,
    val error: Boolean,
    /** A `notice` item's sort (`compaction`, `task`, `teammate`, `interrupted`); "" on other kinds. */
    val notice: String = "",
    /** A `compaction` item's trigger (`auto` or `manual`); "" when its boundary was not read, on other kinds, or from an older server. */
    val trigger: String = "",
    /** A `compaction` item's context tokens before it compacted; 0 when its boundary was not read, on other kinds, or from an older server. */
    val tokens: Long = 0L,
    /** A `prompt` item's client-chosen prompt id, which a headless session's queue names; "" on other kinds or when the prompt has none. */
    val promptId: String = "",
    /** The id of the contract a `tool` item's call writes; "" when the item names none, on other kinds, or from an older server. */
    val contract: String = "",
    /** Who sent a `prompt` item's prompt (`brief`, `engine`, `owner` or `event`); "" on other kinds or when the prompt was stored without a sender. */
    val sender: String = "",
    /** The check round a send-back returns on a `prompt` item; 0 on other kinds or when the item is not a send-back. */
    val round: Int = 0,
    /** The id of the epic a `tool` item's change_create call creates; "" when the item names none, on other kinds, or from an older server. */
    val epic: String = "",
    /** The facts of a step's end; null when the item carries none, on other kinds, or from an older server. */
    val stepFacts: StepFacts? = null,
    /** The lines a `result` item's successful file edit added; 0 otherwise, or from an older server. */
    val added: Long = 0L,
    /** The lines a `result` item's successful file edit removed; 0 otherwise, or from an older server. */
    val removed: Long = 0L,
    /** The X-Orrery-Client of a `prompt` item's prompt, such as orrery-android; "" on other kinds, when none was recorded, or from an older server. */
    val client: String = "",
    /** The id of the design a `design` item's stage record belongs to; "" on other kinds or when the item carries none. */
    val design: String = "",
    /** What a `design` item's stage record says was done; "" on other kinds or when the item carries none. */
    val designWhat: String = "",
    /** The ids a `design` item's stage record touched; empty on other kinds or when the item carries none. */
    val designIds: List<String> = emptyList(),
    /**
     * The tool use id of the sub-agent call a `tool` or `result` item belongs to; "" for the conversation's own lines, or
     * from an older server.
     */
    val parent: String = "",
    /** The id of the ClientMessage that sent a `prompt` item, or "" on other kinds, when none was sent, or from an older server. */
    val message: String = "",
    /** The counted seconds of a `blocked` item's longest call; 0 on other kinds or from an older server. */
    val seconds: Long = 0L,
    /**
     * The wall seconds of a `blocked` item's turn in which a main-conversation call was open; 0 on other kinds or from an
     * older server.
     */
    val blockedSeconds: Long = 0L,
    /** Original invocation when [input] was clipped or flattened. */
    val command: String = "",
)

/**
 * The facts of a step's end: its loop [rounds] (0 when the step never returned), the [seconds] it ran, and whether its
 * changed lines were [counted]. [files], [added] and [removed] are set only when [counted].
 */
data class StepFacts(
    val rounds: Int,
    val seconds: Long,
    val counted: Boolean,
    val files: Long,
    val added: Long,
    val removed: Long,
)

/** A message Claude Code's queue holds for the pane. [canceled] is true when Claude Code cleared it on cancel. */
data class WaitingItem(val text: String, val time: Long, val canceled: Boolean)

/** An owner message a headless session has not started to Claude: its [state] and what it [waits] on. */
data class QueuedItem(val promptId: String, val text: String, val state: String, val waits: String)

/** A caller event held for a headless session, with what it [waits] on: speak, request or free. */
data class PendingItem(val id: String, val kind: String, val waits: String)

/** A conversation's context usage: [tokens] in use out of a [window] of tokens. */
data class ConversationContext(val tokens: Long, val window: Long)

/**
 * A background task a conversation reported: a headless session from its events, a pane from its transcript. [type] is
 * "agent", "shell", or "step" for a step of one of its designs' stages; [status] is "running", "done", "failed" or
 * "stopped". [activity] is its latest activity, [subagentType] the sub-agent an agent task runs, and [started] and [ended]
 * are unix seconds, [ended] 0 while it runs. [design] is the id of the design a step runs for, "" for any other task.
 */
data class BackgroundTask(
    val id: String,
    val type: String,
    val status: String,
    val description: String,
    val toolUseId: String = "",
    val subagentType: String = "",
    val activity: String = "",
    val started: Long = 0L,
    val ended: Long = 0L,
    val design: String = "",
)

/**
 * [goal] is the pane's active Claude Code goal, or "" when there is none. [waiting] is the
 * queued messages, oldest first, or empty when there are none. [context] is the pane's
 * context usage, or null when the server predates it. [background] is the background tasks
 * the conversation reported, a headless session's or a pane's, or empty when there are none.
 */
data class Conversation(
    val origin: String,
    val items: List<ConversationItem>,
    val goal: String = "",
    val waiting: List<WaitingItem> = emptyList(),
    val context: ConversationContext? = null,
    val background: List<BackgroundTask> = emptyList(),
)

/**
 * One conversation as a WatchConversation stream gives it. [state] is null when the message carried no state, and
 * [context] and [pane] are null when the state did not. [request] is the open request of a headless session, and
 * null when none is open or the stream is a pane's. [interrupting] is true while the owner's interrupt is recorded and
 * the session still works, and [interruptingSince] and [turnSince] are unix seconds, 0 when unknown. [pending] are the
 * caller events held for the session, oldest first. [background] is the background tasks the conversation reported, a
 * headless session's from its events and a pane's from its transcript, and empty when none are reported. [blocking] is the
 * main-conversation call the headless session noticed as long and that is still open, or null when none is; pane streams
 * never set it.
 */
data class ConversationState(
    val origin: String,
    val goal: String,
    val waiting: List<WaitingItem>,
    val context: ConversationContext?,
    val pane: Pane?,
    val request: SessionRequest? = null,
    val interrupting: Boolean = false,
    val interruptingSince: Long = 0L,
    val turnSince: Long = 0L,
    val pending: List<PendingItem> = emptyList(),
    val background: List<BackgroundTask> = emptyList(),
    val blocking: BlockingCall? = null,
)

/**
 * A main-conversation call that blocks a headless session's conversation while it is open: its [toolUseId], its [tool]
 * name, its [label] (what it runs or reads), the unix seconds it [start]ed, and its counted [seconds], request-waiting time
 * excluded.
 */
data class BlockingCall(
    val toolUseId: String,
    val tool: String,
    val label: String,
    val start: Long,
    val seconds: Long,
)

/**
 * The request a headless session waits on. [options] are the answers the phone may send, and may be empty. [putOff] is
 * true when the owner has put the request off.
 */
data class SessionRequest(
    val id: String,
    val kind: String,
    val question: String,
    val options: List<String>,
    val putOff: Boolean = false,
)

/**
 * The text so far of one unfinished content block of a headless session. [parentToolUseId] is "" for the main
 * conversation.
 */
data class UnfinishedText(
    val messageId: String,
    val index: Int,
    val parentToolUseId: String,
    val kind: String,
    val text: String,
)

/**
 * One step of a WatchConversation stream: the [items] after [seq] in [transcript]. A [reset] delta replaces what the
 * client holds. [oldest] is the seq of the oldest item a reset carries, which the older pages are asked back from; it is
 * 0 on a delta that is not a reset, and on a reset with no items. [unfinished] is the text so far of each unfinished
 * block of a headless session, and empty on a pane stream. [queued] is the whole queue of owner messages a headless
 * session holds, and empty on a pane stream.
 */
data class ConversationDelta(
    val transcript: String,
    val seq: Long,
    val reset: Boolean,
    val items: List<ConversationItem>,
    val state: ConversationState?,
    val unfinished: List<UnfinishedText> = emptyList(),
    val queued: List<QueuedItem> = emptyList(),
    val oldest: Long = 0L,
)

/**
 * One page of a pane or headless session's main-thread items, older than the seq a request gave, oldest first. [oldest] is the
 * seq of the page's oldest item, 0 when it holds none; [more] is whether items older than the page remain.
 */
data class SessionOlderPage(val items: List<ConversationItem>, val oldest: Long, val more: Boolean)

data class HostStat(val label: String, val value: String, val percent: Double?, val level: String)

/**
 * One host's status from the host status: its [name], its load and memory percents, and whether its agent answered.
 * [heard] is the unix seconds the host was last heard from, 0 when never. [inboxQueued] is the number of its untaken
 * inbox items, [inboxOldestAge] the seconds since the oldest of them was queued, and [waiting] whether it holds any.
 * [stats] are the host's status command stats from its newest Health, empty when [statsUnread] says why; [statsUnread]
 * is "" when the stats were read.
 */
data class HostEntry(
    val name: String,
    val loadPercent: Double,
    val memoryPercent: Double,
    val reachable: Boolean,
    val heard: Long = 0L,
    val inboxQueued: Int = 0,
    val inboxOldestAge: Long = 0L,
    val waiting: Boolean = false,
    val stats: List<HostStat> = emptyList(),
    val statsUnread: String = "",
    val folders: List<String> = emptyList(),
)

/**
 * The serving host's [host] and [stats], and its [hosts] status in serve's order: the controller first, then each host.
 */
data class HostStatus(val host: String, val stats: List<HostStat>, val hosts: List<HostEntry> = emptyList())

/**
 * Whether [host] is reachable by [hosts]: false only when an entry named [host] is not reachable. A host the list does
 * not name, or an empty list, is reachable.
 */
fun reachableOf(hosts: List<HostEntry>, host: String): Boolean = hosts.none { it.name == host && !it.reachable }

/** The grant that holds a pool member: its [project], its [command] (empty when the client sent none), and when it was granted. */
data class Holder(val project: String, val command: List<String>, val since: Long, val stopping: Boolean)

/** One member of a pool. [holder] is null when no grant holds it, and [heldSince] is 0 when it is not held. */
data class PoolMember(val name: String, val state: String, val holder: Holder?, val heldSince: Long)

/** One request waiting for a pool, at [position] in line. */
data class Waiter(val position: Int, val project: String, val command: List<String>, val count: Int, val since: Long)

/**
 * A pool in use on [host]: its [cap], its [members], and the requests [waiters] for it in queue order. The pools of two
 * hosts are two pools, each with its own members, even when they share a name and member names.
 */
data class Pool(
    val name: String,
    val host: String,
    val cap: Int,
    val members: List<PoolMember>,
    val waiters: List<Waiter>,
)

/** An owner hold on [member] of [host]'s pools, placed at [since]. */
data class Hold(val member: String, val host: String, val since: Long)

/** The pools in use, and every owner hold, including holds on members of no pool in use. */
data class PoolsView(val pools: List<Pool>, val holds: List<Hold>)

/** One stored LLM account. [fingerprint] tells its token apart without showing it; [created] is unix seconds. */
data class LlmAccount(
    val id: String,
    val name: String,
    val provider: String,
    val plan: String,
    val fingerprint: String,
    val created: Long,
    val lastPingAt: Long? = null,
    val accessStatus: String = "",
    val kind: String = "",
)

/** One seat a request may go through: how it authenticates upstream ([authMode]) and the options that shape its requests. */
data class LlmSeat(
    val id: String,
    val authMode: String,
    val upstream: String,
    val model: String,
    val billing: String,
    val speed: String,
    val awsProfile: String,
    val awsRegion: String,
    val modelMapEnvFile: String,
)

/** One context that chooses seats: [defaultSeat] when no entry in [models] names the request's model. */
data class LlmContext(val id: String, val defaultSeat: String, val models: Map<String, String>)

/** The route registry: the context a request uses when it names none, and the seats and contexts among which it chooses. */
data class LlmRoutes(val defaultContext: String, val seats: List<LlmSeat>, val contexts: List<LlmContext>)

/**
 * The accounts the server stores, the id of the default account, which is empty when the caller's own login is the
 * default, and the route registry the accounts are used in.
 */
data class LlmAccounts(val accounts: List<LlmAccount>, val defaultAccount: String, val routes: LlmRoutes)

/**
 * One reading of a usage limit for [account] and [claim], as the ledger keeps it. [utilization] is the share of the
 * limit in use and [reset] when the limit resets, in unix seconds; each is null when the reading gives none.
 * [observed] is when the reading was taken, in unix seconds, and [dropped] says whether orrery dropped it.
 */
data class UsageReadingRow(
    val account: String,
    val claim: String,
    val utilization: Double?,
    val reset: Long?,
    val status: String,
    val observed: Long,
    val dropped: Boolean,
)

/** Both representations from one RPC. An absent snapshot is not a complete empty inventory. */
internal data class UsageReadings(
    val readings: List<UsageReadingRow>,
    val snapshot: UsageAccountSnapshot?,
)

/** What [seat] spent over a span of time, in nano US dollars, and how many of its requests had no known cost. */
data class SeatSpendRow(val seat: String, val billedNanoUsd: Long, val listNanoUsd: Long, val unknownCostRequests: Long)

/**
 * The answer to an account or route write: [Done] with what the server stored, [Refused] when the server refused it
 * with [code] and its [reason], or [NoAnswer] when no answer came, so the write may or may not have landed.
 */
sealed interface LlmWrite<out T> {
    data class Done<out T>(val answer: T) : LlmWrite<T>
    data class Refused(val code: Code, val reason: String) : LlmWrite<Nothing>
    data object NoAnswer : LlmWrite<Nothing>
}

/** One host and folder a headless session could start in: the orrery [host] name and the [dir] on it. */
data class StartProposal(val host: String, val dir: String)

/**
 * One check of a step in [round]. [stdout] and [stderr] are the redacted tails of a failed gate check, empty otherwise.
 * [detail] is the check's redacted detail, and [tailStdout] and [tailStderr] are its redacted tails, set for any check.
 */
data class StepCheckRow(
    val round: Int,
    val name: String,
    val ok: Boolean,
    val stdout: String,
    val stderr: String,
    val detail: String = "",
    val tailStdout: String = "",
    val tailStderr: String = "",
)

/** One done-judge verdict a step got in [round]: [verdict] is met, unmet or empty, and [reason] is why, redacted. */
data class StepVerdictRow(val round: Int, val verdict: String, val reason: String)

/**
 * One labelled step as the epics view shows it. [end] is "" while the step runs. [stage] is the stage the step is in,
 * empty when it has none, and [stageStarted] is when that stage started, 0 when unknown. [limited] is whether a usage
 * limit of [limitKind] holds the step, and [limitResets] is when that limit resets, in unix seconds, 0 when unknown.
 * [readOnly] is whether the step is read-only, [role] is the role it plays, and
 * [summary] is its redacted summary. [gateName] is the gate its return is checked against, empty when it runs none,
 * and [verdicts] are its done-judge verdicts, in round order. [purpose] is what the step is for, empty when none
 * is stored. [host] is the orrery name of the host the step lives on, empty when none.
 */
data class StepRow(
    val id: String,
    val task: String,
    val agent: String,
    val end: String,
    val status: String,
    val held: Boolean,
    val started: Long,
    val ended: Long,
    val doing: String,
    val checks: List<StepCheckRow>,
    val reason: String,
    val stage: String = "",
    val stageStarted: Long = 0L,
    val limited: Boolean = false,
    val limitKind: String = "",
    val limitResets: Long = 0L,
    val readOnly: Boolean = false,
    val role: String = "",
    val summary: String = "",
    val gateName: String = "",
    val verdicts: List<StepVerdictRow> = emptyList(),
    val purpose: String = "",
    val host: String = "",
    val harness: String = "",
    val model: String = "",
)

/**
 * One epic from orreryd. [runningSteps] are the epic's steps with no end yet, held ones included. [phaseAt] is when the
 * epic's phase was last set, in unix seconds; 0 when unknown. [seen] is when the owner last saw the epic, in unix
 * seconds, from its latest seen call; 0 when the owner has not seen it. [archived] is true while the owner has archived
 * the epic. [steering] is the id of the conversation that steers the epic, empty when none; [path] is the absolute
 * repository path. [paused] and [pauseSource] say whether, and why, the epic is paused. [parked] is why the epic is
 * parked, empty when it is not. [openQuestions] counts the questions still open. [host] is the orrery name of the host
 * the epic lives on, empty when none. [created] is when the epic was created, in unix seconds; 0 when unknown.
 * [releaseTag] is the tag the epic's release tag step names, as stored, whether it pushed it or found it already holding
 * the candidate; empty until such a step passed.
 */
data class EpicRow(
    val id: String,
    val repository: String,
    val slug: String,
    val outcome: String,
    val changed: Long,
    val live: Boolean,
    val runningSteps: List<StepRow>,
    val endedSteps: Int,
    val phaseAt: Long = 0L,
    val seen: Long = 0L,
    val archived: Boolean = false,
    val steering: String = "",
    val path: String = "",
    val paused: Boolean = false,
    val pauseSource: String = "",
    val parked: String = "",
    val openQuestions: Int = 0,
    val host: String = "",
    val created: Long = 0L,
    val releaseTag: String = "",
)

/**
 * One notice in the notice history, from List. [pane], [session], [epic], [alert] and [account] are the notice's key:
 * exactly one is set, or else [design] with exactly one of its parts, [designEpic], [designContract], [designQuestion]
 * (Q<n>) and [designStep], which names what of the design the notice is about. [account] names the account of a limit
 * question, empty for any other notice. [blockKind] and [blockRef] name the block of the epic's page the notice opens
 * on, empty when it opens the epic view. [time] is when the router delivered the notice, in unix seconds; [read] is
 * whether the owner has read it. [host] is the host the key's pane or session is on, empty for the controller's own.
 * [message] is the seq of the event in the design's working conversation that asks, 0 when none. [designKey] is its design
 * and part as one key. [id] is the alert's id, empty for a notice that is not an alert of the client inbox.
 */
data class NoticeRow(
    val pane: String,
    val session: String,
    val epic: String,
    val alert: String,
    val state: String,
    val title: String,
    val body: String,
    val blockKind: String,
    val blockRef: String,
    val time: Long,
    val read: Boolean,
    val host: String = "",
    val account: String = "",
    val design: String = "",
    val designEpic: String = "",
    val designContract: String = "",
    val designQuestion: String = "",
    val designStep: String = "",
    val message: Long = 0L,
    val id: String = "",
) {
    val designKey: DesignKey get() = DesignKey(design, designEpic, designContract, designQuestion, designStep)
}

/**
 * The design a notice belongs to and the part of it the notice is about, as the server keys a design's notice and its push:
 * the [design], and its [epic], [contract], [question] (Q<n>) or [step], each empty when the notice names none.
 */
data class DesignKey(
    val design: String,
    val epic: String = "",
    val contract: String = "",
    val question: String = "",
    val step: String = "",
)

/**
 * One contract from Contracts.List: its current version's repository, title and care, and its state. [version] is the
 * newest version number; [openDecisions] counts the decisions of that version with no answer; [conversation] is the
 * conversation that proposed the contract. [created] and [changed] are unix seconds.
 */
data class ContractRow(
    val id: String,
    val repository: String,
    val title: String,
    val care: String,
    val state: String,
    val version: Long,
    val openDecisions: Long,
    val conversation: String,
    val created: Long,
    val changed: Long,
)

/**
 * One contract or draft a design's contract or draft starts [after], with the [reason] it starts after it, "" when none
 * was given. The after chip of the contract's line draws the reason as its tip (O.afterChips in design.js).
 */
data class DesignStartAfterRow(val after: String, val reason: String = "")

/**
 * One contract of a design, as Designs.List serves it: its [position] in the design's start order, counted from 1,
 * the ids of the contracts and drafts it starts [after], and the [epic] made from it with that epic's [epicPhase], both
 * "" when none has been made. [startsAfter] holds the same contracts as [after], each with the reason it starts after it,
 * and is empty for a contract ordered with none.
 */
data class DesignContractRow(
    val id: String,
    val title: String,
    val repository: String,
    val state: String,
    val position: Long,
    val after: List<String>,
    val epic: String,
    val epicPhase: String,
    val startsAfter: List<DesignStartAfterRow> = emptyList(),
)

/**
 * One design as Designs.List serves it: its [conversation] that works it, its [created] time in unix seconds, its
 * [state] phrase, and its [contracts] in the order served. [ofOne] is true for a design of one: the contract that reads
 * as it was proposed with no design. [idea] is what was asked, as the Director wrote it, empty for a design created
 * before the idea was recorded and for a design of one; [ideaMessages] are the unix seconds of the owner's messages it
 * came from, [ideaWriter] the session that wrote it and [ideaTime] when it was written. [drafts] are the contracts its
 * stage is writing and has not yet proposed, apart from [contracts], by when each was first written.
 */
data class DesignRow(
    val id: String,
    val title: String,
    val conversation: String,
    val created: Long,
    val ofOne: Boolean,
    val state: String,
    val contracts: List<DesignContractRow>,
    val idea: String = "",
    val ideaMessages: List<Long> = emptyList(),
    val ideaWriter: String = "",
    val ideaTime: Long = 0L,
    val drafts: List<DesignDraftRow> = emptyList(),
)

/**
 * A contract a design's stage is writing and has not yet proposed, as Designs.List serves it in the design's drafts: its
 * [id], [title], the [repository] it changes and its level of [care], empty until it is rated. [created] is when it was
 * first written and [updated] when it was last written, in unix seconds. [after] is the ids of the contracts and drafts
 * it starts after, and [startsAfter] the same with the reason of each, both empty for a draft ordered with none.
 */
data class DesignDraftRow(
    val id: String,
    val title: String = "",
    val repository: String = "",
    val care: String = "",
    val created: Long = 0L,
    val updated: Long = 0L,
    val after: List<String> = emptyList(),
    val startsAfter: List<DesignStartAfterRow> = emptyList(),
)

/** One decision a contract's version asks the owner to answer. [answer] is "" while the decision is open. */
data class ContractDecisionRow(
    val id: String,
    val question: String,
    val options: List<String>,
    val recommendation: String,
    val reason: String,
    val row: String,
    val answer: String,
)

/**
 * One stored version of a contract: its [contract] body, [requirements] and [decisions], the [words] and [writer] it
 * came with, and when it was stored in unix seconds. [changedRows] are the ids whose text differs from the version
 * before, and [changedSections] the section names whose values do; both are empty for version 1. [readBy] are the ids of
 * the steelman steps that read the version before it was proposed, empty when none did.
 */
data class ContractVersionRow(
    val version: Long,
    val contract: EpicContractRow,
    val requirements: List<EpicRequirementRow>,
    val decisions: List<ContractDecisionRow>,
    val words: String,
    val writer: String,
    val time: Long,
    val changedRows: List<String>,
    val changedSections: List<String>,
    val readBy: List<String> = emptyList(),
)

/**
 * One change of a contract's state: [by] is "owner" or "session", and [session] is the writer's id when by is "session".
 * [maker] is who made the change, null when none is recorded.
 */
data class ContractStateRow(
    val state: String,
    val version: Long,
    val by: String,
    val session: String,
    val words: String,
    val time: Long,
    val maker: RecordMakerRow? = null,
)

/**
 * One contract with its [versions], oldest first, its [states], oldest first, and its [stage] as Contracts.Get serves
 * it: the working copy and the records the stage made.
 */
data class ContractRecordRow(
    val contract: ContractRow,
    val versions: List<ContractVersionRow>,
    val states: List<ContractStateRow>,
    val stage: ContractStageRow = ContractStageRow(),
)

/** The answer to an owner's accept, set aside or reopen: the contract as it stands, or the server's reason it was refused. */
sealed interface ContractCallResult {
    data class Done(val contract: ContractRow) : ContractCallResult
    data class Refused(val reason: String) : ContractCallResult
}

/**
 * One requirement of an orreryd epic's contract: [kind] is "check" or "review". [conclusion] is what its evidence is
 * judged against, and [runs] are its evidence runs, oldest first. [state] is proven, failed, held, in_flight or
 * not_reached. [capture] is the command its evidence item runs, its program first, and [tests] the test files the item
 * names; both are empty when the item names none.
 */
data class EpicRequirementRow(
    val id: String,
    val text: String,
    val evidence: String,
    val kind: String,
    val conclusion: String = "",
    val runs: List<EvidenceRunRow> = emptyList(),
    val state: String = "",
    val capture: List<String> = emptyList(),
    val tests: List<String> = emptyList(),
)

/**
 * One evidence run of a requirement, for one [phase] (red or green), produced by [source] (captured or supplied).
 * [passed] is whether the run passes its phase, [logBytes] and [stderrBytes] are the sizes of its stdout and stderr logs,
 * and [artifacts] are the files it kept. [item] is the requirement or task whose evidence the run shows, set by an
 * epic's history and empty elsewhere. [judgeStep] is the id of the run's judge step, empty when none.
 */
data class EvidenceRunRow(
    val id: String,
    val phase: String,
    val source: String,
    val state: String,
    val exit: Int,
    val timedOut: Boolean,
    val notCaptured: String,
    val verdict: String,
    val judgeReason: String,
    val passed: Boolean,
    val revision: String,
    val created: Long,
    val ended: Long,
    val logBytes: Long,
    val stderrBytes: Long,
    val artifacts: List<EvidenceArtifactRow>,
    val item: String = "",
    val judgeStep: String = "",
)

/**
 * One entry of an epic's history: [time] is its time in unix seconds and [cursor] names it for the next page. [kind] is
 * the row the entry carries, one of turn, trigger, step, evidence, decision and tell, and "" when it carries none. Only
 * the row [kind] names is set. [sentence] is the entry's line as a sentence built from its stored fields. [runs] are
 * every run an evidence line groups, the run in [evidence] included; empty for any other entry.
 */
data class EpicHistoryRow(
    val time: Long,
    val cursor: String,
    val kind: String,
    val turn: EpicTurnRow? = null,
    val trigger: EpicTriggerRow? = null,
    val step: StepRow? = null,
    val evidence: EvidenceRunRow? = null,
    val decision: EpicDecisionRow? = null,
    val tell: EpicTellRow? = null,
    val sentence: String = "",
    val runs: List<EvidenceRunRow> = emptyList(),
)

/**
 * A planner turn in an epic's history: [seq] is its position on the epic, [decisions] are the decisions its return
 * recorded, and [started] and [ended] are unix seconds, [ended] 0 while the turn runs.
 */
data class EpicTurnRow(
    val seq: Long,
    val step: String,
    val state: String,
    val reason: String,
    val outline: String,
    val outcome: String,
    val decisions: List<String>,
    val started: Long,
    val ended: Long,
)

/**
 * A cause that asked an epic's planner for a turn. [turn] is the position of the turn that claimed it, 0 while pending.
 */
data class EpicTriggerRow(val id: String, val cause: String, val state: String, val turn: Long, val created: Long)

/**
 * A decision recorded on an epic. [question] is the Q<n> it answers, empty for a note. [by] is who recorded it,
 * 'owner', 'conversation' or 'orreryd', and empty for a decision stored before makers were recorded. [session] is the
 * conversation's session id when [by] is 'conversation', empty otherwise.
 */
data class EpicDecisionRow(
    val seq: Long,
    val id: String,
    val text: String,
    val time: Long,
    val question: String,
    val by: String = "",
    val session: String = "",
)

/** Something an epic told its owner. [told] is whether the owner has been told it. */
data class EpicTellRow(val seq: Long, val text: String, val at: Long, val told: Boolean)

/**
 * One page of an epic's history, oldest first. [next] is the cursor to pass as after for the next page, empty when none
 * follows.
 */
data class EpicHistoryPage(val entries: List<EpicHistoryRow>, val next: String)

/** One file an evidence run kept, with the [state] it was kept in. */
data class EvidenceArtifactRow(val path: String, val state: String, val size: Long, val mediaType: String)

/** The bytes of one artifact or log an evidence run kept, with their [mediaType]. */
data class EvidenceArtifactFile(val data: ByteArray, val mediaType: String)

/**
 * One task of an orreryd epic's plan, with its build: [stage] is the stage the build is on, empty before its first
 * unit. [red] and [green] are the evidence runs the build names, null until it names one. [requirements] are the
 * requirement ids the task covers, in order. [reviews] are the build's reviews, in attempt then position order. [place]
 * and [tone] are where the task stands in its lifecycle and how it stands there, as serve computes them.
 */
data class EpicBuildTaskRow(
    val id: String,
    val title: String,
    val status: String,
    val stage: String,
    val red: EvidenceRunRow?,
    val green: EvidenceRunRow?,
    val requirements: List<String> = emptyList(),
    val reviews: List<TaskReviewRow> = emptyList(),
    val place: String = "",
    val tone: String = "",
)

/**
 * One review of a task's build: its [attempt], the [gate] it ran, its [step], its [verdict] (holds or fails) and its
 * [findings], in position order.
 */
data class TaskReviewRow(
    val attempt: Long,
    val gate: String,
    val step: String,
    val verdict: String,
    val findings: List<TaskFindingRow>,
    val reason: String = "",
)

/**
 * One finding a review raised: its [id], [claim] and [location], the [step] that verified it, its [result]
 * (confirmed, dropped or undecided) and why, in [reason]. [step], [result] and [reason] are empty until it is verified.
 */
data class TaskFindingRow(
    val id: String,
    val claim: String,
    val location: String,
    val step: String,
    val result: String,
    val reason: String,
)

/** One choice an orreryd epic's planner question declares: its [id], the answer that chooses it, and what it [does]. */
data class EpicQuestionChoiceRow(val id: String, val does: String)

/**
 * One open question an orreryd epic's planner asked, in the order they were asked. [choices] are the choices the
 * question declares, in order. [recommendedChoice] is the choice the planner recommends, "" when it recommends none,
 * and [recommendedWhy] is why. [escalated] is when the question was escalated, in unix seconds, 0 while it is not.
 * [escalationReason] is why it was escalated, [escalationBy] who escalated it (owner, conversation or orreryd) and
 * [escalationSession] the session that did when a conversation did. Those three are "" while it is not escalated.
 * [steererHeld] is whether the epic's steerer answers the question, so the owner is not asked: a steering session
 * hears the epic and the question is not escalated. [offersOther] is whether the owner may answer with words of their own
 * rather than a declared choice.
 */
data class EpicQuestionRow(
    val id: String,
    val text: String,
    val turn: Long,
    val asked: Long,
    val choices: List<EpicQuestionChoiceRow> = emptyList(),
    val recommendedChoice: String = "",
    val recommendedWhy: String = "",
    val escalated: Long = 0L,
    val escalationReason: String = "",
    val escalationBy: String = "",
    val escalationSession: String = "",
    val steererHeld: Boolean = false,
    val offersOther: Boolean = false,
)

/**
 * One failure an orreryd epic's contract guards against, with its [rating] and what the epic does about it: its [verb]
 * (prevent, reduce, recover or accept, "" when the contract names none) and the rest of its [response].
 */
data class EpicFailureRow(val id: String, val text: String, val rating: String, val response: String, val verb: String = "")

/** One thing an orreryd epic's contract adds that the owner did not ask for. */
data class EpicAdditionRow(val location: String, val what: String, val why: String, val cost: String)

/**
 * One assumption an orreryd epic's contract makes, with what changes if it is wrong, and whether what the owner asked for
 * [survives] it being wrong: true when it does, false when it cannot, null when the contract does not say.
 */
data class EpicPremiseRow(val id: String, val text: String, val ifWrong: String, val survives: Boolean? = null)

/** One approach an orreryd epic's contract considered and did not choose. */
data class EpicAlternativeRow(val alternative: String, val whyNot: String, val reconsider: String)

/** One step of an orreryd epic's contract that leaves the machine on release, with how it is [undo]ne. */
data class EpicReleaseStepRow(val step: String, val target: String, val undo: String)

internal fun EpicReleaseStepProto.toEpicReleaseStepRow(): EpicReleaseStepRow =
    EpicReleaseStepRow(step = step, target = target, undo = undo)

/**
 * An orreryd epic's accepted contract, its sections in the contract's order, without its requirements. [accepted] is
 * when orreryd stored the epic, in unix seconds.
 */
data class EpicContractRow(
    val title: String,
    val approved: String,
    val intent: String,
    val failures: List<EpicFailureRow>,
    val care: String,
    val additions: List<EpicAdditionRow>,
    val premises: List<EpicPremiseRow>,
    val exclusions: List<String>,
    val approach: String,
    val alternatives: List<EpicAlternativeRow>,
    val releaseSteps: List<EpicReleaseStepRow>,
    val releaseThen: String,
    val checks: String,
    val base: String,
    val accepted: Long,
)

/**
 * One epic with its build tasks and every step labelled with it, oldest step first.
 * [requirements] are an orreryd epic's requirements in contract order, empty for a record epic. [buildTasks] are an
 * orreryd epic's planned tasks in the order they were planned, empty for a record epic. [summary] is the epic's summary
 * paragraph, empty until it is written. [contract] is the accepted contract, null for a record epic. [questions] are
 * the open questions in the order they were asked. [paused] is whether the epic's planner starts no turn, and [parked]
 * is why the epic is parked, empty when it is not. [plannerParked] is whether the planner holds that park, and
 * [steererParked] whether the epic's steerer holds it until it escalates it.
 * [repository] is the absolute path of the git repository the epic belongs to, empty when none is named.
 * [releaseProof] is the contract's release steps with the state their release runs gave them, in contract order,
 * empty for a record epic. [reviews] are the verdicts of the epic-stage reviewers by position, empty before its review.
 * [ledger] is the end-of-epic review ledger in ledger order, with each finding's closures, empty before its review
 * freezes. [releases] are the release runs in the order orreryd reads them, empty before its release. [report] is
 * what the epic shipped, null until the epic ends and writes it. [supersededBy] is the epic a close named as its
 * replacement, empty when its close named none or it is not closed. [centre] is the epic's centre state and [newest] is
 * the sentence of its newest history entry, empty when it has none.
 */
data class EpicDetail(
    val epic: EpicRow,
    val steps: List<StepRow>,
    val requirements: List<EpicRequirementRow> = emptyList(),
    val buildTasks: List<EpicBuildTaskRow> = emptyList(),
    val summary: String = "",
    val contract: EpicContractRow? = null,
    val questions: List<EpicQuestionRow> = emptyList(),
    val paused: Boolean = false,
    val parked: String = "",
    val plannerParked: Boolean = false,
    val steererParked: Boolean = false,
    val repository: String = "",
    val releaseProof: List<EpicReleaseProofRow> = emptyList(),
    val reviews: List<EpicReviewVerdictRow> = emptyList(),
    val ledger: List<EpicLedgerFindingRow> = emptyList(),
    val releases: List<EpicReleaseRunRow> = emptyList(),
    val report: EpicReportRow? = null,
    val supersededBy: String = "",
    val centre: String = "",
    val newest: String = "",
)

/**
 * The requests and tokens one session made for one [model] and [agentType], empty when the session has no agent type.
 * [billedNanoUsd] and [listNanoUsd] are costs in nano US dollars. Each list cost of a kind is null where the proto field
 * is unset, which means the ledger does not know that kind's cost.
 */
data class UsageTotal(
    val model: String,
    val agentType: String,
    val requests: Long,
    val inputTokens: Long,
    val outputTokens: Long,
    val cacheReadTokens: Long,
    val cacheWriteTokens: Long,
    val billedNanoUsd: Long,
    val listNanoUsd: Long,
    val listInputNanoUsd: Long?,
    val listOutputNanoUsd: Long?,
    val listCacheReadNanoUsd: Long?,
    val listCacheWriteNanoUsd: Long?,
)

/** One session of an epic and its [totals]. [shared] is true for the epic's steerer, whose spend is not in the epic's total. */
data class EpicUsageSession(val session: String, val shared: Boolean, val totals: List<UsageTotal>)

/** What a hold, nudge, stop or epic call came to: it landed, or orreryd refused it with its reason. */
sealed interface StepCallResult {
    data object Landed : StepCallResult
    data class Refused(val message: String) : StepCallResult
}

/** What a move or a continue came to: the session that steers the epic now, or orreryd's refusal with its reason. */
sealed interface SteerResult {
    data class Steered(val session: String) : SteerResult
    data class Refused(val message: String) : SteerResult
}

sealed interface KeysResult {
    data object Sent : KeysResult

    /**
     * The server accepted the keys, but the host was not connected or did not answer, so they wait in its inbox.
     * [messageId] is the id of the inbox message the keys went as, or "" when they went straight to the pane.
     */
    data class Queued(val messageId: String) : KeysResult
    data object PromptChanged : KeysResult
}

/** A device's ack of its place in a conversation: the pane and host, or the session alone, and the item it has read to. */
data class ConversationAck(
    val pane: String,
    val host: String,
    val session: String,
    val transcript: String,
    val seq: Long,
)

/** An alert of the client inbox, as Inbox.Take sends it. */
data class InboxAlert(
    val id: String,
    val key: String,
    val state: String,
    val title: String,
    val body: String,
    val block: String,
    val message: Long,
    val time: Long,
    val quiet: Boolean,
    val seen: Long,
)

/** How far a device has taken an alert: it has received the alert, or the owner has seen it on the device. */
enum class AlertAckState { DELIVERED, SEEN }

/** A device's ack of an alert: the [state] it has reached for it, at the unix seconds [time]. */
data class AlertAck(val alertId: String, val state: AlertAckState, val time: Long)

/** An item of the client inbox: its sequence number and what it is. */
data class InboxItem(val seq: Long, val entry: InboxEntry)

/** What an inbox item is: an alert raised or changed, an alert cleared, the receipt of a message, or a keepalive. */
sealed interface InboxEntry {
    data class Alert(val alert: InboxAlert) : InboxEntry
    data class Cleared(val id: String, val reason: String, val seen: Long) : InboxEntry
    data class Receipt(val receipt: MessageReceipt) : InboxEntry
    data object Keepalive : InboxEntry
}

/** An event of the Events stream: its seq, the session it is about, and the case of its payload. */
data class OrreryEvent(val seq: Long, val sessionId: String, val payload: WatchResponse.EventCase)

/** The server answered a call with the Connect [code]. [message] is its message, or the code name when it has none. */
class OrreryCallException(val code: Code, message: String) : IOException(message)

/**
 * The request was written, but no answer came within the read timeout, or the connection dropped
 * while waiting. The server may still have acted on the request.
 */
class NoAnswerException(cause: IOException) : IOException("no answer to the request", cause)

/** A transport failure after the connection opened: the request may have reached the server. */
private class RequestSentException(val transport: IOException) : IOException(transport)

/** An epic answer's identity for a repeat after no answer: its epic, question, choice as sent and text. */
private data class EpicAnswerKey(val epicId: String, val questionId: String, val choice: String, val text: String)

/**
 * The socket factory every [OrreryClient] opens its connections with. The app keeps the default; the unit tests swap
 * in one that tells them whether a request or an answer is still on its way, so a wait can tell "still coming" from
 * "never coming".
 */
@VisibleForTesting
internal var socketFactory: SocketFactory = SocketFactory.getDefault()

/** The event listener every [OrreryClient] call reports to. The app keeps none; the unit tests count calls with it. */
@VisibleForTesting
internal var eventListenerFactory: EventListener.Factory = EventListener.Factory { EventListener.NONE }

/**
 * Blocking client for the orrery phone API over Connect. Each call is one unary request. A write
 * call is never retried, so a dropped connection cannot send it twice.
 */
class OrreryClient(
    baseUrl: String,
    internal val composeReadTimeoutMillis: Int = 25_000,
    private val pickerReadTimeoutMillis: Int = 90_000,
    private val streamReadTimeoutMillis: Int = 10_000,
    internal val standardReadTimeoutMillis: Int = TIMEOUT_MS,
    /** The device this client names on every call, in the X-Orrery-Device header, or null for none. */
    internal val device: ClientDevice? = null,
    cacheDir: File? = null,
) {
    private val root = baseUrl.removeSuffix("/")
    internal val controllerKey: String get() = root
    private val cache = cacheDir?.let { ReaderCache(it, root, device?.id.orEmpty()) }

    /** The client-message receipts of this client: sends, the wait for a final receipt, and the receipts later on. */
    val receipts: Receipts = Receipts(this)

    /** The decision id of each epic answer that got no answer, by the answer, so its repeat is the same decision. */
    private val keptEpicAnswers = HashMap<EpicAnswerKey, String>()

    /** Each tier's read timeout, by tier, so the tests can check the defaults without waiting them out. */
    @VisibleForTesting
    internal val readTimeoutsMillis: Map<String, Int>
        get() = mapOf(
            "standard" to standardReadTimeoutMillis,
            "compose" to composeReadTimeoutMillis,
            "picker" to pickerReadTimeoutMillis,
            "stream" to streamReadTimeoutMillis,
        )

    private val http: OkHttpClient = OkHttpClient.Builder()
        .socketFactory(socketFactory)
        .eventListenerFactory(eventListenerFactory)
        .connectTimeout(TIMEOUT_MS.toLong(), TimeUnit.MILLISECONDS)
        .retryOnConnectionFailure(false)
        .addInterceptor { chain -> chain.proceed(chain.request().withDeviceHeader()) }
        .addNetworkInterceptor { chain ->
            try {
                chain.proceed(chain.request())
            } catch (e: IOException) {
                throw RequestSentException(e)
            }
        }
        .build()

    /**
     * The generated clients, with the read timeout of one tier of calls. connect-kotlin's default
     * call deadline is 10 s on every call, so it is turned off: the tier's read timeout is the limit.
     */
    private inner class Services(readTimeoutMillis: Int, streams: Boolean = false) {
        // A long-lived watch must not queue behind detail requests for the same host.
        private val transport = http.newBuilder().apply {
            if (streams) dispatcher(okhttp3.Dispatcher())
        }.readTimeout(readTimeoutMillis.toLong(), TimeUnit.MILLISECONDS).build()
        private val protocol = ProtocolClient(
            ConnectOkHttpClient(transport),
            ProtocolClientConfig(
                root,
                GoogleJavaLiteProtobufStrategy(),
                NetworkProtocol.CONNECT,
                timeoutOracle = { Duration.INFINITE },
            ),
        )
        val panes = PanesClient(protocol)
        val host = HostClient(protocol)
        val push = PushClient(protocol)
        val picker = PickerClient(protocol)
        val control = ControlClient(protocol)
        val sessions = SessionsClient(protocol)
        val contracts = ContractsClient(protocol)
        val delivery = DeliveryClient(protocol)
        val tabs = TabsClient(protocol)
        val proofs = ProofsClient(protocol)
        val epics = EpicsClient(protocol)
        val designs = DesignsClient(protocol)
        val evidence = EvidenceClient(protocol)
        val steps = StepsClient(protocol)
        val pools = PoolsClient(protocol)
        val accounts = AccountsClient(protocol)
        val routes = RoutesClient(protocol)
        val usage = UsageClient(protocol)
        val devices = DevicesClient(protocol)
        val inbox = InboxClient(protocol)
        val events = EventsClient(protocol)
        val presence = PresenceClient(protocol)
    }

    /**
     * Built on first use: connect-kotlin rejects an unusable address when a tier is built, with
     * IllegalArgumentException for a scheme other than http or https and ktor's URLParserException
     * (an IllegalStateException) for an address it cannot parse, and that must not crash the
     * constructor. Each use of an unusable address raises [MalformedURLException].
     */
    private val standardTier = lazy { Services(standardReadTimeoutMillis) }
    private val composeTier = lazy { Services(composeReadTimeoutMillis) }
    private val pickingTier = lazy { Services(pickerReadTimeoutMillis) }
    private val streamingTier = lazy { Services(streamReadTimeoutMillis, streams = true) }
    private val standard: Services get() = built(standardTier)
    private val compose: Services get() = built(composeTier)
    private val picking: Services get() = built(pickingTier)
    private val streaming: Services get() = built(streamingTier)

    private fun built(tier: Lazy<Services>): Services =
        try {
            tier.value
        } catch (e: IllegalArgumentException) {
            throw MalformedURLException(e.message.orEmpty()).apply { initCause(e) }
        } catch (e: IllegalStateException) {
            throw MalformedURLException(e.message.orEmpty()).apply { initCause(e) }
        }

    fun panes(): List<Pane> = paneResponse().panesList.map { it.toPane() }

    private fun paneResponse() = call(write = false) { standard.panes.list(PanesListRequest.getDefaultInstance(), CLIENT_HEADERS) }
    private fun headlessResponse() = call(write = false) {
        standard.sessions.listHeadless(ListHeadlessRequest.getDefaultInstance(), CLIENT_HEADERS)
    }
    private fun marksResponse() = call(write = false) { standard.sessions.list(ListRequest.getDefaultInstance(), CLIENT_HEADERS) }

    internal data class InboxRows(val panes: List<Pane>, val headless: List<Pane>, val sessions: SessionList)

    private fun rows(panes: PanesListResponse, headless: ListHeadlessResponse, marks: ListResponse) =
        InboxRows(panes.panesList.map { it.toPane() }, headless.sessionsList.map { it.toHeadlessPane() }, marks.toSessionList())

    internal fun cachedInbox(): InboxRows? = cache?.read("inbox") { bytes ->
        val input = bytes.inputStream()
        val panes = PanesListResponse.parseDelimitedFrom(input)
        val headless = ListHeadlessResponse.parseDelimitedFrom(input)
        val marks = ListResponse.parseDelimitedFrom(input)
        if (panes == null || headless == null || marks == null) null else rows(panes, headless, marks)
    }

    internal class IncompleteInbox(val available: InboxRows) : IOException("incomplete inbox")

    /** A missing legacy endpoint is empty. A temporary failure cannot erase the last complete inbox. */
    private fun <T> optionalList(empty: T, read: () -> T): T? = try {
        read()
    } catch (error: OrreryCallException) {
        when (error.code) {
            Code.NOT_FOUND, Code.UNIMPLEMENTED -> empty
            Code.UNAVAILABLE -> null
            else -> throw error
        }
    }

    internal suspend fun inboxRows(): InboxRows = coroutineScope {
        val panes = async(Dispatchers.IO) { paneResponse() }
        val headless = async(Dispatchers.IO) { optionalList(ListHeadlessResponse.getDefaultInstance(), ::headlessResponse) }
        val marks = async(Dispatchers.IO) { optionalList(ListResponse.getDefaultInstance(), ::marksResponse) }
        val p = panes.await()
        val h = headless.await()
        val m = marks.await()
        if (h == null || m == null) {
            throw IncompleteInbox(rows(p, h ?: ListHeadlessResponse.getDefaultInstance(), m ?: ListResponse.getDefaultInstance()))
        }
        if (cache != null) {
            val bytes = ByteArrayOutputStream()
            p.writeDelimitedTo(bytes)
            h.writeDelimitedTo(bytes)
            m.writeDelimitedTo(bytes)
            cache.write("inbox", bytes.toByteArray())
        }
        rows(p, h, m)
    }

    /**
     * The headless sessions of the last 14 days, each as a pane with [Pane.headless] set. A server that answers
     * unavailable, unimplemented or not_found has none to list, so it gives an empty list.
     */
    fun headless(): List<Pane> {
        val sessions = absentAsEmpty {
            headlessResponse().sessionsList
        }
        return sessions.map { it.toHeadlessPane() }
    }

    /**
     * The ids of the tracked sessions the owner has archived; a tmux pane is archived when its [Pane.orreryId] is in
     * this set. A server with no session list gives an empty set.
     */
    fun archivedSessions(): Set<String> {
        val sessions = absentAsEmpty {
            call(write = false) { standard.sessions.list(ListRequest.getDefaultInstance(), CLIENT_HEADERS) }.sessionsList
        }
        return sessions.filter { it.archived }.map { it.id }.toSet()
    }

    /**
     * Every tracked session with its archived and ended marks. A server with no session list gives an empty list.
     */
    fun sessionMarks(): List<SessionMark> = sessionList().marks

    /**
     * Every tracked session with its marks, and the seq the list reflects, from one Sessions.List call. A server with no
     * session list gives an empty list and seq 0.
     */
    fun sessionList(): SessionList {
        val response = try {
            marksResponse()
        } catch (e: OrreryCallException) {
            if (e.code in ABSENT_LIST) return SessionList(emptyList(), 0L) else throw e
        }
        return response.toSessionList()
    }

    private fun ListResponse.toSessionList(): SessionList {
        return SessionList(
            marks = sessionsList.map {
                SessionMark(
                    id = it.id,
                    archived = it.archived,
                    ended = it.ended,
                    endedAt = it.endedAt,
                    started = it.started,
                    conversationSummary = it.conversationSummary,
                    context = if (it.hasContextFigure()) it.contextFigure.toConversationContext() else null,
                )
            },
            seq = seq,
        )
    }

    /**
     * Every contract, created ascending, with its current version. A server with no contracts to list gives an empty
     * list; an unavailable answer throws, as a failed call.
     */
    fun contracts(): List<ContractRow> =
        absentAsEmpty(CONTRACTS_ABSENT) {
            call(write = false) { standard.contracts.list(ContractsListRequest.getDefaultInstance(), CLIENT_HEADERS) }
                .contractsList.map { it.toContractRow() }
        }

    /**
     * Every design, with its contracts in the order the server served them. A server that answers unavailable,
     * unimplemented or not_found has no designs to list, so it gives an empty list; any other failure throws.
     */
    fun designs(): List<DesignRow> =
        absentAsEmpty {
            call(write = false) { standard.designs.list(DesignsListRequest.getDefaultInstance(), CLIENT_HEADERS) }
                .designsList.map { it.toDesignRow() }
        }

    /**
     * One design with its approaches, choice, log, delegations and stage, or null when no design has [id]. A design
     * whose response carries no stage has a null stage.
     */
    fun design(id: String): DesignRecordRow? {
        val request = DesignsGetRequest.newBuilder().setId(id).build()
        val response = notFoundAsNull { call(write = false) { standard.designs.get(request, CLIENT_HEADERS) } }
            ?: return null
        return DesignRecordRow(
            design = response.design.toDesignRow(),
            approaches = response.approachesList.map { it.toDesignApproachRow() },
            choice = if (response.hasChoice()) response.choice.toDesignChoiceRow() else null,
            log = response.logList.map { it.toDesignLogRow() },
            delegations = response.delegationsList.map { it.toDesignDelegationRow() },
            stage = if (response.hasStage()) response.stage.toDesignStageRow(response.design.id) else null,
        )
    }

    /**
     * Answers question [question] of [design] with [answer], or with the question's recommendation when [accept] is set,
     * given at [place]: "design", "contract" or "phone", or "" when the place is not said. The answer is sent as an inbox
     * message and waits for its final receipt. A refused answer answers [DesignAnswerResult.Refused] with the receipt's
     * reason. A landed one answers [DesignAnswerResult.Done] with the question as the design's stage holds it after the
     * answer, read back with [design]. No answer throws [NoAnswerException].
     */
    fun answerDesignQuestion(design: String, question: Long, answer: String, accept: Boolean, place: String = ""): DesignAnswerResult {
        val request = DesignsAnswerRequest.newBuilder()
            .setDesign(design)
            .setQuestion(question)
            .setAnswer(answer)
            .setAccept(accept)
            .setPlace(place)
            .build()
        try {
            sendAwaitingFinal(ClientMessageProto.newBuilder().setDesignAnswer(request).build())
        } catch (e: OrreryCallException) {
            if (e.code in DESIGN_REFUSED) return DesignAnswerResult.Refused(e.message.orEmpty())
            throw e
        }
        val answered = this.design(design)?.stage?.questions?.firstOrNull { it.id == question }
            ?: throw IOException("design $design holds no question $question after its answer")
        return DesignAnswerResult.Done(answered)
    }

    /**
     * Says [words] in the thread of the open question [question] of [design], at [place] ("design", "contract" or
     * "phone"), as an inbox message that waits for its final receipt. The words are not an answer, so the question stays
     * open, and the design's working conversation is told. A refused say, such as one on a settled question, answers
     * [DesignSayResult.Refused] with the receipt's reason. A landed one answers [DesignSayResult.Done] with the thread's
     * line as the server stored it, read back with [design]: the newest line of the design's log that is a said line
     * naming the question, with the same words and place. No answer throws [NoAnswerException].
     */
    fun sayInDesignQuestion(design: String, question: Long, words: String, place: String): DesignSayResult {
        val request = DesignsSayRequest.newBuilder()
            .setDesign(design)
            .setQuestion(question)
            .setWords(words)
            .setPlace(place)
            .build()
        try {
            sendAwaitingFinal(ClientMessageProto.newBuilder().setDesignSay(request).build())
        } catch (e: OrreryCallException) {
            if (e.code in DESIGN_REFUSED) return DesignSayResult.Refused(e.message.orEmpty())
            throw e
        }
        val line = this.design(design)?.log
            ?.lastOrNull { it.what == SAID_LINE && "Q$question" in it.ids && it.words == words && it.place == place }
            ?: throw IOException("design $design holds no said line of Q$question after its say")
        return DesignSayResult.Done(line)
    }

    /**
     * Sends [message] through Inbox.Send and waits for its final receipt, as [Receipts.awaitFinal] does: a failed message
     * throws the failure its receipt names, and a message with no answer throws [NoAnswerException].
     */
    private fun sendAwaitingFinal(message: ClientMessageProto) {
        val sent = receipts.send(message)
        runBlocking { receipts.awaitFinal(sent.id, standardReadTimeoutMillis.milliseconds) }
    }

    /**
     * Gives the owner's [disposition] of the ledger item [item] of [design] from the page, as Designs.Dispose does: adopted,
     * rejected with its [reason], or deferred to its [boundary] before the ledger freezes; revised_after_closure or
     * accepted_as_risk with its [reason] after it. The server records it as the owner's through serve and tells the design's
     * working conversation. A refused disposition, such as one a freeze rule does not take, answers
     * [DesignDisposeResult.Refused] with the server's reason; a landed one answers [DesignDisposeResult.Done] with the item.
     */
    fun disposeDesignFinding(design: String, item: String, disposition: String, reason: String, boundary: String): DesignDisposeResult {
        val request = DesignsDisposeRequest.newBuilder()
            .setDesign(design)
            .setItem(item)
            .setDisposition(disposition)
            .setReason(reason)
            .setBoundary(boundary)
            .build()
        val response = try {
            call(write = true) { standard.designs.dispose(request, CLIENT_HEADERS) }
        } catch (e: OrreryCallException) {
            if (e.code in DESIGN_REFUSED) return DesignDisposeResult.Refused(e.message.orEmpty())
            throw e
        }
        return DesignDisposeResult.Done(response.item.toDesignLedgerItemRow())
    }

    /**
     * Continues the design [id], whose conversation has ended, in a new conversation that starts with the design and its
     * log (Designs.Continue). The answer names the session that continues it. A refused continue answers
     * [SteerResult.Refused] with the server's reason.
     */
    fun continueDesign(id: String): SteerResult {
        val request = DesignsContinueRequest.newBuilder().setId(id).build()
        return try {
            SteerResult.Steered(call(write = true) { standard.designs.`continue`(request, CLIENT_HEADERS) }.session)
        } catch (e: OrreryCallException) {
            if (e.code in DESIGN_REFUSED) SteerResult.Refused(e.message.orEmpty()) else throw e
        }
    }

    /** The conversation of the pane [paneId] on [host], the host every pane call names; null when it has none. */
    fun conversation(paneId: String, host: String): Conversation? {
        val request = ConversationRequest.newBuilder().setPane(paneId).setHost(host).setLimit(50).build()
        val response = notFoundAsNull { call(write = false) { standard.panes.conversation(request, CLIENT_HEADERS) } }
            ?: return null
        return Conversation(
            origin = response.origin,
            items = response.itemsList.map { it.toConversationItem() },
            goal = response.goal,
            waiting = response.waitingList.map { it.toWaitingItem() },
            context = if (response.hasContext()) response.context.toConversationContext() else null,
        )
    }

    /**
     * Opens the conversation stream of [paneId] on [host] after the seq [after] of [transcript], and hands each delta to
     * [onDelta] in order. Returns when the server ends the stream without error. A Connect error end throws
     * [OrreryCallException]; a transport failure throws its IOException, and so does a stream with no message for
     * [streamReadTimeoutMillis]. Cancelling the caller closes the connection.
     */
    suspend fun watchConversation(
        paneId: String,
        host: String,
        transcript: String,
        after: Long,
        onDelta: suspend (ConversationDelta) -> Unit,
    ) {
        val request = WatchConversationRequest.newBuilder()
            .setPane(paneId)
            .setHost(host)
            .setLimit(50)
            .setTranscript(transcript)
            .setAfter(after)
            .build()
        streamDeltas(
            streaming.panes.watchConversation(CLIENT_HEADERS),
            request,
            { it.toConversationDelta() },
            onDelta,
            { message, delta -> savePreview("pane:$host:$paneId", message.itemsList, delta) },
        )
    }

    /**
     * Opens the stream of headless session [sessionId] after the seq [after], and hands each delta to [onDelta] in
     * order. It ends, fails and cancels as [watchConversation] does.
     */
    suspend fun watchSession(
        sessionId: String,
        after: Long,
        onDelta: suspend (ConversationDelta) -> Unit,
    ) {
        val request = SessionsWatchConversationRequest.newBuilder()
            .setId(sessionId)
            .setLimit(50)
            .setAfter(after)
            .build()
        streamDeltas(
            streaming.sessions.watchConversation(CLIENT_HEADERS),
            request,
            { it.toSessionConversationDelta() },
            onDelta,
            { message, delta -> savePreview("session:$sessionId", message.itemsList, delta) },
        )
    }

    /**
     * One page of headless session [sessionId]'s main-thread items older than the seq [before], the newest page first.
     * [SessionOlderPage.oldest] is the cursor to pass as before for the next page.
     */
    fun sessionOlder(sessionId: String, before: Long, limit: Int = 50): SessionOlderPage {
        val request = SessionsOlderRequest.newBuilder()
            .setId(sessionId)
            .setBefore(before)
            .setLimit(limit)
            .build()
        val response = call(write = false) { standard.sessions.older(request, CLIENT_HEADERS) }
        return SessionOlderPage(
            items = response.itemsList.map { it.toConversationItem() },
            oldest = response.oldest,
            more = response.more,
        )
    }

    fun paneOlder(pane: String, host: String, transcript: String, before: Long): SessionOlderPage {
        val request = OlderRequest.newBuilder()
            .setPane(pane)
            .setHost(host)
            .setTranscript(transcript)
            .setBefore(before)
            .setLimit(100)
            .build()
        val page = call(write = false) { standard.panes.older(request, CLIENT_HEADERS) }
        return SessionOlderPage(page.itemsList.map { it.toConversationItem() }, page.oldest, page.more)
    }

    /** Only a preview. Live state, available actions and resume positions always come from the stream. */
    internal fun preview(key: String): List<ConversationItem> =
        cache?.read(key) { bytes ->
            WatchConversationResponse.parseFrom(bytes).itemsList.map { it.toConversationItem() }
        }.orEmpty()

    private suspend fun savePreview(key: String, items: List<ConversationItemProto>, delta: ConversationDelta) {
        if (cache == null || (!delta.reset && items.isEmpty())) return
        withContext(Dispatchers.IO) {
            val previous = if (delta.reset) null else cache.read(key) { WatchConversationResponse.parseFrom(it) }
            val earlier = previous?.takeIf { it.transcript == delta.transcript }?.itemsList.orEmpty()
            val hidden = delta.queued.map { it.promptId }.toSet()
            val tail = (earlier + items).takeLast(100).filterNot { it.promptId.isNotEmpty() && it.promptId in hidden }
            cache.write(key, WatchConversationResponse.newBuilder()
                .setTranscript(delta.transcript)
                .addAllItems(tail)
                .build().toByteArray())
        }
    }

    /**
     * Sends [request] on [stream], then hands each message of the answer to [onDelta] as a delta, in the caller's
     * context. The send and the closing cancel run on the IO dispatcher whatever thread calls: once OkHttp has joined
     * the request body to its HTTP/2 connection, both write to the socket on the calling thread, and on the main thread
     * that throws NetworkOnMainThreadException and kills the app.
     */
    internal suspend fun <Req : Any, Resp : Any> streamDeltas(
        stream: ServerOnlyStreamInterface<Req, Resp>,
        request: Req,
        toDelta: (Resp) -> ConversationDelta,
        onDelta: suspend (ConversationDelta) -> Unit,
        afterDelivery: suspend (Resp, ConversationDelta) -> Unit = { _, _ -> },
    ) {
        val responses = stream.responseChannel()
        // The finally also covers the send, so a cancel or a failure while the request is sent closes the stream.
        try {
            withContext(Dispatchers.IO) { stream.sendAndClose(request) }.onFailure {
                throw if (it is IllegalStateException) closedFailure(responses) else streamFailure(it)
            }
            for (message in responses) {
                val delta = toDelta(message)
                onDelta(delta)
                afterDelivery(message, delta)
            }
        } catch (e: ConnectException) {
            throw refused(failure(e, write = false))
        } finally {
            withContext(NonCancellable + Dispatchers.IO) { responses.cancel() }
        }
    }

    fun host(includeFolders: Boolean = false): HostStatus? {
        val request = HostStatusRequest.newBuilder().setIncludeFolders(includeFolders).build()
        val response = notFoundAsNull {
            call(write = false) { standard.host.status(request, CLIENT_HEADERS) }
        } ?: return null
        return HostStatus(
            host = response.host,
            stats = hostStatsOf(response.statsList),
            hosts = response.hostsList.map { entry ->
                HostEntry(
                    name = entry.name,
                    loadPercent = entry.loadPercent,
                    memoryPercent = entry.memoryPercent,
                    reachable = entry.reachable,
                    heard = entry.heard,
                    inboxQueued = entry.inboxQueued,
                    inboxOldestAge = entry.inboxOldestAge,
                    waiting = entry.waiting,
                    stats = hostStatsOf(entry.statsList),
                    statsUnread = entry.statsUnread,
                    folders = entry.foldersList,
                )
            },
        )
    }

    /** The stats of a host's status command as served, each percent null when the command printed none. */
    private fun hostStatsOf(stats: List<HostStatProto>): List<HostStat> = stats.map { stat ->
        HostStat(
            label = stat.label,
            value = stat.value,
            percent = if (stat.hasPercent()) stat.percent else null,
            level = stat.level,
        )
    }

    /** Every epic under the record root, live or folded, sorted by id. */
    fun epics(): List<EpicRow> {
        val response = call(write = false) { standard.epics.list(EpicsListRequest.getDefaultInstance(), CLIENT_HEADERS) }
        return response.epicsList.map { it.toEpicRow() }
    }

    /** One epic with its tasks and steps, or null when no epic has [id]. */
    fun epic(id: String): EpicDetail? {
        val request = EpicsGetRequest.newBuilder().setId(id).build()
        val response = notFoundAsNull { call(write = false) { standard.epics.get(request, CLIENT_HEADERS) } }
            ?: return null
        return EpicDetail(
            epic = response.epic.toEpicRow(),
            steps = response.stepsList.map { it.toStepRow() },
            requirements = response.requirementsList.map { it.toEpicRequirementRow() },
            buildTasks = response.buildTasksList.map { it.toEpicBuildTaskRow() },
            summary = response.summary,
            contract = if (response.hasContract()) response.contract.toEpicContractRow() else null,
            questions = response.questionsList.map { it.toEpicQuestionRow() },
            paused = response.paused,
            parked = response.parked,
            plannerParked = response.plannerParked,
            steererParked = response.steererParked,
            repository = response.repository,
            releaseProof = response.releaseStepsList.map { it.toEpicReleaseProofRow() },
            reviews = response.reviewsList.map { it.toEpicReviewVerdictRow() },
            ledger = response.ledgerList.map { it.toEpicLedgerFindingRow() },
            releases = response.releasesList.map { it.toEpicReleaseRunRow() },
            report = if (response.hasReport()) response.report.toEpicReportRow() else null,
            supersededBy = response.supersededBy,
            centre = response.centre,
            newest = response.newest,
        )
    }

    /**
     * One contract with its versions and state changes, and the records its stage made, or null when no contract has
     * [id].
     */
    fun contract(id: String): ContractRecordRow? {
        val request = ContractsGetRequest.newBuilder().setId(id).build()
        val response = notFoundAsNull { call(write = false) { standard.contracts.get(request, CLIENT_HEADERS) } }
            ?: return null
        return ContractRecordRow(
            contract = response.contract.toContractRow(),
            versions = response.versionsList.map { it.toContractVersionRow() },
            states = response.statesList.map { it.toContractStateRow() },
            stage = response.toContractStageRow(),
        )
    }

    /** Return one page, preserving the snapshot, continuation and any refusal code. */
    fun proofs(request: ProofsGetRequest): ProofsGetResponse =
        call(write = false) { standard.proofs.get(request, CLIENT_HEADERS) }

    internal fun syncTabs(request: TabsSyncRequest): TabsSyncResponse =
        call(write = true) { standard.tabs.sync(request, CLIENT_HEADERS) }

    /** Read the same agreement from a Change or a contract, optionally at a recorded Plan. */
    fun delivery(request: DeliveryGetRequest): DeliveryRecord? = notFoundAsNull {
        val response = call(write = false) { standard.delivery.get(request, CLIENT_HEADERS) }
        if (!response.hasRecord()) throw IOException("Delivery record missing")
        response.record
    }

    /** Writes are never replayed. Bind the press to exactly the agreement, Plan and question displayed. */
    fun decideDelivery(
        record: DeliveryRecord,
        action: String,
        reason: String,
        words: String = "",
        accepting: List<String> = emptyList(),
    ): DeliveryRecord {
        val request = DeliveryDecideRequest.newBuilder()
            .setContract(record.contract).setVersion(record.version).setPlan(record.plan.revision)
            .setPendingSeq(record.pendingSeq).setAction(action).setReason(reason).setQuote(words).addAllAccepting(accepting).build()
        val response = call(write = true) { standard.delivery.decide(request, CLIENT_HEADERS) }
        if (!response.hasRecord()) throw IOException("Delivery decision returned no record")
        return response.record
    }

    /** Accepts the contract [id] with no words. A refused accept answers [ContractCallResult.Refused] with the server's reason. */
    fun acceptContract(id: String): ContractCallResult {
        val request = ContractsAcceptRequest.newBuilder().setId(id).build()
        return contractCall { call(write = true) { standard.contracts.accept(request, CLIENT_HEADERS) }.contract }
    }

    /** Sets the contract [id] aside with [words]. A refused set aside answers [ContractCallResult.Refused]. */
    fun setAsideContract(id: String, words: String): ContractCallResult {
        val request = ContractsSetAsideRequest.newBuilder().setId(id).setWords(words).build()
        return contractCall { call(write = true) { standard.contracts.setAside(request, CLIENT_HEADERS) }.contract }
    }

    /** Reopens the contract [id] with no words. A refused reopen answers [ContractCallResult.Refused]. */
    fun reopenContract(id: String): ContractCallResult {
        val request = ContractsReopenRequest.newBuilder().setId(id).build()
        return contractCall { call(write = true) { standard.contracts.reopen(request, CLIENT_HEADERS) }.contract }
    }

    /**
     * Answers the open decision [decision] of the contract [id] with [answer], or with the decision's recommendation when
     * [accept] is set, as the owner: a contract_answer message through Inbox.Send, which waits for its final receipt. A
     * delivered answer reads the contract back, which is the contract as it stands after it. A refused answer, such as
     * one to a decision already answered, answers [ContractCallResult.Refused] with the receipt's reason.
     */
    fun answerContractDecision(id: String, decision: String, answer: String, accept: Boolean): ContractCallResult {
        val request = ContractsAnswerRequest.newBuilder()
            .setId(id)
            .setDecision(decision)
            .setAnswer(if (accept) "" else answer)
            .setAccept(accept)
            .build()
        val message = ClientMessageProto.newBuilder().setContractAnswer(request).build()
        return contractAnswerCall {
            answerThroughInbox(message)
            // A contract with no record once its answer is delivered is refused as the server refuses a missing contract.
            contract(id)?.contract ?: throw OrreryCallException(Code.NOT_FOUND, "no contract $id")
        }
    }

    /**
     * Keeps the addition [addition] of the contract [id] with [words]. [addition] is the addition's id, A and its 1-based
     * position among the contract's additions. A refused keep answers [ContractCallResult.Refused].
     */
    fun keepAddition(id: String, addition: String, words: String = ""): ContractCallResult {
        val request = ContractsKeepRequest.newBuilder().setId(id).setAddition(addition).setWords(words).build()
        return contractCall { call(write = true) { standard.contracts.keep(request, CLIENT_HEADERS) }.contract }
    }

    /**
     * Strikes the addition [addition] of the contract [id] with [words], as [keepAddition] names it. The answer is the
     * contract as it stands after the striking. A refused strike answers [ContractCallResult.Refused].
     */
    fun strikeAddition(id: String, addition: String, words: String = ""): ContractCallResult {
        val request = ContractsStrikeRequest.newBuilder().setId(id).setAddition(addition).setWords(words).build()
        return contractCall { call(write = true) { standard.contracts.strike(request, CLIENT_HEADERS) }.contract }
    }

    /**
     * Marks the rows [rows] of version [version] of the contract [id] as shown to the owner, and answers the rows the
     * server marked. A refused mark answers no rows.
     */
    fun markShown(id: String, version: Long, rows: List<String>): List<String> {
        val request = ContractsShownRequest.newBuilder().setId(id).setVersion(version).addAllRows(rows).build()
        return try {
            call(write = true) { standard.contracts.shown(request, CLIENT_HEADERS) }.rowsList.toList()
        } catch (e: OrreryCallException) {
            if (e.code in CONTRACT_REFUSED) emptyList() else throw e
        }
    }

    /**
     * One page of an epic's history, oldest first: the entries after the cursor [after] names, at most [limit] of them.
     * A zero [limit] asks the server for its default. [EpicHistoryPage.next] is the cursor to pass for the next page.
     */
    fun history(id: String, after: String = "", limit: Int = 0): EpicHistoryPage {
        val request = EpicsHistoryRequest.newBuilder().setId(id).setAfter(after).setLimit(limit).build()
        val response = call(write = false) { standard.epics.history(request, CLIENT_HEADERS) }
        return EpicHistoryPage(
            entries = response.entriesList.map { it.toEpicHistoryRow() },
            next = response.next,
        )
    }

    /**
     * One artifact of an evidence run, or one of its logs when [name] is empty: the stderr log when [stderr] is set,
     * the stdout log otherwise. Null when the server answered not_found.
     */
    fun artifact(run: String, name: String, stderr: Boolean = false): EvidenceArtifactFile? {
        val request = EvidenceArtifactRequest.newBuilder().setRun(run).setName(name).setStderr(stderr).build()
        val response = notFoundAsNull { call(write = false) { standard.evidence.artifact(request, CLIENT_HEADERS) } }
            ?: return null
        return EvidenceArtifactFile(data = response.data.toByteArray(), mediaType = response.mediaType)
    }

    /** The pools in use and every owner hold. */
    fun pools(): PoolsView {
        val response = call(write = false) { standard.pools.status(PoolsStatusRequest.getDefaultInstance(), CLIENT_HEADERS) }
        return PoolsView(
            pools = response.poolsList.map { it.toPool() },
            holds = response.holdsList.map { it.toHold() },
        )
    }

    /** Holds [member] of [host]'s pools so no grant takes it. A write, so it is never retried. */
    fun holdMember(host: String, member: String) {
        val request = PoolsHoldRequest.newBuilder().setMember(member).setHost(host).build()
        call(write = true) { standard.pools.hold(request, CLIENT_HEADERS) }
    }

    /** Frees the held [member] of [host]'s pools. A write, so it is never retried. */
    fun freeMember(host: String, member: String) {
        val request = PoolsFreeRequest.newBuilder().setMember(member).setHost(host).build()
        call(write = true) { standard.pools.free(request, CLIENT_HEADERS) }
    }

    /** The totals of each model and agent type [session] made, read on its own. A failed read throws, as [llmAccounts] does. */
    fun sessionUsage(session: String): List<UsageTotal> {
        val request = UsageSessionTotalsRequest.newBuilder().setSession(session).build()
        val response = call(write = false) { standard.usage.sessionTotals(request, CLIENT_HEADERS) }
        return response.totalsList.map { it.toUsageTotal() }
    }

    /**
     * The sessions of [epic], its steps and its steerer marked shared, each with its totals, in one ledger read. A failed
     * read throws, as [llmAccounts] does.
     */
    fun epicUsage(epic: String): List<EpicUsageSession> {
        val request = UsageEpicTotalsRequest.newBuilder().setEpic(epic).build()
        val response = call(write = false) { standard.usage.epicTotals(request, CLIENT_HEADERS) }
        return response.sessionsList.map { it.toEpicUsageSession() }
    }

    /**
     * The LLM accounts the server stores, their default account, then the route registry. A failed read throws, as
     * [pools] does.
     */
    fun llmAccounts(): LlmAccounts {
        val response = call(write = false) { standard.accounts.list(AccountsListRequest.getDefaultInstance(), CLIENT_HEADERS) }
        return LlmAccounts(
            accounts = response.accountsList.map { it.toLlmAccount() },
            defaultAccount = response.defaultAccount,
            routes = llmRoutes(),
        )
    }

    /** The route registry as it stands, read on its own. */
    fun llmRoutes(): LlmRoutes {
        val response = call(write = false) { standard.routes.get(RoutesGetRequest.getDefaultInstance(), CLIENT_HEADERS) }
        return response.registry.toLlmRoutes()
    }

    /** The usage limit readings, one for each account and claim. A failed read throws, as [llmRoutes] does. */
    internal fun usageReadings(): UsageReadings {
        val response = call(write = false) { standard.usage.readings(UsageReadingsRequest.getDefaultInstance(), CLIENT_HEADERS) }
        return UsageReadings(
            readings = response.readingsList.map { it.toUsageReadingRow() },
            snapshot = if (response.hasAccountSnapshot()) response.accountSnapshot else null,
        )
    }

    /**
     * What each seat spent over the half-open span [from, to), both in unix seconds, one row for each seat. A failed
     * read throws, as [llmRoutes] does.
     */
    fun usageSpend(from: Long, to: Long): List<SeatSpendRow> {
        val request = UsageSpendRequest.newBuilder().setFrom(from).setTo(to).build()
        val response = call(write = false) { standard.usage.spend(request, CLIENT_HEADERS) }
        return response.seatsList.map { it.toSeatSpendRow() }
    }

    /**
     * Stores an account named [name] on [plan] with [token], with the anthropic provider. A write, so it is never
     * retried. The token is sent and kept nowhere else.
     */
    fun addAccount(name: String, plan: String, token: String): LlmWrite<LlmAccount> {
        val request = AccountsAddRequest.newBuilder()
            .setName(name)
            .setProvider(LLM_PROVIDER)
            .setPlan(plan)
            .setToken(token)
            .build()
        return llmWrite { call(write = true) { standard.accounts.add(request, CLIENT_HEADERS) }.account.toLlmAccount() }
    }

    /** Gives the account [id] the new name [name]. A write, so it is never retried. */
    fun renameAccount(id: String, name: String): LlmWrite<LlmAccount> {
        val request = AccountsRenameRequest.newBuilder().setId(id).setName(name).build()
        return llmWrite { call(write = true) { standard.accounts.rename(request, CLIENT_HEADERS) }.account.toLlmAccount() }
    }

    /** Removes the account [id]. A write, so it is never retried. */
    fun removeAccount(id: String): LlmWrite<Unit> {
        val request = AccountsRemoveRequest.newBuilder().setId(id).build()
        return llmWrite {
            call(write = true) { standard.accounts.remove(request, CLIENT_HEADERS) }
            Unit
        }
    }

    /** Makes the account [id] the default account. A write, so it is never retried. */
    fun setDefaultAccount(id: String): LlmWrite<Unit> {
        val request = AccountsSetDefaultRequest.newBuilder().setAccount(id).build()
        return llmWrite {
            call(write = true) { standard.accounts.setDefault(request, CLIENT_HEADERS) }
            Unit
        }
    }

    /**
     * Sends [text] to the pane as a send_text message through Inbox.Send, under [id] when one is given, as
     * [Receipts.send] names it otherwise. Answers the Send's receipt: its id, and whether it is queued in the host's
     * inbox to land. A failed receipt throws the [OrreryCallException] it names, and no answer throws [NoAnswerException].
     */
    fun sendText(paneId: String, host: String, text: String, id: String? = null): MessageReceipt =
        sendPaneText(paneId, host, text, id)

    /** Sends the same message as [sendText], and answers its receipt and fails as [sendText] does. */
    fun sendComposed(paneId: String, host: String, text: String, id: String? = null): MessageReceipt =
        sendPaneText(paneId, host, text, id)

    /** The id a text sent to the pane now goes as ([Receipts.idFor]), named before the send so it can be held by it. */
    fun paneTextId(paneId: String, host: String, text: String): String =
        receipts.idFor(paneTextMessage(paneId, host, text))

    /**
     * Sends a pane text through the receipts. A failed receipt throws the failure it names; no answer throws
     * [NoAnswerException].
     */
    private fun sendPaneText(paneId: String, host: String, text: String, id: String?): MessageReceipt {
        val receipt = receipts.send(paneTextMessage(paneId, host, text), id)
        if (receipt.state == ReceiptState.FAILED) throw failure(receipt)
        return receipt
    }

    private fun paneTextMessage(paneId: String, host: String, text: String): ClientMessageProto =
        ClientMessageProto.newBuilder().setSendText(textRequest(paneId, host, text)).build()

    /**
     * Sends [keys] to the pane as a send_keys inbox message. [KeysResult.Queued] with the message's id when the send's
     * receipt says the host queued it. Otherwise it waits for the final receipt: [KeysResult.Sent] when it is delivered,
     * [KeysResult.PromptChanged] when it failed as aborted, and the failed receipt's [OrreryCallException] otherwise.
     * Throws [NoAnswerException] when no answer or no final receipt comes.
     */
    fun sendKeys(paneId: String, host: String, keys: List<String>, expectQuestion: String?): KeysResult {
        val request = SendKeysRequest.newBuilder()
            .setPane(paneId)
            .setHost(host)
            .addAllKeys(keys)
            .also { builder -> if (expectQuestion != null) builder.setExpectQuestion(expectQuestion) }
            .build()
        val sent = receipts.send(ClientMessageProto.newBuilder().setSendKeys(request).build())
        if (sent.queued) return KeysResult.Queued(messageId = sent.id)
        return try {
            runBlocking { receipts.awaitFinal(sent.id, standardReadTimeoutMillis.milliseconds) }
            KeysResult.Sent
        } catch (e: OrreryCallException) {
            if (e.code == Code.ABORTED) KeysResult.PromptChanged else throw e
        }
    }

    /** The host and folder proposals for [text] over the reachable hosts, in the order the server ranks them. */
    fun propose(text: String): List<StartProposal> {
        val request = ProposeRequest.newBuilder().setText(text).build()
        val response = call(write = true) { picking.picker.propose(request, CLIENT_HEADERS) }
        return response.proposalsList.map { proposal ->
            StartProposal(host = proposal.host, dir = proposal.dir)
        }
    }

    /** Reports the pane [paneId] on [host] read through [readUpTo], unix seconds. */
    fun markSeen(paneId: String, host: String, readUpTo: Long) {
        val request = MarkSeenRequest.newBuilder().setPane(paneId).setHost(host).setReadUpTo(readUpTo).build()
        call(write = true) { standard.panes.markSeen(request, CLIENT_HEADERS) }
    }

    /**
     * Sends [text] to a headless session as a Say inbox message whose id is [promptId], the prompt id the session records.
     * It answers the send's receipt as [sendText] does: true when the answer says it was queued in the host's inbox to
     * land, not sent now. A failed receipt throws the failure it names, and no answer throws [NoAnswerException]. The
     * final receipt is not waited for; a caller watches the receipts the message gets after it.
     */
    fun say(sessionId: String, text: String, promptId: String): Boolean {
        val receipt = receipts.send(sayMessage(sessionId, text, promptId), id = promptId)
        if (receipt.state == ReceiptState.FAILED) throw failure(receipt)
        return receipt.queued
    }

    internal fun sayMessage(sessionId: String, text: String, promptId: String): ClientMessageProto {
        val request = SayRequest.newBuilder().setId(sessionId).setText(text).setPromptId(promptId).build()
        return ClientMessageProto.newBuilder().setSay(request).build()
    }

    /**
     * Starts a headless session in [dir] on [host], with [prompt] as its first message, under the client-chosen [id],
     * and waits up to [composeReadTimeoutMillis] for the answer. [host] is an orrery host name, empty for the
     * controller's own. Empty [harness] and [model] leave the choice to the Director role. Returns the id the server
     * answers. Failures are as for [say].
     */
    fun start(dir: String, prompt: String, id: String, host: String = "", harness: String = "", model: String = ""): String {
        val request = StartRequest.newBuilder()
            .setDir(dir)
            .setPrompt(prompt)
            .setId(id)
            .setHost(host)
            .setHarness(harness)
            .setModel(model)
            .build()
        return call(write = true) { compose.control.start(request, CLIENT_HEADERS) }.id
    }

    /**
     * Answers the open request [requestId] of a headless session with [answer], as an answer inbox message. Returns when
     * the answer is delivered. Throws the failed receipt's [OrreryCallException] when it failed, and [NoAnswerException]
     * when no answer or no final receipt comes.
     */
    fun answer(sessionId: String, requestId: String, answer: String) {
        val request = AnswerRequest.newBuilder().setId(sessionId).setRequestId(requestId).setAnswer(answer).build()
        val sent = receipts.send(ClientMessageProto.newBuilder().setAnswer(request).build())
        runBlocking { receipts.awaitFinal(sent.id, standardReadTimeoutMillis.milliseconds) }
    }

    /**
     * Takes the open question named here off the owner's list until [bringBack]. [kind] is "pane" for a tmux pane, with
     * [host] the host it runs on, [questionHash] its question hash and [changed] when it started waiting; "headless" for
     * a headless session, with [requestId] its open request and an empty [host]. A refused not-now answers
     * [StepCallResult.Refused].
     */
    fun notNow(
        kind: String,
        id: String,
        host: String,
        requestId: String,
        questionHash: String,
        changed: Long,
    ): StepCallResult {
        val request = NotNowRequest.newBuilder()
            .setKind(kind)
            .setId(id)
            .setHost(host)
            .setRequestId(requestId)
            .setQuestionHash(questionHash)
            .setChanged(changed)
            .build()
        return stepCall { call(write = true) { standard.control.notNow(request, CLIENT_HEADERS) } }
    }

    /**
     * Puts back the question [notNow] took off the owner's list, named the same way. A refused bring-back answers
     * [StepCallResult.Refused].
     */
    fun bringBack(
        kind: String,
        id: String,
        host: String,
        requestId: String,
        questionHash: String,
        changed: Long,
    ): StepCallResult {
        val request = BringBackRequest.newBuilder()
            .setKind(kind)
            .setId(id)
            .setHost(host)
            .setRequestId(requestId)
            .setQuestionHash(questionHash)
            .setChanged(changed)
            .build()
        return stepCall { call(write = true) { standard.control.bringBack(request, CLIENT_HEADERS) } }
    }

    /**
     * Denies the open question named here and ends its turn, named as [notNow] names it, but with no changed time. A
     * refused decline answers [StepCallResult.Refused].
     */
    fun decline(kind: String, id: String, host: String, requestId: String, questionHash: String): StepCallResult {
        val request = DeclineRequest.newBuilder()
            .setKind(kind)
            .setId(id)
            .setHost(host)
            .setRequestId(requestId)
            .setQuestionHash(questionHash)
            .build()
        return stepCall { call(write = true) { standard.control.decline(request, CLIENT_HEADERS) } }
    }

    /** Interrupts the turn a headless session is running. Returns the texts the server answers, in send order. */
    fun interrupt(sessionId: String): List<String> {
        val request = InterruptRequest.newBuilder().setId(sessionId).build()
        return call(write = true) { standard.control.interrupt(request, CLIENT_HEADERS) }.textsList.toList()
    }

    /**
     * Cancels the queued owner message [promptId] of a headless session. Returns the texts the server answers, which
     * are empty when Claude already took the message.
     */
    fun withdraw(sessionId: String, promptId: String): List<String> {
        val request = WithdrawRequest.newBuilder().setId(sessionId).setPromptId(promptId).build()
        return call(write = true) { standard.control.withdraw(request, CLIENT_HEADERS) }.textsList.toList()
    }

    /**
     * Takes back the messages Claude Code's queue holds for the pane [paneId] on [host]. Returns the text the server
     * answers.
     */
    fun pullQueued(paneId: String, host: String): String {
        val request = PullQueuedRequest.newBuilder().setPane(paneId).setHost(host).build()
        return call(write = true) { standard.panes.pullQueued(request, CLIENT_HEADERS) }.text
    }

    /** Resumes an interrupted headless session's turn. A refused resume answers failed_precondition with the reason. */
    fun resume(sessionId: String) {
        val request = ResumeRequest.newBuilder().setId(sessionId).build()
        call(write = true) { standard.control.resume(request, CLIENT_HEADERS) }
    }

    /** Stops a headless session. */
    fun stop(sessionId: String) {
        val request = StopRequest.newBuilder().setId(sessionId).build()
        call(write = true) { standard.control.stop(request, CLIENT_HEADERS) }
    }

    /** Records that the user has seen a headless session. */
    fun sessionSeen(sessionId: String) {
        val request = SeenRequest.newBuilder().setId(sessionId).build()
        call(write = true) { standard.control.seen(request, CLIENT_HEADERS) }
    }

    /** Holds the labelled step [id]. A refused hold answers [StepCallResult.Refused] with the server's reason. */
    fun holdStep(id: String): StepCallResult {
        val request = StepsHoldRequest.newBuilder().setId(id).build()
        return stepCall { call(write = true) { standard.steps.hold(request, CLIENT_HEADERS) } }
    }

    /** Sends [text] to the labelled step [id] as a nudge. A refused nudge answers [StepCallResult.Refused]. */
    fun nudgeStep(id: String, text: String): StepCallResult {
        val request = StepsNudgeRequest.newBuilder().setId(id).setText(text).build()
        return stepCall { call(write = true) { standard.steps.nudge(request, CLIENT_HEADERS) } }
    }

    /** Stops the labelled step [id]. A refused stop answers [StepCallResult.Refused] with the server's reason. */
    fun stopStep(id: String): StepCallResult {
        val request = StepsStopRequest.newBuilder().setId(id).build()
        return stepCall { call(write = true) { standard.steps.stop(request, CLIENT_HEADERS) } }
    }

    /**
     * Pauses the orreryd epic [id], so its planner starts no turn. A refused pause answers [StepCallResult.Refused].
     */
    fun pauseEpic(id: String): StepCallResult {
        val request = EpicsPauseRequest.newBuilder().setId(id).build()
        return stepCall { call(write = true) { standard.epics.pause(request, CLIENT_HEADERS) } }
    }

    /** Clears the pause of the orreryd epic [id]. A refused resume answers [StepCallResult.Refused]. */
    fun resumeEpic(id: String): StepCallResult {
        val request = EpicsResumeRequest.newBuilder().setId(id).build()
        return stepCall { call(write = true) { standard.epics.resume(request, CLIENT_HEADERS) } }
    }

    /**
     * Stops the orreryd epic [id]: it is paused, and the step of its running turn stops. A refused stop answers
     * [StepCallResult.Refused].
     */
    fun stopEpic(id: String): StepCallResult {
        val request = EpicsStopRequest.newBuilder().setId(id).build()
        return stepCall { call(write = true) { standard.epics.stop(request, CLIENT_HEADERS) } }
    }

    /**
     * Releases the orreryd epic [id], running its release steps. A refused release answers [StepCallResult.Refused], and
     * any other failure throws.
     */
    fun releaseEpic(id: String): StepCallResult {
        val request = EpicsReleaseRequest.newBuilder().setId(id).build()
        return stepCall { call(write = true) { standard.epics.release(request, CLIENT_HEADERS) } }
    }

    /**
     * Closes the orreryd epic [id] as [kind], which is superseded, shipped or abandoned, and [by], the epic that
     * replaces it, which a superseded close requires. A refused close answers [StepCallResult.Refused], and any other
     * failure throws.
     */
    fun closeEpic(id: String, kind: String, by: String): StepCallResult {
        val request = EpicsCloseRequest.newBuilder().setId(id).setKind(kind).setBy(by).build()
        return stepCall { call(write = true) { standard.epics.close(request, CLIENT_HEADERS) } }
    }

    /**
     * Ends the park of the orreryd epic [id], or with [node] set reruns the parked runs of that workflow node. A
     * refused retry answers [StepCallResult.Refused].
     */
    fun retryEpic(id: String, node: String = ""): StepCallResult {
        val request = EpicsRetryRequest.newBuilder().setId(id).setNode(node).build()
        return stepCall { call(write = true) { standard.epics.retry(request, CLIENT_HEADERS) } }
    }

    /**
     * Moves the steering of the orreryd epic [id] to [session], so that session's questions and events are the
     * epic's from now on. A refused move answers [SteerResult.Refused] with the server's reason.
     */
    fun moveEpic(id: String, session: String): SteerResult {
        val request = EpicsMoveRequest.newBuilder().setId(id).setSession(session).build()
        return steerCall {
            call(write = true) { standard.epics.move(request, CLIENT_HEADERS) }
            SteerResult.Steered(session)
        }
    }

    /**
     * Starts a steering session for the orreryd epic [id] and moves the epic's steering to it. The answer names the
     * started session, which is "" when the server started none. A refused continue answers [SteerResult.Refused].
     */
    fun continueEpic(id: String): SteerResult {
        val request = EpicsContinueRequest.newBuilder().setId(id).build()
        return steerCall {
            SteerResult.Steered(call(write = true) { standard.epics.`continue`(request, CLIENT_HEADERS) }.session)
        }
    }

    /**
     * Records [text] as the owner's answer on the orreryd epic [epicId], tied to the question [questionId] names with
     * the choice [choice] (a declared choice's id, or 'other' by default), or as a note with no choice when
     * [questionId] is empty. The answer is a change_answer message through Inbox.Send, which waits for its final receipt.
     * A refused answer answers [StepCallResult.Refused] with the receipt's reason.
     *
     * The answer's decision id is new for each answer, so orreryd takes each as a decision. An answer with no answer
     * throws [NoAnswerException] and keeps its decision id: the next call with the same epic, question, choice as sent
     * and text carries that id, so the repeat is the same decision and goes as the first send. Any other answer
     * forgets it.
     */
    fun answerEpic(epicId: String, questionId: String, text: String, choice: String = CHOICE_OTHER): StepCallResult {
        val sentChoice = if (questionId.isEmpty()) "" else choice
        val key = EpicAnswerKey(epicId, questionId, sentChoice, text)
        // orreryd refuses an empty decision id. A repeat of an answer that got no answer reuses its id; else it is new.
        val decisionId = synchronized(keptEpicAnswers) { keptEpicAnswers[key] } ?: UUID.randomUUID().toString()
        val request = EpicsAnswerRequest.newBuilder()
            .setEpicId(epicId)
            .setId(decisionId)
            .setText(text)
            .setQuestion(questionId)
            .setChoice(sentChoice)
            .build()
        val message = ClientMessageProto.newBuilder().setEpicAnswer(request).build()
        val result = try {
            stepCall { answerThroughInbox(message) }
        } catch (e: NoAnswerException) {
            synchronized(keptEpicAnswers) { keptEpicAnswers[key] = decisionId }
            throw e
        } catch (e: OrreryCallException) {
            forgetEpicAnswer(key)
            throw e
        }
        forgetEpicAnswer(key)
        return result
    }

    private fun forgetEpicAnswer(key: EpicAnswerKey) {
        synchronized(keptEpicAnswers) { keptEpicAnswers.remove(key) }
    }

    /**
     * Records that the owner saw the orreryd epic [id], so its seen mark is the time of this call. A refused seen
     * answers [StepCallResult.Refused].
     */
    fun seeEpic(id: String): StepCallResult {
        val request = EpicsSeenRequest.newBuilder().setId(id).build()
        return stepCall { call(write = true) { standard.epics.seen(request, CLIENT_HEADERS) } }
    }

    /**
     * Archives the list row of [kind] (epic, session or headless) named [id], and no other row. A refused archive answers
     * [StepCallResult.Refused].
     */
    fun archive(kind: String, id: String): StepCallResult {
        val request = EpicsArchiveRequest.newBuilder().setKind(kind).setId(id).build()
        return stepCall { call(write = true) { standard.epics.archive(request, CLIENT_HEADERS) } }
    }

    /**
     * Unarchives the list row of [kind] (epic, session or headless) named [id], and no other row. A refused unarchive
     * answers [StepCallResult.Refused].
     */
    fun unarchive(kind: String, id: String): StepCallResult {
        val request = EpicsUnarchiveRequest.newBuilder().setKind(kind).setId(id).build()
        return stepCall { call(write = true) { standard.epics.unarchive(request, CLIENT_HEADERS) } }
    }

    /**
     * Sets the title of the tmux pane [pane] on [host] to [title], in the owner's words. A refused rename answers
     * [StepCallResult.Refused] with the server's reason; a write that gets no answer throws, as the other writes do.
     */
    fun renamePane(host: String, pane: String, title: String): StepCallResult {
        val request = PanesRenameRequest.newBuilder().setHost(host).setPane(pane).setTitle(title).build()
        return renameCall { call(write = true) { standard.panes.rename(request, CLIENT_HEADERS) } }
    }

    /**
     * Sets the title of the headless session [id] to [title], in the owner's words. A refused rename answers
     * [StepCallResult.Refused] with the server's reason; a write that gets no answer throws, as the other writes do.
     */
    fun renameSession(id: String, title: String): StepCallResult {
        val request = RenameRequest.newBuilder().setId(id).setTitle(title).build()
        return renameCall { call(write = true) { standard.control.rename(request, CLIENT_HEADERS) } }
    }

    fun registerPush(endpoint: String, p256dh: String, auth: String) {
        val request = RegisterRequest.newBuilder().setEndpoint(endpoint).setP256Dh(p256dh).setAuth(auth).build()
        call(write = true) { standard.push.register(request, CLIENT_HEADERS) }
    }

    fun unregisterPush(endpoint: String) {
        val request = UnregisterRequest.newBuilder().setEndpoint(endpoint).build()
        call(write = true) { standard.push.unregister(request, CLIENT_HEADERS) }
    }

    private fun textRequest(paneId: String, host: String, text: String): SendTextRequest =
        SendTextRequest.newBuilder().setPane(paneId).setHost(host).setText(text).build()

    private fun EpicProto.toEpicRow(): EpicRow =
        EpicRow(
            id = id,
            repository = repository,
            slug = slug,
            outcome = outcome,
            changed = changed,
            live = live,
            runningSteps = runningStepsList.map { it.toStepRow() },
            endedSteps = endedSteps,
            phaseAt = phaseAt,
            seen = seen,
            archived = archived,
            steering = steering,
            path = path,
            paused = paused,
            pauseSource = pauseSource,
            parked = parked,
            openQuestions = openQuestions,
            host = host,
            created = created,
            releaseTag = releaseTag,
        )

    private fun ContractProto.toContractRow(): ContractRow =
        ContractRow(
            id = id,
            repository = repository,
            title = title,
            care = care,
            state = state,
            version = version,
            openDecisions = openDecisions,
            conversation = conversation,
            created = created,
            changed = changed,
        )

    private fun DesignProto.toDesignRow(): DesignRow =
        DesignRow(
            id = id,
            title = title,
            conversation = conversation,
            created = created,
            ofOne = ofOne,
            state = state,
            contracts = contractsList.map { it.toDesignContractRow() },
            idea = idea,
            ideaMessages = ideaMessagesList.toList(),
            ideaWriter = ideaWriter,
            ideaTime = ideaTime,
            drafts = draftsList.map { it.toDesignDraftRow() },
        )

    private fun DesignDraftProto.toDesignDraftRow(): DesignDraftRow =
        DesignDraftRow(
            id = id,
            title = title,
            repository = repository,
            care = care,
            created = created,
            updated = updated,
            after = afterList.toList(),
            startsAfter = startsAfterList.map { DesignStartAfterRow(after = it.after, reason = it.reason) },
        )

    private fun DesignContractProto.toDesignContractRow(): DesignContractRow =
        DesignContractRow(
            id = id,
            title = title,
            repository = repository,
            state = state,
            position = position,
            after = afterList.toList(),
            epic = epic,
            epicPhase = epicPhase,
            startsAfter = startsAfterList.map { DesignStartAfterRow(after = it.after, reason = it.reason) },
        )

    private fun ContractVersionProto.toContractVersionRow(): ContractVersionRow =
        ContractVersionRow(
            version = version,
            contract = contract.toEpicContractRow(),
            requirements = requirementsList.map { it.toEpicRequirementRow() },
            decisions = decisionsList.map { it.toContractDecisionRow() },
            words = words,
            writer = writer,
            time = time,
            changedRows = changedRowsList.toList(),
            changedSections = changedSectionsList.toList(),
            readBy = readByList.toList(),
        )

    private fun ContractDecisionProto.toContractDecisionRow(): ContractDecisionRow =
        ContractDecisionRow(
            id = id,
            question = question,
            options = optionsList.toList(),
            recommendation = recommendation,
            reason = reason,
            row = row,
            answer = answer,
        )

    private fun ContractStateChangeProto.toContractStateRow(): ContractStateRow =
        ContractStateRow(
            state = state,
            version = version,
            by = by,
            session = session,
            words = words,
            time = time,
            maker = if (hasMaker()) maker.toRecordMakerRow() else null,
        )

    private fun RecordMakerProto.toRecordMakerRow(): RecordMakerRow =
        RecordMakerRow(kind = kind, quote = quote, reason = reason, delegation = delegation, session = session)

    private fun DesignApproachProto.toDesignApproachRow(): DesignApproachRow =
        DesignApproachRow(
            seq = seq,
            name = name,
            shape = shape,
            cost = cost,
            wins = wins,
            loses = loses,
            reconsider = reconsider,
            research = researchList.toList(),
            recommended = recommended,
            reason = reason,
            time = time,
        )

    private fun DesignChoiceProto.toDesignChoiceRow(): DesignChoiceRow =
        DesignChoiceRow(
            approach = approach,
            words = words,
            maker = if (hasMaker()) maker.toRecordMakerRow() else null,
            time = time,
        )

    private fun DesignLogLineProto.toDesignLogRow(): DesignLogRow =
        DesignLogRow(
            seq = seq,
            time = time,
            maker = if (hasMaker()) maker.toRecordMakerRow() else null,
            session = session,
            what = what,
            ids = idsList.toList(),
            words = words,
            place = place,
        )

    private fun DesignDecisionProto.toDesignDecisionRow(): DesignDecisionRow =
        DesignDecisionRow(kind = kind, ref = ref, text = text, reason = reason, time = time, contract = contract)

    private fun DesignDelegationProto.toDesignDelegationRow(): DesignDelegationRow =
        DesignDelegationRow(
            seq = seq,
            kinds = kindsList.toList(),
            message = message,
            session = session,
            time = time,
            decisions = decisionsList.map { it.toDesignDecisionRow() },
        )

    private fun DesignStageProto.toDesignStageRow(designId: String): DesignStageRow =
        DesignStageRow(
            steps = stepsList.map { it.toDesignStepRow() },
            questions = questionsList.map { it.toDesignQuestionRow(designId) },
            ledger = ledgerList.map { it.toDesignLedgerItemRow() },
            frozen = frozen,
            discoveryCounted = discoveryCounted,
            closureCounted = closureCounted,
        )

    private fun DesignStepProto.toDesignStepRow(): DesignStepRow =
        DesignStepRow(
            step = step,
            kind = kind,
            subject = subject,
            created = created,
            status = status,
            report = report,
            verdict = verdict,
            counted = counted,
            ended = ended,
            reason = reason,
            reads = readsList.map { DesignStepReadRow(contract = it.contract, version = it.version) },
            steelman = if (hasSteelman()) steelman.toDesignSteelmanReturnRow() else null,
            became = becameList.map { DesignStepBecameRow(contract = it.contract, row = it.row, text = it.text) },
            doing = doing,
        )

    private fun DesignSteelmanReturnProto.toDesignSteelmanReturnRow(): DesignSteelmanReturnRow =
        DesignSteelmanReturnRow(
            status = status,
            pass = pass,
            verdict = verdict,
            strongestCase = strongestCase,
            strongestAlternative = strongestAlternative,
            evidenceAndCoverage = evidenceAndCoverage,
            notInspected = notInspected,
            asksFor = asksFor,
            blockedOn = blockedOn,
            findings = findingsList.map {
                DesignSteelmanFindingRow(
                    id = it.id,
                    contract = it.contract,
                    impact = it.impact,
                    evidence = it.evidence,
                    change = it.change,
                    affects = it.affectsList.map { ref -> DesignRowRefRow(contract = ref.contract, row = ref.row) },
                )
            },
            ledger = ledgerList.map { DesignSteelmanWordRow(id = it.id, word = it.word, note = it.note) },
            concerns = concernsList.map {
                DesignSteelmanConcernRow(
                    id = it.id,
                    contract = it.contract,
                    text = it.text,
                    evidence = it.evidence,
                    change = it.change,
                    affects = it.affectsList.map { ref -> DesignRowRefRow(contract = ref.contract, row = ref.row) },
                )
            },
        )

    private fun DesignQuestionProto.toDesignQuestionRow(designId: String): DesignQuestionRow =
        DesignQuestionRow(
            design = designId,
            id = id,
            contract = contract,
            text = text,
            options = optionsList.toList(),
            recommendation = recommendation,
            asked = asked,
            answer = answer,
            accepted = accepted,
            maker = if (hasMaker()) maker.toRecordMakerRow() else null,
            answered = answered,
            choices = choicesList.map { DesignOptionRow(label = it.label, description = it.description) },
            reason = reason,
            concerns = concernsList.map { DesignRowRefRow(contract = it.contract, row = it.row) },
            place = place,
        )

    private fun DesignLedgerItemProto.toDesignLedgerItemRow(): DesignLedgerItemRow =
        DesignLedgerItemRow(
            id = id,
            contract = contract,
            origin = origin,
            impact = impact,
            evidence = evidence,
            change = change,
            disposition = disposition,
            reason = reason,
            boundary = boundary,
            maker = if (hasMaker()) maker.toRecordMakerRow() else null,
            closureWord = closureWord,
            closureNote = closureNote,
            affects = affectsList.map { DesignRowRefRow(contract = it.contract, row = it.row) },
            question = question,
            dispositions = dispositionsList.map { it.toDesignDispositionRow() },
            revised = revised,
            disposed = disposed,
        )

    private fun DesignDispositionProto.toDesignDispositionRow(): DesignDispositionRow =
        DesignDispositionRow(
            disposition = disposition,
            reason = reason,
            boundary = boundary,
            revised = revised,
            maker = if (hasMaker()) maker.toRecordMakerRow() else null,
            time = time,
        )

    private fun ContractsGetResponse.toContractStageRow(): ContractStageRow =
        ContractStageRow(
            working = if (hasWorking()) working.toContractWorkingRow() else null,
            refusals = refusalsList.map { it.toContractRefusalRow() },
            writes = rowsList.map { it.toContractRowWriteRow() },
            left = leftList.map { it.toContractLeftRow() },
            work = workList.map { it.toContractRequirementWorkRow() },
            shown = shownList.map { it.toContractShownRow() },
            rated = ratedList.map { it.toContractFailureRatedRow() },
        )

    private fun ContractFailureRatedProto.toContractFailureRatedRow(): ContractFailureRatedRow =
        ContractFailureRatedRow(
            row = row,
            seq = seq,
            version = version,
            maker = if (hasMaker()) maker.toRecordMakerRow() else null,
            writer = writer,
            words = words,
            time = time,
        )

    private fun ContractWorkingProto.toContractWorkingRow(): ContractWorkingRow =
        ContractWorkingRow(
            version = version,
            contract = contract.toEpicContractRow(),
            requirements = requirementsList.map { it.toEpicRequirementRow() },
            decisions = decisionsList.map { it.toContractDecisionRow() },
            writer = writer,
            updated = updated,
            changedRows = changedRowsList.toList(),
        )

    private fun ContractRefusalProto.toContractRefusalRow(): ContractRefusalRow =
        ContractRefusalRow(seq = seq, version = version, field = field, text = text, session = session, time = time)

    private fun ContractRowWriteProto.toContractRowWriteRow(): ContractRowWriteRow =
        ContractRowWriteRow(
            seq = seq,
            version = version,
            row = row,
            action = action,
            depends = depends,
            words = words,
            maker = if (hasMaker()) maker.toRecordMakerRow() else null,
            time = time,
        )

    private fun ContractLeftProto.toContractLeftRow(): ContractLeftRow =
        ContractLeftRow(kind = kind, ref = ref, text = text)

    private fun ContractRequirementWorkProto.toContractRequirementWorkRow(): ContractRequirementWorkRow =
        ContractRequirementWorkRow(
            id = id,
            text = text,
            state = state,
            tasks = tasksList.map { it.toContractRequirementTaskRow() },
            proof = if (hasProof()) proof.toEvidenceRunRow() else null,
        )

    private fun ContractRequirementTaskProto.toContractRequirementTaskRow(): ContractRequirementTaskRow =
        ContractRequirementTaskRow(id = id, title = title, status = status, place = place)

    private fun ContractShownProto.toContractShownRow(): ContractShownRow =
        ContractShownRow(version = version, row = row, time = time)

    private fun EpicRequirementProto.toEpicRequirementRow(): EpicRequirementRow =
        EpicRequirementRow(
            id = id,
            text = text,
            evidence = evidence,
            kind = kind,
            conclusion = conclusion,
            runs = runsList.map { it.toEvidenceRunRow() },
            state = state,
            capture = captureList.toList(),
            tests = testsList.toList(),
        )

    private fun EvidenceRunProto.toEvidenceRunRow(): EvidenceRunRow =
        EvidenceRunRow(
            id = id,
            phase = phase,
            source = source,
            state = state,
            exit = exit,
            timedOut = timedOut,
            notCaptured = notCaptured,
            verdict = verdict,
            judgeReason = judgeReason,
            passed = passed,
            revision = revision,
            created = created,
            ended = ended,
            logBytes = logBytes,
            stderrBytes = stderrBytes,
            artifacts = artifactsList.map { it.toEvidenceArtifactRow() },
            item = item,
            judgeStep = judgeStep,
        )

    private fun EvidenceArtifactProto.toEvidenceArtifactRow(): EvidenceArtifactRow =
        EvidenceArtifactRow(path = path, state = state, size = size, mediaType = mediaType)

    private fun EpicHistoryEntryProto.toEpicHistoryRow(): EpicHistoryRow {
        val row = EpicHistoryRow(
            time = time,
            cursor = cursor,
            kind = "",
            sentence = sentence,
            runs = runsList.map { it.toEvidenceRunRow() },
        )
        return when {
            hasTurn() -> row.copy(kind = "turn", turn = turn.toEpicTurnRow())
            hasTrigger() -> row.copy(kind = "trigger", trigger = trigger.toEpicTriggerRow())
            hasStep() -> row.copy(kind = "step", step = step.toStepRow())
            hasEvidence() -> row.copy(kind = "evidence", evidence = evidence.toEvidenceRunRow())
            hasDecision() -> row.copy(kind = "decision", decision = decision.toEpicDecisionRow())
            hasTell() -> row.copy(kind = "tell", tell = tell.toEpicTellRow())
            else -> row
        }
    }

    private fun EpicTurnProto.toEpicTurnRow(): EpicTurnRow =
        EpicTurnRow(
            seq = seq,
            step = step,
            state = state,
            reason = reason,
            outline = outline,
            outcome = outcome,
            decisions = decisionsList.toList(),
            started = started,
            ended = ended,
        )

    private fun EpicTriggerProto.toEpicTriggerRow(): EpicTriggerRow =
        EpicTriggerRow(id = id, cause = cause, state = state, turn = turn, created = created)

    private fun EpicDecisionProto.toEpicDecisionRow(): EpicDecisionRow =
        EpicDecisionRow(
            seq = seq,
            id = id,
            text = text,
            time = time,
            question = question,
            by = by,
            session = session,
        )

    private fun EpicTellProto.toEpicTellRow(): EpicTellRow =
        EpicTellRow(seq = seq, text = text, at = at, told = told)

    private fun EpicStepProto.toStepRow(): StepRow =
        StepRow(
            id = id,
            task = task,
            agent = agent,
            end = end,
            status = status,
            held = held,
            started = started,
            ended = ended,
            doing = doing,
            checks = checksList.map { it.toStepCheckRow() },
            reason = reason,
            stage = stage,
            stageStarted = stageStarted,
            limited = limited,
            limitKind = limitKind,
            limitResets = limitResets,
            readOnly = readOnly,
            role = role,
            summary = summary,
            gateName = gateName,
            verdicts = verdictsList.map { it.toStepVerdictRow() },
            purpose = purpose,
            host = host,
            harness = harness,
            model = model,
        )

    private fun EpicStepCheckProto.toStepCheckRow(): StepCheckRow =
        StepCheckRow(
            round = round,
            name = name,
            ok = ok,
            stdout = stdout,
            stderr = stderr,
            detail = detail,
            tailStdout = tailStdout,
            tailStderr = tailStderr,
        )

    private fun EpicStepVerdictProto.toStepVerdictRow(): StepVerdictRow =
        StepVerdictRow(round = round, verdict = verdict, reason = reason)

    private fun EpicBuildTaskProto.toEpicBuildTaskRow(): EpicBuildTaskRow =
        EpicBuildTaskRow(
            id = id,
            title = title,
            status = status,
            stage = stage,
            red = if (hasRed()) red.toEvidenceRunRow() else null,
            green = if (hasGreen()) green.toEvidenceRunRow() else null,
            requirements = requirementsList.toList(),
            reviews = reviewsList.map { it.toTaskReviewRow() },
            place = place,
            tone = tone,
        )

    private fun EpicTaskReviewProto.toTaskReviewRow(): TaskReviewRow =
        TaskReviewRow(
            attempt = attempt,
            gate = gate,
            step = step,
            verdict = verdict,
            findings = findingsList.map { it.toTaskFindingRow() },
            reason = reason,
        )

    private fun EpicTaskFindingProto.toTaskFindingRow(): TaskFindingRow =
        TaskFindingRow(
            id = id,
            claim = claim,
            location = location,
            step = step,
            result = result,
            reason = reason,
        )

    private fun EpicQuestionProto.toEpicQuestionRow(): EpicQuestionRow =
        EpicQuestionRow(
            id = id,
            text = text,
            turn = turn,
            asked = asked,
            choices = choicesList.map { EpicQuestionChoiceRow(id = it.id, does = it.does) },
            recommendedChoice = recommendation.choice,
            recommendedWhy = recommendation.why,
            escalated = escalated,
            escalationReason = escalationReason,
            escalationBy = escalationBy,
            escalationSession = escalationSession,
            steererHeld = steererHeld,
            offersOther = offersOther,
        )

    private fun EpicContractProto.toEpicContractRow(): EpicContractRow =
        EpicContractRow(
            title = title,
            approved = approved,
            intent = intent,
            failures = failuresList.map { it.toEpicFailureRow() },
            care = care,
            additions = additionsList.map { it.toEpicAdditionRow() },
            premises = premisesList.map { it.toEpicPremiseRow() },
            exclusions = exclusionsList.toList(),
            approach = approach,
            alternatives = alternativesList.map { it.toEpicAlternativeRow() },
            releaseSteps = releaseStepsList.map { it.toEpicReleaseStepRow() },
            releaseThen = releaseThen,
            checks = checks,
            base = base,
            accepted = accepted,
        )

    private fun EpicFailureProto.toEpicFailureRow(): EpicFailureRow =
        EpicFailureRow(id = id, text = text, rating = rating, response = response, verb = verb)

    private fun EpicAdditionProto.toEpicAdditionRow(): EpicAdditionRow =
        EpicAdditionRow(location = location, what = what, why = why, cost = cost)

    private fun EpicPremiseProto.toEpicPremiseRow(): EpicPremiseRow =
        EpicPremiseRow(id = id, text = text, ifWrong = ifWrong, survives = if (hasSurvives()) survives else null)

    private fun EpicAlternativeProto.toEpicAlternativeRow(): EpicAlternativeRow =
        EpicAlternativeRow(alternative = alternative, whyNot = whyNot, reconsider = reconsider)

    private fun PoolStatusProto.toPool(): Pool =
        Pool(
            name = name,
            host = host,
            cap = cap,
            members = membersList.map { it.toPoolMember() },
            waiters = waitersList.map { it.toWaiter() },
        )

    private fun PoolMemberStatusProto.toPoolMember(): PoolMember =
        PoolMember(
            name = name,
            state = state,
            holder = if (hasHolder()) holder.toHolder() else null,
            heldSince = heldSince,
        )

    private fun PoolHolderProto.toHolder(): Holder =
        Holder(project = project, command = commandList.toList(), since = since, stopping = stopping)

    private fun PoolWaiterProto.toWaiter(): Waiter =
        Waiter(position = position, project = project, command = commandList.toList(), count = count, since = since)

    private fun PoolHoldProto.toHold(): Hold = Hold(member = member, host = host, since = since)

    private fun AccountProto.toLlmAccount(): LlmAccount =
        LlmAccount(
            id = id, name = name, provider = provider, plan = plan, fingerprint = fingerprint, created = created,
            lastPingAt = if (hasLastPingAt()) lastPingAt else null, accessStatus = accessStatus, kind = kind,
        )

    private fun UsageSessionTotalProto.toUsageTotal(): UsageTotal =
        UsageTotal(
            model = model,
            agentType = agentType,
            requests = requests,
            inputTokens = inputTokens,
            outputTokens = outputTokens,
            cacheReadTokens = cacheReadTokens,
            cacheWriteTokens = cacheWriteTokens,
            billedNanoUsd = billedCostNanoUsd,
            listNanoUsd = listCostNanoUsd,
            listInputNanoUsd = if (hasListInputNanoUsd()) listInputNanoUsd else null,
            listOutputNanoUsd = if (hasListOutputNanoUsd()) listOutputNanoUsd else null,
            listCacheReadNanoUsd = if (hasListCacheReadNanoUsd()) listCacheReadNanoUsd else null,
            listCacheWriteNanoUsd = if (hasListCacheWriteNanoUsd()) listCacheWriteNanoUsd else null,
        )

    private fun UsageEpicSessionProto.toEpicUsageSession(): EpicUsageSession =
        EpicUsageSession(session = session, shared = shared, totals = totalsList.map { it.toUsageTotal() })

    /** An unset utilization or reset is null, not the proto's zero. */
    private fun UsageReadingProto.toUsageReadingRow(): UsageReadingRow =
        UsageReadingRow(
            account = account,
            claim = claim,
            utilization = if (hasUtilization()) utilization else null,
            reset = if (hasReset()) reset else null,
            status = status,
            observed = observed,
            dropped = dropped,
        )

    private fun UsageSeatSpendProto.toSeatSpendRow(): SeatSpendRow =
        SeatSpendRow(
            seat = seat,
            billedNanoUsd = billedCostNanoUsd,
            listNanoUsd = listCostNanoUsd,
            unknownCostRequests = unknownCostRequests,
        )

    private fun RouteRegistryProto.toLlmRoutes(): LlmRoutes =
        LlmRoutes(
            defaultContext = defaultContext,
            seats = seatsList.map { it.toLlmSeat() },
            contexts = contextsList.map { it.toLlmContext() },
        )

    private fun RouteSeatProto.toLlmSeat(): LlmSeat =
        LlmSeat(
            id = id,
            authMode = authMode,
            upstream = upstream,
            model = model,
            billing = billing,
            speed = speed,
            awsProfile = awsProfile,
            awsRegion = awsRegion,
            modelMapEnvFile = modelMapEnvFile,
        )

    private fun RouteContextProto.toLlmContext(): LlmContext =
        LlmContext(id = id, defaultSeat = defaultSeat, models = modelsMap.toMap())

    private fun PaneProto.toPane(): Pane =
        Pane(
            id = id,
            host = host,
            session = session,
            window = window,
            pane = pane,
            cwd = cwd,
            command = command,
            state = state,
            summary = summary,
            label = label,
            changed = changed,
            seen = seen,
            question = question,
            questionHash = questionHash,
            tool = tool,
            newestReply = newestReply,
            lastTurnEnd = lastTurnEnd,
            orreryId = orreryId,
            putOff = putOff,
            unbound = unbound,
            claudeSession = claudeSession,
            unreachable = unreachable,
            conversationSummary = conversationSummary,
        )

    /** A headless session as the pane list shows it: its id is the session's, and it has no tmux pane. */
    private fun HeadlessSessionProto.toHeadlessPane(): Pane =
        Pane(
            id = id,
            host = host,
            session = "",
            window = 0,
            pane = 0,
            cwd = dir,
            command = "",
            state = state,
            summary = summary,
            label = label,
            changed = changed,
            seen = seen,
            question = question,
            questionHash = "",
            newestReply = newestReply,
            headless = true,
            archived = archived,
            orreryId = id,
            putOff = putOff,
            ended = ended,
            endedAt = endedAt,
            started = started,
            conversationSummary = conversationSummary,
            context = if (hasContextFigure()) contextFigure.toConversationContext() else null,
            harness = harness,
            model = model,
        )

    private fun ConversationItemProto.toConversationItem(): ConversationItem =
        ConversationItem(
            kind = kind,
            time = time,
            text = text,
            tool = tool,
            input = input,
            id = id,
            error = error,
            notice = notice,
            trigger = trigger,
            tokens = tokens,
            promptId = promptId,
            contract = contract,
            sender = sender,
            round = round,
            epic = epic,
            stepFacts = if (hasStepFacts()) stepFacts.toStepFacts() else null,
            added = added,
            removed = removed,
            client = client,
            design = design.design,
            designWhat = design.what,
            designIds = design.idsList.toList(),
            parent = parent,
            message = message,
            seconds = seconds,
            blockedSeconds = blockedSeconds,
            command = command,
        )

    private fun StepFactsProto.toStepFacts(): StepFacts =
        StepFacts(
            rounds = rounds,
            seconds = seconds,
            counted = counted,
            files = files,
            added = added,
            removed = removed,
        )

    private fun WaitingMessage.toWaitingItem(): WaitingItem =
        WaitingItem(text = text, time = time, canceled = canceled)

    private fun PendingEventProto.toPendingItem(): PendingItem =
        PendingItem(id = id, kind = kind, waits = waits)

    private fun QueuedMessageProto.toQueuedItem(): QueuedItem =
        QueuedItem(promptId = promptId, text = text, state = state, waits = waits)

    private fun ConversationContextProto.toConversationContext(): ConversationContext =
        ConversationContext(tokens = tokens, window = window)

    private fun BackgroundTaskProto.toBackgroundTask(): BackgroundTask =
        BackgroundTask(
            id = id,
            type = type,
            status = status,
            description = description,
            toolUseId = toolUseId,
            subagentType = subagentType,
            activity = activity,
            started = started,
            ended = ended,
            design = if (hasDesign()) design.design else "",
        )

    private fun ConversationStateProto.toConversationState(pane: Pane?, request: SessionRequest?): ConversationState =
        ConversationState(
            origin = origin,
            goal = goal,
            waiting = waitingList.map { it.toWaitingItem() },
            context = if (hasContext()) context.toConversationContext() else null,
            pane = pane,
            request = request,
            interrupting = interrupting,
            interruptingSince = interruptingSince,
            turnSince = turnSince,
            pending = pendingList.map { it.toPendingItem() },
            background = backgroundList.map { it.toBackgroundTask() },
            blocking = if (hasBlocking()) blocking.toBlockingCall() else null,
        )

    private fun BlockingCallProto.toBlockingCall(): BlockingCall =
        BlockingCall(toolUseId = toolUseId, tool = tool, label = label, start = start, seconds = seconds)

    private fun WatchConversationResponse.toConversationDelta(): ConversationDelta =
        ConversationDelta(
            transcript = transcript,
            seq = seq,
            reset = reset,
            items = itemsList.map { it.toConversationItem() },
            oldest = oldest,
            state = if (hasState()) {
                state.toConversationState(
                    pane = if (state.hasPane()) state.pane.toPane() else null,
                    request = null,
                )
            } else {
                null
            },
        )

    private fun SessionsWatchConversationResponse.toSessionConversationDelta(): ConversationDelta =
        ConversationDelta(
            transcript = transcript,
            seq = seq,
            reset = reset,
            items = itemsList.map { it.toConversationItem() },
            oldest = oldest,
            state = if (hasState()) {
                state.toConversationState(
                    pane = if (state.hasSession()) state.session.toHeadlessPane() else null,
                    request = if (state.hasRequest()) state.request.toSessionRequest() else null,
                )
            } else {
                null
            },
            unfinished = unfinishedList.map { it.toUnfinishedText() },
            queued = queuedList.map { it.toQueuedItem() },
        )

    private fun OpenRequestProto.toSessionRequest(): SessionRequest =
        SessionRequest(id = id, kind = kind, question = question, options = optionsList.toList(), putOff = putOff)

    private fun EngineTextProto.toUnfinishedText(): UnfinishedText =
        UnfinishedText(
            messageId = messageId,
            index = index,
            parentToolUseId = parentToolUseId,
            kind = kind,
            text = text,
        )

    /** Records the device this client names with the server, with its push endpoint, or "" for none. */
    fun registerDevice(push: String) {
        val named = namedDevice()
        val request = DevicesRegisterRequest.newBuilder()
            .setId(named.id)
            .setKind(DeviceKind.DEVICE_KIND_ANDROID)
            .setName(named.name)
            .setPush(push)
            .build()
        // Not [call]: a refusal of this Register starts no Register of its own.
        when (val response = runBlocking { standard.devices.register(request, CLIENT_HEADERS) }) {
            is ResponseMessage.Success -> Unit
            is ResponseMessage.Failure -> throw failure(response.cause, write = true)
        }
    }

    /** Sends [message] as an inbox message, and returns its receipt in the state it had reached when the server answered. */
    fun sendInboxMessage(message: ClientMessageProto): MessageReceipt {
        val request = InboxSendRequest.newBuilder().setMessage(message).build()
        return call(write = true) { standard.inbox.send(request, CLIENT_HEADERS) }.receipt.toMessageReceipt()
    }

    /**
     * The inbox items after [after], as a stream in sequence order. The stream sends a keepalive when no item waits, and
     * ends when the device or the server goes; a failure is thrown as a call's failure is.
     */
    fun takeInbox(after: Long): Flow<InboxItem> {
        val request = InboxTakeRequest.newBuilder().setAfter(after).build()
        return serverFlow({ streaming.inbox.take(CLIENT_HEADERS) }, request) { it.toInboxItem() }
    }

    /** The open alerts of the client inbox, as Inbox.List answers them. */
    fun listInbox(): List<InboxAlert> {
        val response = call(write = false) { standard.inbox.list(InboxListRequest.getDefaultInstance(), CLIENT_HEADERS) }
        return response.alertsList.map { it.toInboxAlert() }
    }

    /**
     * Acks the inbox items through [through], the place the device has read each conversation to, and the [alerts] the
     * device has reached for each alert.
     */
    fun ackInbox(through: Long, conversations: List<ConversationAck>, alerts: List<AlertAck> = emptyList()) {
        val request = InboxAckRequest.newBuilder()
            .setThrough(through)
            .addAllConversations(conversations.map { it.toConversationAckProto() })
            .addAllAlerts(alerts.map { it.toAlertAckProto() })
            .build()
        call(write = true) { standard.inbox.ack(request, CLIENT_HEADERS) }
    }

    /** The events with a seq after [after], as a stream in seq order, until the server or this client goes. */
    fun watchEvents(after: Long): Flow<OrreryEvent> = watchMessages(after).map { it.toOrreryEvent() }

    /** The messages of Events.Watch after [after], whole, so a reader sees each event's payload, not only its case. */
    internal fun watchMessages(after: Long): Flow<WatchResponse> {
        val request = WatchRequest.newBuilder().setAfter(after).build()
        return serverFlow({ streaming.events.watch(CLIENT_HEADERS) }, request) { it }
    }

    /** Reports how long ago the device's newest input was, by its own clock, and whether the app is in the foreground. */
    fun reportPresence(inputAgeMillis: Long, foreground: Boolean) {
        val request = PresenceReportRequest.newBuilder()
            .setInputAgeMs(inputAgeMillis)
            .setForeground(foreground)
            .build()
        call(write = true) { standard.presence.report(request, CLIENT_HEADERS) }
    }

    /** The newest event seq the tracked sessions reflect, from Sessions.List; 0 when the server has no session list. */
    fun sessionsSeq(): Long {
        val response = try {
            call(write = false) { standard.sessions.list(ListRequest.getDefaultInstance(), CLIENT_HEADERS) }
        } catch (e: OrreryCallException) {
            if (e.code in ABSENT_LIST) return 0L else throw e
        }
        return response.seq
    }

    /** The device this client names, for the calls that name one: a client without a device has none to name. */
    private fun namedDevice(): ClientDevice = checkNotNull(device) { "this client names no device" }

    /** Load a working-directory image without sending the device header through redirects. */
    internal fun conversationImage(session: String, host: String, pane: String, path: String): ByteArray? {
        val url = root.toHttpUrl().newBuilder().addPathSegment("conversation-image")
            .addQueryParameter("session", session).addQueryParameter("host", host)
            .addQueryParameter("pane", pane).addQueryParameter("path", path).build()
        val request = Request.Builder().url(url).header("X-Orrery-Client", CLIENT_HEADER).build()
        return http.newBuilder().followRedirects(false).build().newCall(request).execute().use {
            if (it.isSuccessful) it.body.bytes() else null
        }
    }

    /** This request with the X-Orrery-Device header of the device this client names, or unchanged when it names none. */
    private fun Request.withDeviceHeader(): Request =
        device?.let { newBuilder().header(DEVICE_HEADER, it.id).build() } ?: this

    /**
     * Opens the server stream [open], sends it [request], and emits each message as [toItem] maps it, in order. The stream
     * closes with the flow, and a failure is thrown as a call's failure is.
     */
    private fun <Req : Any, Resp : Any, T : Any> serverFlow(
        open: suspend () -> ServerOnlyStreamInterface<Req, Resp>,
        request: Req,
        toItem: (Resp) -> T,
    ): Flow<T> = flow {
        val stream = open()
        val responses = stream.responseChannel()
        // The finally also covers the send, so a cancel or a failure while the request is sent closes the stream.
        try {
            withContext(Dispatchers.IO) { stream.sendAndClose(request) }.onFailure {
                throw if (it is IllegalStateException) closedFailure(responses) else streamFailure(it)
            }
            for (message in responses) {
                emit(toItem(message))
            }
        } catch (e: ConnectException) {
            throw failure(e, write = false)
        } finally {
            withContext(NonCancellable + Dispatchers.IO) { responses.cancel() }
        }
    }

    private fun InboxTakeResponseProto.toInboxItem(): InboxItem =
        InboxItem(
            seq = seq,
            entry = when (itemCase) {
                InboxTakeResponseProto.ItemCase.ALERT -> InboxEntry.Alert(alert.toInboxAlert())
                InboxTakeResponseProto.ItemCase.CLEARED ->
                    InboxEntry.Cleared(id = cleared.id, reason = cleared.reason, seen = cleared.seen)
                InboxTakeResponseProto.ItemCase.RECEIPT -> InboxEntry.Receipt(receipt.toMessageReceipt())
                InboxTakeResponseProto.ItemCase.NONE, InboxTakeResponseProto.ItemCase.ITEM_NOT_SET -> InboxEntry.Keepalive
            },
        )

    private fun AlertProto.toInboxAlert(): InboxAlert =
        InboxAlert(
            id = id,
            key = key,
            state = state,
            title = title,
            body = body,
            block = block,
            message = message,
            time = time,
            quiet = quiet,
            seen = seen,
        )

    private fun MessageReceiptProto.toMessageReceipt(): MessageReceipt =
        MessageReceipt(
            id = id,
            state = state.toReceiptState(),
            code = code,
            reason = reason,
            queued = queued,
        )

    private fun ReceiptStateProto.toReceiptState(): ReceiptState = when (this) {
        ReceiptStateProto.RECEIPT_STATE_SENT -> ReceiptState.SENT
        ReceiptStateProto.RECEIPT_STATE_DELIVERED -> ReceiptState.DELIVERED
        ReceiptStateProto.RECEIPT_STATE_FAILED -> ReceiptState.FAILED
        else -> ReceiptState.UNSPECIFIED
    }

    private fun AlertAck.toAlertAckProto(): AlertAckProto =
        AlertAckProto.newBuilder()
            .setAlertId(alertId)
            .setState(state.toAlertAckStateProto())
            .setTime(time)
            .build()

    private fun AlertAckState.toAlertAckStateProto(): AlertAckStateProto = when (this) {
        AlertAckState.DELIVERED -> AlertAckStateProto.ALERT_ACK_STATE_DELIVERED
        AlertAckState.SEEN -> AlertAckStateProto.ALERT_ACK_STATE_SEEN
    }

    private fun ConversationAck.toConversationAckProto(): ConversationAckProto =
        ConversationAckProto.newBuilder()
            .setPane(pane)
            .setHost(host)
            .setSession(session)
            .setTranscript(transcript)
            .setSeq(seq)
            .build()

    private fun WatchResponse.toOrreryEvent(): OrreryEvent =
        OrreryEvent(seq = seq, sessionId = sessionId, payload = eventCase)

    /**
     * Runs one Connect call and returns its message, or throws the exception its failure describes.
     * A tier that cannot be built, because the saved address is not a usable http or https URL, throws
     * an IOException before any request is written, as a bad address did at the base.
     */
    private fun <T> call(write: Boolean, rpc: suspend () -> ResponseMessage<T>): T =
        when (val response = runBlocking { rpc() }) {
            is ResponseMessage.Success -> response.message
            is ResponseMessage.Failure -> throw refused(failure(response.cause, write))
        }

    /**
     * The failure a call ends with. A refusal as unregistered registers the device once before it is surfaced: the call
     * is not retried, and the refusal is the failure the caller sees.
     */
    private fun refused(error: IOException): IOException {
        if (error is OrreryCallException && error.code == UNREGISTERED) registerAfterRefusal()
        return error
    }

    /** Registers the device this client names, after a refusal as unregistered. A Register that fails shows nothing here. */
    private fun registerAfterRefusal() {
        val named = device ?: return
        try {
            registerDevice(named.push)
        } catch (e: IOException) {
            // The refusal the call ends with stands; a Register that fails changes nothing the caller sees.
        }
    }

    /**
     * The exception for a failed call. A transport failure is the IOException itself, except that a
     * write whose request was sent is a [NoAnswerException]. A server answer is an [OrreryCallException].
     */
    private fun failure(error: ConnectException, write: Boolean): IOException {
        val transport = error.exception
        return when {
            transport is RequestSentException -> if (write) NoAnswerException(transport.transport) else transport.transport
            transport is IOException -> transport
            else -> OrreryCallException(error.code, error.message.orEmpty().ifEmpty { error.code.codeName })
        }
    }

    /** The failure a stream's send raised, as a call's failure is: a server answer, or the transport's IOException. */
    private fun streamFailure(error: Throwable): Throwable =
        if (error is ConnectException) refused(failure(error, write = false)) else error

    /**
     * The failure of a send that raised IllegalStateException because its stream was already closed. The stream
     * closes with the failure of the connection, so this waits for that close and maps its cause as [streamFailure]
     * does; a close with no cause is an IOException. No answer can arrive for a request that was not sent.
     */
    private suspend fun closedFailure(responses: ReceiveChannel<*>): Throwable {
        var result = responses.receiveCatching()
        while (!result.isClosed) result = responses.receiveCatching()
        val cause = result.exceptionOrNull() ?: return IOException("the stream closed before its request was sent")
        return streamFailure(cause)
    }

    /**
     * The answer of a step or epic call: [Refused] when the server answered failed_precondition, which carries the
     * reason the call was refused. Any other failure is thrown as [call] throws it.
     */
    private fun stepCall(rpc: () -> Any): StepCallResult =
        try {
            rpc()
            StepCallResult.Landed
        } catch (e: OrreryCallException) {
            if (e.code == Code.FAILED_PRECONDITION) StepCallResult.Refused(e.message.orEmpty()) else throw e
        }

    /**
     * The answer of a rename: [StepCallResult.Refused] with the server's reason when it answered with an error. Any
     * failure that is not a server answer is thrown as [call] throws it.
     */
    private inline fun renameCall(rpc: () -> Any): StepCallResult =
        try {
            rpc()
            StepCallResult.Landed
        } catch (e: OrreryCallException) {
            StepCallResult.Refused(e.message.orEmpty())
        }

    /**
     * The answer of an accept, set aside or reopen: [ContractCallResult.Refused] when the server refused it with one of
     * [CONTRACT_REFUSED], with its reason. Any other failure is thrown as [call] throws it.
     */
    private fun contractCall(rpc: () -> ContractProto): ContractCallResult =
        try {
            ContractCallResult.Done(rpc().toContractRow())
        } catch (e: OrreryCallException) {
            if (e.code in CONTRACT_REFUSED) ContractCallResult.Refused(e.message.orEmpty()) else throw e
        }

    /**
     * The answer of a contract answer that went through Inbox.Send: [ContractCallResult.Done] with the contract [read]
     * gives, and [ContractCallResult.Refused] when the call failed with one of [CONTRACT_REFUSED], with its reason. Any
     * other failure is thrown as [call] throws it.
     */
    private inline fun contractAnswerCall(read: () -> ContractRow): ContractCallResult =
        try {
            ContractCallResult.Done(read())
        } catch (e: OrreryCallException) {
            if (e.code in CONTRACT_REFUSED) ContractCallResult.Refused(e.message.orEmpty()) else throw e
        }

    /**
     * Sends [message] through Inbox.Send and waits for its final receipt, on the standard tier's read timeout. A delivered
     * message returns; a failed one throws the [OrreryCallException] its receipt names, with the receipt's reason, and no
     * answer throws [NoAnswerException].
     */
    private fun answerThroughInbox(message: ClientMessageProto) {
        val sent = receipts.send(message)
        runBlocking { receipts.awaitFinal(sent.id, standardReadTimeoutMillis.milliseconds) }
    }

    /**
     * The answer of an account or route write: [LlmWrite.Done] with the answer, [LlmWrite.Refused] when the server
     * answered with one of [LLM_REFUSED], with its reason, and [LlmWrite.NoAnswer] when no answer came back or the
     * server answered with any other code. A failure that never reached the server is thrown as [call] throws it.
     */
    private inline fun <T> llmWrite(rpc: () -> T): LlmWrite<T> =
        try {
            LlmWrite.Done(rpc())
        } catch (e: OrreryCallException) {
            if (e.code in LLM_REFUSED) LlmWrite.Refused(e.code, e.message.orEmpty()) else LlmWrite.NoAnswer
        } catch (e: NoAnswerException) {
            LlmWrite.NoAnswer
        }

    /**
     * The answer of a move or a continue: [SteerResult.Refused] when the server answered with any code but the ones
     * that mean no answer came back. Those, and every failure that is not a server answer, are thrown as [call]
     * throws them.
     */
    private inline fun steerCall(rpc: () -> SteerResult): SteerResult =
        try {
            rpc()
        } catch (e: OrreryCallException) {
            if (e.code in STEER_NO_ANSWER) throw e else SteerResult.Refused(e.message.orEmpty())
        }

    /** The answer, or null when the server answered not_found. */
    private inline fun <T> notFoundAsNull(read: () -> T): T? =
        try {
            read()
        } catch (e: OrreryCallException) {
            if (e.code == Code.NOT_FOUND) null else throw e
        }

    /** The rows of a list call, or none when the server answered one of [absent]: it has no such rows to list. */
    private inline fun <T> absentAsEmpty(absent: Set<Code> = ABSENT_LIST, read: () -> List<T>): List<T> =
        try {
            read()
        } catch (e: OrreryCallException) {
            if (e.code in absent) emptyList() else throw e
        }
}
