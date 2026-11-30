package io.github.joshsymonds.orrery

import android.content.Context
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.RecordedRequest
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.gen.orrery.v1.Account
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsSetDefaultRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsSetDefaultResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RouteContext
import io.github.joshsymonds.orrery.gen.orrery.v1.RouteRegistry
import io.github.joshsymonds.orrery.gen.orrery.v1.RouteSeat
import io.github.joshsymonds.orrery.gen.orrery.v1.RoutesGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageReadingsResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSpendResponse
import io.github.joshsymonds.orrery.ui.PaneListScreen
import io.github.joshsymonds.orrery.ui.USAGE_BAND_TAG
import io.github.joshsymonds.orrery.ui.USAGE_CONFIRM_CANCEL_TAG
import io.github.joshsymonds.orrery.ui.USAGE_CONFIRM_DEFAULT_TAG
import io.github.joshsymonds.orrery.ui.USAGE_CONFIRM_REFUSAL_TAG
import io.github.joshsymonds.orrery.ui.USAGE_CONFIRM_TAG
import io.github.joshsymonds.orrery.ui.USAGE_SHEET_TAG
import io.github.joshsymonds.orrery.ui.usageCardTag
import io.github.joshsymonds.orrery.ui.usageUseTag
import java.util.concurrent.atomic.AtomicReference
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** The fake clock the inbox reads at, in unix seconds. */
private const val NOW = 1_700_000_000L

private const val PANES_PATH = "/orrery.v1.Panes/List"
private const val LIST_HEADLESS_PATH = "/orrery.v1.Sessions/ListHeadless"
private const val EPICS_LIST_PATH = "/orrery.v1.Epics/List"
private const val HOST_STATUS_PATH = "/orrery.v1.Host/Status"
private const val ACCOUNTS_LIST_PATH = "/orrery.v1.Accounts/List"
private const val ACCOUNTS_SET_DEFAULT_PATH = "/orrery.v1.Accounts/SetDefault"
private const val ROUTES_GET_PATH = "/orrery.v1.Routes/Get"
private const val USAGE_READINGS_PATH = "/orrery.v1.Usage/Readings"
private const val USAGE_SPEND_PATH = "/orrery.v1.Usage/Spend"
private const val HOST = "example-host"

