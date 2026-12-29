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
import io.github.joshsymonds.orrery.gen.orrery.v1.EngineText as EngineTextProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ArchiveRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UnarchiveRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.EventsClient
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
import io.github.joshsymonds.orrery.gen.orrery.v1.ProposeRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PresenceClient
import io.github.joshsymonds.orrery.gen.orrery.v1.PresenceReportRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PullQueuedRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PushClient
import io.github.joshsymonds.orrery.gen.orrery.v1.QueuedMessage as QueuedMessageProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ReceiptState as ReceiptStateProto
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
import io.github.joshsymonds.orrery.gen.orrery.v1.StopRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UnregisterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageAccountSnapshot
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageClient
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
import java.util.concurrent.TimeUnit
import javax.net.SocketFactory
import kotlin.time.Duration
import kotlin.time.Duration.Companion.milliseconds

private const val TIMEOUT_MS = 10_000
// Servers record this value on prompts. Phone and web readers use it to identify messages sent from Android.
private const val CLIENT_HEADER = "orrery-android"
private val CLIENT_HEADERS: Map<String, List<String>> = mapOf("X-Orrery-Client" to listOf(CLIENT_HEADER))

/** The header that names the device a request is from, by the id the device minted. A client that names no device sends none. */
private const val DEVICE_HEADER = "X-Orrery-Device"

/** The Connect code that refuses a call as unregistered: the device it names is not registered, so the client registers it once. */
private val UNREGISTERED = Code.UNAUTHENTICATED

/** The answers to a list call (ListHeadless, Sessions.List) that mean the server has no such rows to list. */
private val ABSENT_LIST = setOf(Code.UNAVAILABLE, Code.UNIMPLEMENTED, Code.NOT_FOUND)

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
    val vadaId: String = "",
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
    val goalSummary: String = "",
    val goalActions: List<String> = emptyList(),
    val goalHistory: List<String> = emptyList(),
    /** The row's context figure, read from its transcript; null when none was read, or from an older server. */
    val context: ConversationContext? = null,
    /** A headless session's harness and native model, empty when unknown. */
    val harness: String = "",
    val model: String = "",
    val startFailure: String = "",
    val serviceRole: String = "",
    val repositoryId: String = "",
    val roleStatus: String = "",
    val placementReason: String = "",
    val schedulerHosts: List<SchedulerHost> = emptyList(),
)

data class SchedulerHost(val name: String, val status: String)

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
    /** Who sent a `prompt` item's prompt (`engine`, `owner` or `event`); "" on other kinds or when the prompt was stored without a sender. */
    val sender: String = "",
    /** The lines a `result` item's successful file edit added; 0 otherwise, or from an older server. */
    val added: Long = 0L,
    /** The lines a `result` item's successful file edit removed; 0 otherwise, or from an older server. */
    val removed: Long = 0L,
    /** The X-Orrery-Client of a `prompt` item's prompt, such as orrery-android; "" on other kinds, when none was recorded, or from an older server. */
    val client: String = "",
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
 * "agent" or "shell"; [status] is "running", "done", "failed" or
 * "stopped". [activity] is its latest activity, [subagentType] the sub-agent an agent task runs, and [started] and [ended]
 * are unix seconds, [ended] 0 while it runs.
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
)

/**
 * [waiting] is the queued messages, oldest first, or empty when there are none. [context] is the pane's
 * context usage, or null when the server predates it. [background] is the background tasks
 * the conversation reported, a headless session's or a pane's, or empty when there are none.
 */