/** The invented accounts' ids, as the server holds them. The tests name them max-1, pro-1, max-2 and max-3. */
private const val MAX_1 = "example-account-1"
private const val PRO_1 = "example-account-2"
private const val MAX_2 = "example-account-3"
private const val MAX_3 = "example-account-4"

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class UsageDroidUseTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private lateinit var context: Context
    private lateinit var server: FakeOrreryServer

    /** The default account as the fake server holds it: a SetDefault that lands changes it, and a List reports it. */
    private val defaultAccount = AtomicReference("")

    @Before
    fun pointSettingsAtFakeServer() {
        context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences("orrery-settings", Context.MODE_PRIVATE).edit().clear().commit()
        server = FakeOrreryServer()
        ServerSettings(context).saveServerUrl(server.baseUrl)
    }

    @After
    fun closeServer() {
        server.close()
    }

    private fun account(id: String, name: String, plan: String, fingerprint: String): Account = Account.newBuilder()
        .setId(id)
        .setName(name)
        .setProvider("example-provider")
        .setPlan(plan)
        .setFingerprint(fingerprint)
        .build()

    /** Four invented accounts, with the default account the fake holds now. */
    private fun accountsProto(): AccountsListResponse = AccountsListResponse.newBuilder()
        .addAccounts(account(MAX_1, "max-1", "Claude Max", "3f9a1c0d7e55"))
        .addAccounts(account(PRO_1, "pro-1", "Claude Pro", "e81f05aa9c10"))
        .addAccounts(account(MAX_2, "max-2", "Claude Max", "b0217e6d4f32"))
        .addAccounts(account(MAX_3, "max-3", "Claude Max", "7c3d0e9a1b64"))
        .setDefaultAccount(defaultAccount.get())
        .build()

    private fun seat(id: String, authMode: String): RouteSeat = RouteSeat.newBuilder()
        .setId(id)
        .setAuthMode(authMode)
        .build()

    private fun routeContext(id: String, defaultSeat: String): RouteContext = RouteContext.newBuilder()
        .setId(id)
        .setDefaultSeat(defaultSeat)
        .build()

    /** The route registry: four contexts, each with its default seat. */
    private fun registry(): RouteRegistry = RouteRegistry.newBuilder()
        .setDefaultContext("personal")
        .addSeats(seat("anthropic", "forward"))
        .addSeats(seat("relay", "inject"))
        .addSeats(seat("work-bedrock", "sigv4"))
        .addContexts(routeContext("personal", "anthropic"))
        .addContexts(routeContext("tiltyard", "relay"))
        .addContexts(routeContext("sandbox", "anthropic"))
        .addContexts(routeContext("work", "work-bedrock"))
        .build()

    /**
     * The inbox's reads: nothing running, the accounts and their routes, and the usage reads, which hold no readings.
     * A SetDefault lands on the account it names, except that [refused] is refused and every SetDefault is dropped
     * when [dropped].
     */
    private fun serveInbox(refused: String?, dropped: Boolean) {
        server.respond(PANES_PATH, PanesListResponse.getDefaultInstance())
        server.respond(LIST_HEADLESS_PATH, ListHeadlessResponse.getDefaultInstance())
        server.respond(EPICS_LIST_PATH, EpicsListResponse.getDefaultInstance())
        server.respond(HOST_STATUS_PATH, HostStatusResponse.newBuilder().setHost(HOST).build())
        server.route(ACCOUNTS_LIST_PATH) { Reply.Message(accountsProto(), 0L) }
        server.route(ROUTES_GET_PATH) {
            Reply.Message(RoutesGetResponse.newBuilder().setRegistry(registry()).build(), 0L)
        }
        server.route(ACCOUNTS_SET_DEFAULT_PATH) { request -> answerSetDefault(request, refused, dropped) }
        server.respond(USAGE_READINGS_PATH, UsageReadingsResponse.getDefaultInstance())
        server.respond(USAGE_SPEND_PATH, UsageSpendResponse.getDefaultInstance())
    }

    private fun answerSetDefault(request: RecordedRequest, refused: String?, dropped: Boolean): Reply {
        val account = AccountsSetDefaultRequest.parseFrom(request.body).account
        return when {
            dropped -> Reply.Drop
            account == refused -> Reply.Failure(Code.FAILED_PRECONDITION, "synthetic refusal", 0L)
            else -> {
                defaultAccount.set(account)
                Reply.Message(AccountsSetDefaultResponse.getDefaultInstance(), 0L)
            }
        }
    }

    /** The inbox on its own, with the fake clock at [NOW]: the screen's client is made once, outside the composition. */
    private fun setInbox() {
        val client = OrreryClient(server.baseUrl)
        composeRule.setContent {
            PaneListScreen(
                client = client,
                onOpenPane = {},
                onOpenPaneId = {},
                onStartedSession = {},
                onOpenSettings = {},
                onOpenAccounts = {},
                now = { NOW },
            )
        }
    }

    /** The inbox with [defaultOn] as the default account, and the band shown once its accounts have answered. */
    private fun arrangeInbox(defaultOn: String = MAX_1, refused: String? = null, dropped: Boolean = false) {
        defaultAccount.set(defaultOn)
        serveInbox(refused, dropped)
        setInbox()
        awaitNode(hasTestTag(USAGE_BAND_TAG))
    }

    /** Opens the accounts sheet from the band, and taps Use on [account]'s card, which opens the confirm sheet. */
    private fun useOn(account: String) {
        composeRule.onNodeWithTag(USAGE_BAND_TAG).performClick()
        awaitNode(hasTestTag(usageUseTag(account)))
        composeRule.onNodeWithTag(usageUseTag(account)).performClick()
        awaitNode(hasTestTag(USAGE_CONFIRM_TAG))
    }

    /** The accounts the SetDefault calls the fake server has taken, in order. */
    private fun setDefaultCalls(): List<String> = server.requests
        .filter { it.rawPath == ACCOUNTS_SET_DEFAULT_PATH }
        .map { request -> AccountsSetDefaultRequest.parseFrom(request.body).account }

    private fun awaitNode(matcher: SemanticsMatcher) {
        composeRule.awaitUntil("a node matching ${matcher.description}") {
            composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
    }

    private fun countOf(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun inCard(account: String, text: String): SemanticsMatcher =
        hasText(text) and hasAnyAncestor(hasTestTag(usageCardTag(account)))

    @Test
    fun `use on an account other than the default sends one SetDefault naming it`() {
        arrangeInbox(defaultOn = MAX_1)
        useOn("max-2")

        composeRule.onNodeWithTag(USAGE_CONFIRM_DEFAULT_TAG).performClick()

        composeRule.awaitUntil("the SetDefault is sent") { setDefaultCalls().isNotEmpty() }
        composeRule.awaitNone(hasTestTag(USAGE_CONFIRM_TAG))
        assertEquals(listOf(MAX_2), setDefaultCalls())
        assertEquals(MAX_2, defaultAccount.get())
    }

    @Test
    fun `the default account reads in use and offers no use`() {
        arrangeInbox(defaultOn = MAX_1)
        composeRule.onNodeWithTag(USAGE_BAND_TAG).performClick()
        awaitNode(hasTestTag(usageCardTag("max-2")))

        assertEquals(1, countOf(inCard("max-1", "in use")))
        assertEquals(1, countOf(hasText("in use")))
        assertEquals(0, countOf(hasTestTag(usageUseTag("max-1"))))
        assertEquals(1, countOf(hasTestTag(usageUseTag("pro-1"))))
        assertEquals(1, countOf(hasTestTag(usageUseTag("max-2"))))
        assertEquals(1, countOf(hasTestTag(usageUseTag("max-3"))))
    }

    @Test
    fun `with no default account every account offers use`() {
        arrangeInbox(defaultOn = "")
        composeRule.onNodeWithTag(USAGE_BAND_TAG).performClick()
        awaitNode(hasTestTag(usageCardTag("max-2")))

        assertEquals(0, countOf(hasText("in use")))
        for (name in listOf("max-1", "pro-1", "max-2", "max-3")) {
            assertEquals(1, countOf(hasTestTag(usageUseTag(name))))
        }
    }

    @Test
    fun `the confirm sheet asks before making the account the default and cancel sends nothing`() {
        arrangeInbox(defaultOn = MAX_1)
        useOn("max-2")

        assertEquals(1, countOf(hasText("Make max-2 the default?")))
        assertEquals(1, countOf(hasText("Directories without a pin send their requests from max-2.")))
        assertEquals(1, countOf(hasTestTag(USAGE_CONFIRM_CANCEL_TAG)))
        assertEquals(1, countOf(hasTestTag(USAGE_CONFIRM_DEFAULT_TAG)))
        assertEquals(1, countOf(hasText("Make default")))
        assertEquals(0, countOf(hasTestTag(USAGE_SHEET_TAG)))

        composeRule.onNodeWithTag(USAGE_CONFIRM_CANCEL_TAG).performClick()
        composeRule.awaitNone(hasTestTag(USAGE_CONFIRM_TAG))
        assertEquals(emptyList<String>(), setDefaultCalls())
        assertEquals(MAX_1, defaultAccount.get())
    }

    @Test
    fun `a refused SetDefault shows its reason on the confirm sheet and leaves the default`() {
        arrangeInbox(defaultOn = MAX_1, refused = MAX_2)
        useOn("max-2")

        composeRule.onNodeWithTag(USAGE_CONFIRM_DEFAULT_TAG).performClick()
        awaitNode(hasTestTag(USAGE_CONFIRM_REFUSAL_TAG))

        assertEquals(
            1,
            countOf(
                hasTestTag(USAGE_CONFIRM_REFUSAL_TAG) and hasText("The server refused it: synthetic refusal"),
            ),
        )
        assertEquals(1, countOf(hasTestTag(USAGE_CONFIRM_TAG)))
        assertEquals(listOf(MAX_2), setDefaultCalls())
        assertEquals(MAX_1, defaultAccount.get())
    }

    @Test
    fun `a SetDefault that gets no answer says so on the confirm sheet and leaves the default`() {
        arrangeInbox(defaultOn = MAX_1, dropped = true)
        useOn("max-2")

        composeRule.onNodeWithTag(USAGE_CONFIRM_DEFAULT_TAG).performClick()
        awaitNode(hasTestTag(USAGE_CONFIRM_REFUSAL_TAG))

        assertEquals(
            1,
            countOf(hasTestTag(USAGE_CONFIRM_REFUSAL_TAG) and hasText("The server did not answer.")),
        )
        assertEquals(MAX_1, defaultAccount.get())
    }
}