data class Conversation(
    val origin: String,
    val items: List<ConversationItem>,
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
data class HostStatus(
    val host: String,
    val stats: List<HostStat>,
    val hosts: List<HostEntry> = emptyList(),
    val defaultHost: String = "",
)

/**
 * Whether [host] is reachable by [hosts]: false only when an entry named [host] is not reachable. A host the list does
 * not name, or an empty list, is reachable.
 */
fun reachableOf(hosts: List<HostEntry>, host: String): Boolean = hosts.none { it.name == host && !it.reachable }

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
 * [observed] is when the reading was taken, in unix seconds, and [dropped] says whether Vada dropped it.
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

/** One host and folder a headless session could start in: the Vada [host] name and the [dir] on it. */
data class StartProposal(val host: String, val dir: String)

/**
 * One notice in the notice history. [pane], [session], [alert] and [account] are the notice's key: exactly one is set.
 * [account] names the account of a limit question, empty for any other notice. [time] is when the notice was raised, in
 * unix seconds; [read] is whether the owner has read it. [host] is the host the key's pane or session is on, empty for the
 * controller's own. [id] is the alert's id, empty for a notice that is not an alert of the client inbox.
 */
data class NoticeRow(
    val pane: String,
    val session: String,
    val alert: String,
    val state: String,
    val title: String,
    val body: String,
    val time: Long,
    val read: Boolean,
    val host: String = "",
    val account: String = "",
    val id: String = "",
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

/** What a call the server may refuse came to: it landed, or the server refused it with its reason. */
sealed interface CallResult {
    data object Landed : CallResult
    data class Refused(val message: String) : CallResult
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
data class VadaEvent(val seq: Long, val sessionId: String, val payload: WatchResponse.EventCase)

/** The server answered a call with the Connect [code]. [message] is its message, or the code name when it has none. */
class VadaCallException(val code: Code, message: String) : IOException(message)

/**
 * The request was written, but no answer came within the read timeout, or the connection dropped
 * while waiting. The server may still have acted on the request.
 */
class NoAnswerException(cause: IOException) : IOException("no answer to the request", cause)

/** A transport failure after the connection opened: the request may have reached the server. */
private class RequestSentException(val transport: IOException) : IOException(transport)

/**
 * The socket factory every [VadaClient] opens its connections with. The app keeps the default; the unit tests swap
 * in one that tells them whether a request or an answer is still on its way, so a wait can tell "still coming" from
 * "never coming".
 */
@VisibleForTesting
internal var socketFactory: SocketFactory = SocketFactory.getDefault()

/** The event listener every [VadaClient] call reports to. The app keeps none; the unit tests count calls with it. */
@VisibleForTesting
internal var eventListenerFactory: EventListener.Factory = EventListener.Factory { EventListener.NONE }

/**
 * Blocking client for the Vada phone API over Connect. Each call is one unary request. A write
 * call is never retried, so a dropped connection cannot send it twice.
 */
class VadaClient(
    baseUrl: String,
    internal val composeReadTimeoutMillis: Int = 25_000,
    private val pickerReadTimeoutMillis: Int = 90_000,
    private val streamReadTimeoutMillis: Int = 10_000,
    internal val standardReadTimeoutMillis: Int = TIMEOUT_MS,
    /** The device this client names on every call, in the X-Orrery-Device header, or null for none. */
    internal val device: ClientDevice? = null,
    cacheDir: File? = null,
    transport: OkHttpClient.Builder = OkHttpClient.Builder(),
) {
    private val root = baseUrl.removeSuffix("/")
    internal val controllerKey: String get() = root
    private val cache = cacheDir?.let { ReaderCache(it, root, device?.id.orEmpty()) }

    /** The client-message receipts of this client: sends, the wait for a final receipt, and the receipts later on. */
    val receipts: Receipts = Receipts(this)

    /** Each tier's read timeout, by tier, so the tests can check the defaults without waiting them out. */
    @VisibleForTesting
    internal val readTimeoutsMillis: Map<String, Int>
        get() = mapOf(
            "standard" to standardReadTimeoutMillis,
            "compose" to composeReadTimeoutMillis,
            "picker" to pickerReadTimeoutMillis,
            "stream" to streamReadTimeoutMillis,
        )

    private val http: OkHttpClient = transport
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
        val tabs = TabsClient(protocol)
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
    } catch (error: VadaCallException) {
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
     * The ids of the tracked sessions the owner has archived; a tmux pane is archived when its [Pane.vadaId] is in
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
        } catch (e: VadaCallException) {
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

    /** The conversation of the pane [paneId] on [host], the host every pane call names; null when it has none. */
    fun conversation(paneId: String, host: String): Conversation? {
        val request = ConversationRequest.newBuilder().setPane(paneId).setHost(host).setLimit(50).build()
        val response = notFoundAsNull { call(write = false) { standard.panes.conversation(request, CLIENT_HEADERS) } }
            ?: return null
        return Conversation(
            origin = response.origin,
            items = response.itemsList.map { it.toConversationItem() },
            waiting = response.waitingList.map { it.toWaitingItem() },
            context = if (response.hasContext()) response.context.toConversationContext() else null,
        )
    }

    /**
     * Opens the conversation stream of [paneId] on [host] after the seq [after] of [transcript], and hands each delta to
     * [onDelta] in order. Returns when the server ends the stream without error. A Connect error end throws
     * [VadaCallException]; a transport failure throws its IOException, and so does a stream with no message for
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
            defaultHost = response.defaultHost,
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

    internal fun syncTabs(request: TabsSyncRequest): TabsSyncResponse =
        call(write = true) { standard.tabs.sync(request, CLIENT_HEADERS) }

    /** The totals of each model and agent type [session] made, read on its own. A failed read throws, as [llmAccounts] does. */
    fun sessionUsage(session: String): List<UsageTotal> {
        val request = UsageSessionTotalsRequest.newBuilder().setSession(session).build()
        val response = call(write = false) { standard.usage.sessionTotals(request, CLIENT_HEADERS) }
        return response.totalsList.map { it.toUsageTotal() }
    }

    /**
     * The LLM accounts the server stores, their default account, then the route registry. A failed read throws, as
     * [panes] does.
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
     * inbox to land. A failed receipt throws the [VadaCallException] it names, and no answer throws [NoAnswerException].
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
     * [KeysResult.PromptChanged] when it failed as aborted, and the failed receipt's [VadaCallException] otherwise.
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
        } catch (e: VadaCallException) {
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

    internal fun sayMessage(sessionId: String, text: String, promptId: String, observedPromptId: String = ""): ClientMessageProto {
        val request = SayRequest.newBuilder().setId(sessionId).setText(text).setPromptId(promptId)
            .setObservedPromptId(observedPromptId).build()
        return ClientMessageProto.newBuilder().setSay(request).build()
    }

    /**
     * Starts a headless session in [dir] on [host], with [prompt] as its first message, under the client-chosen [id],
     * and waits up to [composeReadTimeoutMillis] for the answer. [host] is a Vada host name, empty for the
     * controller's own. Empty [harness] and [model] leave the choice to the server. Returns the id the server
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
     * the answer is delivered. Throws the failed receipt's [VadaCallException] when it failed, and [NoAnswerException]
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
     * [CallResult.Refused].
     */
    fun notNow(
        kind: String,
        id: String,
        host: String,
        requestId: String,
        questionHash: String,
        changed: Long,
    ): CallResult {
        val request = NotNowRequest.newBuilder()
            .setKind(kind)
            .setId(id)
            .setHost(host)
            .setRequestId(requestId)
            .setQuestionHash(questionHash)
            .setChanged(changed)
            .build()
        return refusableCall { call(write = true) { standard.control.notNow(request, CLIENT_HEADERS) } }
    }

    /**
     * Puts back the question [notNow] took off the owner's list, named the same way. A refused bring-back answers
     * [CallResult.Refused].
     */
    fun bringBack(
        kind: String,
        id: String,
        host: String,
        requestId: String,
        questionHash: String,
        changed: Long,
    ): CallResult {
        val request = BringBackRequest.newBuilder()
            .setKind(kind)
            .setId(id)
            .setHost(host)
            .setRequestId(requestId)
            .setQuestionHash(questionHash)
            .setChanged(changed)
            .build()
        return refusableCall { call(write = true) { standard.control.bringBack(request, CLIENT_HEADERS) } }
    }

    /**
     * Denies the open question named here and ends its turn, named as [notNow] names it, but with no changed time. A
     * refused decline answers [CallResult.Refused].
     */
    fun decline(kind: String, id: String, host: String, requestId: String, questionHash: String): CallResult {
        val request = DeclineRequest.newBuilder()
            .setKind(kind)
            .setId(id)
            .setHost(host)
            .setRequestId(requestId)
            .setQuestionHash(questionHash)
            .build()
        return refusableCall { call(write = true) { standard.control.decline(request, CLIENT_HEADERS) } }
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

    /**
     * Archives the list row of [kind] (session or headless) named [id], and no other row. A refused archive answers
     * [CallResult.Refused].
     */
    fun archive(kind: String, id: String): CallResult {
        val request = ArchiveRequest.newBuilder().setKind(kind).setId(id).build()
        return refusableCall { call(write = true) { standard.control.archive(request, CLIENT_HEADERS) } }
    }

    /**
     * Unarchives the list row of [kind] (session or headless) named [id], and no other row. A refused unarchive
     * answers [CallResult.Refused].
     */
    fun unarchive(kind: String, id: String): CallResult {
        val request = UnarchiveRequest.newBuilder().setKind(kind).setId(id).build()
        return refusableCall { call(write = true) { standard.control.unarchive(request, CLIENT_HEADERS) } }
    }

    /**
     * Sets the title of the tmux pane [pane] on [host] to [title], in the owner's words. A refused rename answers
     * [CallResult.Refused] with the server's reason; a write that gets no answer throws, as the other writes do.
     */
    fun renamePane(host: String, pane: String, title: String): CallResult {
        val request = PanesRenameRequest.newBuilder().setHost(host).setPane(pane).setTitle(title).build()
        return renameCall { call(write = true) { standard.panes.rename(request, CLIENT_HEADERS) } }
    }

    /**
     * Sets the title of the headless session [id] to [title], in the owner's words. A refused rename answers
     * [CallResult.Refused] with the server's reason; a write that gets no answer throws, as the other writes do.
     */
    fun renameSession(id: String, title: String): CallResult {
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
            vadaId = orreryId,
            putOff = putOff,
            unbound = unbound,
            claudeSession = claudeSession,
            unreachable = unreachable,
            conversationSummary = conversationSummary,
            repositoryId = repositoryId,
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
            vadaId = id,
            putOff = putOff,
            ended = ended,
            endedAt = endedAt,
            started = started,
            conversationSummary = listOf(goalSummary, conversationSummary).filter { it.isNotEmpty() }.joinToString(" · "),
            goalSummary = goalSummary,
            goalActions = goalActionsList,
            goalHistory = goalHistoryList,
            context = if (hasContextFigure()) contextFigure.toConversationContext() else null,
            harness = harness,
            startFailure = startFailure,
            serviceRole = serviceRole,
            repositoryId = repositoryId,
            roleStatus = roleStatus,
            placementReason = placementReason,
            schedulerHosts = schedulerHostsList.map { SchedulerHost(it.name, it.status) },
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
            sender = sender,
            added = added,
            removed = removed,
            client = client,
            parent = parent,
            message = message,
            seconds = seconds,
            blockedSeconds = blockedSeconds,
            command = command,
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
        )

    private fun ConversationStateProto.toConversationState(pane: Pane?, request: SessionRequest?): ConversationState =
        ConversationState(
            origin = origin,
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
    fun watchEvents(after: Long): Flow<VadaEvent> = watchMessages(after).map { it.toVadaEvent() }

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
        } catch (e: VadaCallException) {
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

    private fun WatchResponse.toVadaEvent(): VadaEvent =
        VadaEvent(seq = seq, sessionId = sessionId, payload = eventCase)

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
        if (error is VadaCallException && error.code == UNREGISTERED) registerAfterRefusal()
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
     * write whose request was sent is a [NoAnswerException]. A server answer is an [VadaCallException].
     */
    private fun failure(error: ConnectException, write: Boolean): IOException {
        val transport = error.exception
        return when {
            transport is RequestSentException -> if (write) NoAnswerException(transport.transport) else transport.transport
            transport is IOException -> transport
            else -> VadaCallException(error.code, error.message.orEmpty().ifEmpty { error.code.codeName })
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
     * The answer of a call the server may refuse: [CallResult.Refused] when the server answered failed_precondition, which carries the
     * reason the call was refused. Any other failure is thrown as [call] throws it.
     */
    private fun refusableCall(rpc: () -> Any): CallResult =
        try {
            rpc()
            CallResult.Landed
        } catch (e: VadaCallException) {
            if (e.code == Code.FAILED_PRECONDITION) CallResult.Refused(e.message.orEmpty()) else throw e
        }

    /**
     * The answer of a rename: [CallResult.Refused] with the server's reason when it answered with an error. Any
     * failure that is not a server answer is thrown as [call] throws it.
     */
    private inline fun renameCall(rpc: () -> Any): CallResult =
        try {
            rpc()
            CallResult.Landed
        } catch (e: VadaCallException) {
            CallResult.Refused(e.message.orEmpty())
        }

    /**
     * The answer of an account or route write: [LlmWrite.Done] with the answer, [LlmWrite.Refused] when the server
     * answered with one of [LLM_REFUSED], with its reason, and [LlmWrite.NoAnswer] when no answer came back or the
     * server answered with any other code. A failure that never reached the server is thrown as [call] throws it.
     */
    private inline fun <T> llmWrite(rpc: () -> T): LlmWrite<T> =
        try {
            LlmWrite.Done(rpc())
        } catch (e: VadaCallException) {
            if (e.code in LLM_REFUSED) LlmWrite.Refused(e.code, e.message.orEmpty()) else LlmWrite.NoAnswer
        } catch (e: NoAnswerException) {
            LlmWrite.NoAnswer
        }

    /** The answer, or null when the server answered not_found. */
    private inline fun <T> notFoundAsNull(read: () -> T): T? =
        try {
            read()
        } catch (e: VadaCallException) {
            if (e.code == Code.NOT_FOUND) null else throw e
        }

    /** The rows of a list call, or none when the server answered one of [ABSENT_LIST]: it has no such rows to list. */
    private inline fun <T> absentAsEmpty(read: () -> List<T>): List<T> =
        try {
            read()
        } catch (e: VadaCallException) {
            if (e.code in ABSENT_LIST) emptyList() else throw e
        }
}
