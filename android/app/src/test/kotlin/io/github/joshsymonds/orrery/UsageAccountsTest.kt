package io.github.joshsymonds.orrery

import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsNode
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.assertHasClickAction
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.getBoundsInRoot
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.UsageReplayEvent
import io.github.joshsymonds.orrery.api.UsageReplayScenario
import io.github.joshsymonds.orrery.api.UsageReplayStep
import io.github.joshsymonds.orrery.api.usageReplay
import io.github.joshsymonds.orrery.gen.orrery.v1.Account
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsSetDefaultRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsSetDefaultResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RoutesGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSeatSpend
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSessionTotal
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSessionTotalsRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSessionTotalsResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSpendResponse
import io.github.joshsymonds.orrery.ui.HandLifecycleOwner
import io.github.joshsymonds.orrery.ui.LocalUsageReadEnvironment
import io.github.joshsymonds.orrery.ui.PaneListScreen
import io.github.joshsymonds.orrery.ui.QuotaFreshness
import io.github.joshsymonds.orrery.ui.QuotaKeyKind
import io.github.joshsymonds.orrery.ui.QuotaMode
import io.github.joshsymonds.orrery.ui.QuotaPresentation
import io.github.joshsymonds.orrery.ui.QuotaReset
import io.github.joshsymonds.orrery.ui.QuotaWindow
import io.github.joshsymonds.orrery.ui.SessionUsage
import io.github.joshsymonds.orrery.ui.SheetIfOpen
import io.github.joshsymonds.orrery.ui.USAGE_BAND_TAG
import io.github.joshsymonds.orrery.ui.USAGE_CONFIRM_CANCEL_TAG
import io.github.joshsymonds.orrery.ui.USAGE_CONFIRM_DEFAULT_TAG
import io.github.joshsymonds.orrery.ui.USAGE_CONFIRM_TAG
import io.github.joshsymonds.orrery.ui.USAGE_SHEET_ACCOUNTS_TAG
import io.github.joshsymonds.orrery.ui.USAGE_SHEET_TAG
import io.github.joshsymonds.orrery.ui.UsageReadEnvironment
import io.github.joshsymonds.orrery.ui.assertQuota
import io.github.joshsymonds.orrery.ui.quotaRowTag
import io.github.joshsymonds.orrery.ui.quotaWindowTag
import io.github.joshsymonds.orrery.ui.rememberSessionUsage
import io.github.joshsymonds.orrery.ui.storedCapabilities
import io.github.joshsymonds.orrery.ui.usageCardTag
import io.github.joshsymonds.orrery.ui.usageRowTag
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.util.concurrent.CountDownLatch

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w320dp-h640dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class UsageAccountsTest {
    @get:Rule val rule = mainThreadComposeRule()

    private val scenarios = usageReplay().associateBy { it.key }
    private val phones = mutableListOf<Phone>()
    private val active = mutableStateOf<Phone?>(null)

    private class Phone(val scenario: UsageReplayScenario, val controls: Boolean) {
        val server = FakeOrreryServer()
        val client = OrreryClient(server.baseUrl)
        var now = scenario.steps.first().now
        val owner = HandLifecycleOwner()
        val environment = if (controls) {
            UsageReadEnvironment(now = { now }, lifecycle = owner.lifecycle)
        } else {
            UsageReadEnvironment(now = { now }, lifecycle = owner.lifecycle, capabilities = { accounts ->
                accounts.storedCapabilities { id -> scenario.storedActions[id].orEmpty() }
            })
        }
        val state get() = environment.quotaFor(client.controllerKey).presentation.value
        val reads get() = server.requests.count { it.rawPath == READINGS }
        val writes get() = server.requests.filter { it.rawPath == SET_DEFAULT }
            .map { AccountsSetDefaultRequest.parseFrom(it.body).account }
        var opened = 0
        lateinit var session: SessionUsage

        fun stored(default: String, vararg entries: Pair<String, String>) {
            val list = AccountsListResponse.newBuilder().setDefaultAccount(default)
            for ((id, name) in entries) list.addAccounts(Account.newBuilder().setId(id).setName(name))
            server.respond(ACCOUNTS, list.build())
        }
    }

    @Before
    fun inbox() {
        rule.setContent {
            active.value?.let { phone ->
                key(phone) {
                    CompositionLocalProvider(LocalUsageReadEnvironment provides phone.environment) {
                        PaneListScreen(phone.client, {}, {}, {}, onOpenAccounts = { phone.opened++ })
                        if (phone.controls) {
                            phone.session = rememberSessionUsage(phone.client, "session-a", "idle")
                            phone.session.SheetIfOpen()
                        }
                    }
                }
            }
        }
    }

    @After
    fun close() {
        active.value = null
        rule.waitForIdle()
        phones.forEach { it.server.close() }
    }

    private fun phone(key: String, controls: Boolean = false): Phone {
        val phone = Phone(scenarios.getValue(key), controls)
        phones += phone
        with(phone.server) {
            respond("/orrery.v1.Panes/List", PanesListResponse.getDefaultInstance())
            respond("/orrery.v1.Sessions/ListHeadless", ListHeadlessResponse.getDefaultInstance())
            respond("/orrery.v1.Epics/List", EpicsListResponse.getDefaultInstance())
            respond("/orrery.v1.Host/Status", HostStatusResponse.getDefaultInstance())
            respond("/orrery.v1.Routes/Get", RoutesGetResponse.getDefaultInstance())
            respond(SPEND, if (key == "native") UsageSpendResponse.getDefaultInstance() else UsageSpendResponse.newBuilder()
                .addSeats(UsageSeatSpend.newBuilder().setSeat("S").setBilledCostNanoUsd(2_000_000_000L)
                    .setListCostNanoUsd(8_000_000_000L)).build())
            when (key) {
                "legacy" -> phone.stored("old", "old" to "Original")
                "refresh" -> fail(ACCOUNTS, Code.UNAVAILABLE)
                else -> phone.stored("", *phone.scenario.storedActions.keys.map { it to "Stored $it" }.toTypedArray())
            }
        }
        return phone
    }

    private fun Phone.awaitRead(count: Int) {
        rule.awaitUntilAfterIdle("usage read $count") { reads >= count }
        // IO can queue the next call on the main scheduler just as it becomes idle.
        rule.awaitUntil("inbox RPCs finish") {
            if (Quiescence.inFlight() != null) return@awaitUntil false
            rule.waitForIdle()
            Quiescence.inFlight() == null
        }
        rule.waitForIdle()
        assertEquals(count, reads)
    }

    private fun Phone.start() {
        owner.lifecycle.currentState = Lifecycle.State.STARTED
        active.value = this
        awaitRead(1)
    }

    private fun Phone.poll() {
        val before = reads
        rule.mainClock.advanceTimeBy(60_001)
        awaitRead(before + 1)
    }

    private fun node(tag: String) = rule.onNodeWithTag(tag, useUnmergedTree = true)
    private fun open() = node(USAGE_BAND_TAG).assertHasClickAction().performClick()

    private fun replay(key: String): Phone {
        val phone = phone(key)
        val release = CountDownLatch(1)
        var held = false
        try {
            with(phone) {
                for ((index, step) in scenario.steps.withIndex()) {
                    val before = reads
                    if (step.event == UsageReplayEvent.RESUME) {
                        rule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
                    }
                    now = step.now
                    when (step.event) {
                        UsageReplayEvent.ADVANCE -> {
                            val requests = server.requests.size
                            rule.mainClock.advanceTimeBy(1_001)
                            rule.waitForIdle()
                            assertTrue(server.requests.drop(requests).none { it.rawPath in setOf(ACCOUNTS, READINGS, SPEND) })
                        }
                        UsageReplayEvent.RESUME -> {
                            val requests = server.requests.size
                            server.route(ACCOUNTS) {
                                release.await()
                                Reply.Failure(Code.UNAVAILABLE, "no gateway", 0)
                            }
                            held = true
                            rule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.STARTED }
                            rule.awaitUntil("foreground accounts call held") {
                                server.requests.drop(requests).any { it.rawPath == ACCOUNTS }
                            }
                            assertEquals(before, reads)
                        }
                        UsageReplayEvent.FAILURE, UsageReplayEvent.RESPONSE -> {
                            if (step.response == null) server.fail(READINGS, Code.UNAVAILABLE)
                            else server.respond(READINGS, step.response)
                            when {
                                held -> {
                                    release.countDown()
                                    held = false
                                    awaitRead(before + 1)
                                }
                                index == 0 -> start()
                                else -> poll()
                            }
                        }
                    }
                    step.assertQuota(state)
                    if (index == 0) open()
                    if (key == "legacy") assertLegacy() else assertSurfaces(step, state)
                    assertTrue(writes.isEmpty())
                }
            }
        } finally {
            release.countDown()
        }
        return phone
    }

    private fun SemanticsNode.tree(): List<SemanticsNode> = listOf(this) + children.flatMap { it.tree() }
    private val SemanticsNode.tag get() = config.getOrNull(SemanticsProperties.TestTag)
    private val SemanticsNode.texts get() = tree().flatMap { node ->
        node.config.getOrNull(SemanticsProperties.Text).orEmpty().map { it.text }
    }

    private fun assertLegacy() {
        for (tag in listOf(usageRowTag("Original"), usageCardTag("Original"))) {
            val words = node(tag).fetchSemanticsNode().texts
            assertEquals(3, words.count { it == "—" }) // Field 1's dropped zero is not a live window.
            assertFalse(words.any { it.endsWith("%") || it.contains("rejected") })
        }
        node(USAGE_SHEET_TAG).assertExists()
        rule.onNodeWithText("Claude accounts", true).assertExists()
    }

    // Compare the unmerged tree with the independently checked presentation, including off-screen
    // cards. Count all rows, window labels, percentages, meters and click targets, not just matches.
    private fun assertSurfaces(step: UsageReplayStep, quota: QuotaPresentation) {
        for ((surface, tag) in listOf("band" to USAGE_BAND_TAG, "sheet" to USAGE_SHEET_TAG)) {
            val collapsed = node(tag).fetchSemanticsNode()
            assertFalse(collapsed.tree().any { it.tag?.contains("/Source/") == true })
            val sources = quota.rows.filter { it.identity.kind == QuotaKeyKind.Source }
            if (surface == "band") {
                val accounts = quota.rows - sources.toSet()
                val rowTags = accounts.map { quotaRowTag(surface, it.identity) }
                assertEquals(step.name, rowTags.sorted(), collapsed.tree().mapNotNull { it.tag }
                    .filter { it.startsWith("quota-band/") && "/window/" !in it }.sorted())
                for (account in accounts) {
                    val card = collapsed.tree().single { it.tag == quotaRowTag(surface, account.identity) }
                    assertTrue(card.texts.any { it.startsWith(account.label) })
                    for (w in account.windows.filterNot { it.key.claim == "overage" }) {
                        val cell = card.tree().single { it.tag == quotaWindowTag(surface, account.identity, w.key.claim) }
                        assertEquals(listOfNotNull(w.percent?.div(100f)), cell.tree().mapNotNull {
                            it.config.getOrNull(SemanticsProperties.ProgressBarRangeInfo)?.current
                        })
                        if (w.freshness == QuotaFreshness.Expired) assertTrue("Expired" in cell.texts)
                    }
                }
                assertTrue((if (step.name == "before-traffic") "Billed 7d $0.00 list $0.00" else SPEND_LINE) in collapsed.texts)
                if (accounts.isEmpty() && sources.isNotEmpty()) assertTrue("Unattributed readings (${sources.size})" in collapsed.texts)
                continue
            }
            if (surface == "sheet" && sources.isNotEmpty()) node("usage-sources").performClick()
            val root = node(tag).fetchSemanticsNode()
            val all = root.tree()
            val here = "${step.name} $surface"
            val expectedTags = mutableListOf<String>()
            val words = mutableListOf<String>()
            if (quota.readFailed) words += "Unavailable"
            if (quota.mode == QuotaMode.Complete && quota.rows.isEmpty()) words += "No quota accounts"
            for (row in quota.rows) {
                val rowTag = quotaRowTag(surface, row.identity)
                expectedTags += rowTag
                val card = all.single { it.tag == rowTag }
                assertFalse("$here $rowTag", card.tree().any { SemanticsActions.OnClick in it.config })
                val title = buildList {
                    add("${row.identity.provider.replaceFirstChar { it.uppercase() }} ${row.label}")
                    row.sources.forEach { add(if (it.host != null) "host ${it.host}" else "seat ${it.seat}") }
                }.joinToString(" · ")
                val markers = listOfNotNull("Current".takeIf { row.current == true }, "Default".takeIf { row.isDefault == true })
                val cardWords = mutableListOf(title)
                if (markers.isNotEmpty()) cardWords += markers.joinToString(" · ")
                if (row.unavailable) cardWords += "Unavailable"
                for (window in row.windows) {
                    val windowTag = quotaWindowTag(surface, row.identity, window.key.claim)
                    expectedTags += windowTag
                    val view = card.tree().single { it.tag == windowTag }
                    val windowWords = listOfNotNull(if (window.key.claim == "7d_oi") "Fable" else window.label, window.percent?.let { "$it%" }, window.note())
                    assertEquals("$here $windowTag", windowWords, view.texts)
                    cardWords += windowWords
                    val meters = view.tree().mapNotNull { it.config.getOrNull(SemanticsProperties.ProgressBarRangeInfo)?.current }
                    assertEquals("$here $windowTag", listOfNotNull(window.percent?.div(100f)), meters)
                    val marks = view.tree().flatMap { it.config.getOrNull(SemanticsProperties.ContentDescription).orEmpty() }
                    assertEquals("$here $windowTag", window.limited == true, "limited" in marks)
                }
                assertEquals("$here $rowTag", cardWords.sorted(), card.texts.sorted())
                words += cardWords
            }
            assertEquals(here, expectedTags.sorted(), all.mapNotNull { it.tag }.filter { it.startsWith("quota-$surface/") }.sorted())
            words += listOf("Account usage", "Close", "Accounts and routes")
            if (sources.isNotEmpty()) {
                words += "Hide unattributed readings"
                node("usage-sources").performClick()
            }
            assertEquals(here, words.sorted(), root.texts.sorted())
        }
    }

    private fun QuotaWindow.note(): String = buildList {
        fun time(seconds: Long) = if (seconds < 60) "${seconds}s" else "${seconds / 60}m"
        ageSeconds?.let { add("${time(it)} ago") }
        add(when (freshness) {
            QuotaFreshness.NoReadingYet -> "No reading yet"
            QuotaFreshness.Unknown -> "Freshness unknown"
            else -> freshness.name
        })
        when (val remaining = reset) {
            QuotaReset.Unknown -> add("Reset unknown")
            QuotaReset.Expired -> Unit
            is QuotaReset.Remaining -> add("Resets in ${time(remaining.seconds)}")
        }
        status?.let { add(it) }
        if (limited == true) add("Limited")
    }.joinToString(" · ")

    @Test
    fun quotaReplayLegacyAndNativeOnly() {
        with(replay("legacy")) {
            server.fail(READINGS, Code.UNAVAILABLE)
            poll()
            val surfaces = listOf(USAGE_BAND_TAG, USAGE_SHEET_TAG)
            for (tag in surfaces) {
                assertTrue("legacy failure $tag", "Unavailable" in node(tag).fetchSemanticsNode().texts)
            }
            // A legacy success with a live meter, then a failure, an authoritative withdrawal
            // and the same live legacy response arriving too late to undo it.
            val old = scenario.steps.single().response!!
            val live = old.toBuilder().setReadings(0, old.getReadings(0).toBuilder()
                .setDropped(false).setUtilization(0.37)).build()
            server.respond(READINGS, live)
            poll()
            server.fail(READINGS, Code.UNAVAILABLE)
            poll()
            for (tag in surfaces) {
                val words = node(tag).fetchSemanticsNode().texts
                assertEquals(tag, 1, words.count { it == "37%" })
                assertEquals(tag, 1, words.count { it.contains("Unavailable") })
            }
            val empty = scenarios.getValue("withdrawal").steps.single { it.name == "complete-empty" }
            for (response in listOf(empty.response!!, live)) {
                server.respond(READINGS, response)
                poll()
                for (tag in surfaces) {
                    val words = node(tag).fetchSemanticsNode().texts
                    assertTrue(tag, "No quota accounts" in words)
                    assertFalse(tag, "37%" in words)
                }
                node(usageCardTag("Original")).assertDoesNotExist()
            }
        }
        replay("native")
    }

    @Test
    fun quotaReplayMixedAndDefaultSwitch() {
        replay("mixed")
    }

    @Test
    fun quotaReplayPresenceAndFirstFailure() {
        replay("presence")
    }

    @Test
    fun quotaReplayPartialFailureOfflineResumeAndRecovery() {
        replay("refresh")
    }

    @Test
    fun quotaReplayWithdrawalsAndLateEmptyFence() {
        with(replay("withdrawal")) {
            server.respond(READINGS, scenarios.getValue("legacy").steps.single().response!!)
            poll()
            val empty = scenario.steps.last()
            empty.assertQuota(state)
            assertSurfaces(empty, state)
        }
    }

    @Test
    fun quotaReplayNarrowPhoneAndStoredActions() {
        with(phone("mixed", controls = true)) {
            val linked = "s2" to "Stored destination"
            val first = "s1" to "Stored first"
            val unrelated = "n3" to "Work"
            stored("s1", first, linked, unrelated)
            server.respond(READINGS, scenario.steps.first().response!!)
            server.respond(SESSION, UsageSessionTotalsResponse.newBuilder().addTotals(UsageSessionTotal.newBuilder()
                .setModel("model").setRequests(17).setListCostNanoUsd(3_770_000_000L)).build())
            start()
            assertEquals(listOf("use"), state.rows.single { it.storedAccountId == "s2" }.actions)
            assertTrue(state.rows.filter { it.storedAccountId != "s2" }.all { it.actions.isEmpty() })
            val band = node(USAGE_BAND_TAG).getBoundsInRoot()
            assertTrue(band.top > 0.dp && band.bottom < 320.dp)
            for (surface in listOf("band", "sheet")) {
                if (surface == "sheet") {
                    open()
                    node("usage-sources").performScrollTo().performClick()
                }
                for (row in state.rows) {
                    if (surface == "band" && row.identity.kind == QuotaKeyKind.Source) continue
                    for (window in row.windows) {
                        val tag = quotaWindowTag(surface, row.identity, window.key.claim)
                        fun visible(text: String) = rule.onNode(hasText(text) and hasAnyAncestor(hasTestTag(tag)), true)
                            .performScrollTo().assertIsDisplayed().getBoundsInRoot()
                        if (surface == "band") {
                            val duration = window.label.substringAfter(" ", "").takeIf { row.identity.provider == "codex" && it.isNotEmpty() }
                            val value = visible(listOfNotNull(duration, "${window.percent}%").joinToString(" "))
                            assertTrue(tag, value.left >= 0.dp && value.right <= 320.dp)
                            continue
                        }
                        val label = visible(if (window.key.claim == "7d_oi") "Fable" else window.label)
                        val percent = visible("${window.percent}%")
                        assertTrue(tag, label.left >= 0.dp && label.right <= percent.left && percent.right <= 320.dp)
                        val note = visible(window.note())
                        assertTrue(tag, note.left >= 0.dp && note.right <= 320.dp && note.bottom > note.top)
                    }
                }
            }
            val work = "quota-sheet/codex/Account/k1/use"
            val other = "quota-sheet/claude/Account/k1/use"
            fun buttons() = node(USAGE_SHEET_TAG).fetchSemanticsNode().tree()
                .filter { SemanticsActions.OnClick in it.config }.mapNotNull { it.tag }.filter { it.endsWith("/use") }.sorted()
            fun use(tag: String) = node(tag).performScrollTo().assertIsDisplayed().assertHasClickAction().performClick()
            assertEquals(listOf(work, "stored/n3/use"), buttons())
            assertFalse(node("quota-sheet/codex/Source/n3").fetchSemanticsNode().tree().any { SemanticsActions.OnClick in it.config })
            use(work)
            rule.onNodeWithText("Make Stored destination the default?").assertIsDisplayed()
            assertTrue(writes.isEmpty())
            stored("s1", first, unrelated)
            poll()
            node(USAGE_CONFIRM_TAG).assertDoesNotExist()
            stored("s1", first, linked, unrelated)
            poll()
            node(USAGE_CONFIRM_TAG).assertDoesNotExist()
            open()
            use(work)
            server.fail(SET_DEFAULT, Code.FAILED_PRECONDITION, "not accepted")
            val beforeRefusal = reads
            node(USAGE_CONFIRM_DEFAULT_TAG).performClick()
            awaitRead(beforeRefusal + 1)
            rule.onNodeWithText("The server refused it: not accepted").assertIsDisplayed()
            assertEquals(listOf("s2"), writes)
            val before = reads
            server.respond(SET_DEFAULT, AccountsSetDefaultResponse.getDefaultInstance())
            stored("s2", first, linked, unrelated)
            server.respond(READINGS, scenario.steps.last().response!!)
            node(USAGE_CONFIRM_DEFAULT_TAG).performClick()
            awaitRead(before + 1)
            assertEquals(listOf("s2", "s2"), writes)
            node(USAGE_CONFIRM_TAG).assertDoesNotExist()
            open()
            assertEquals(listOf(other, "stored/n3/use"), buttons())
            use(other)
            // Even if List fails, a verified switch invalidates the confirmation opened before it.
            val original = scenario.steps.first().response!!
            server.fail(ACCOUNTS, Code.UNAVAILABLE)
            server.respond(READINGS, original.toBuilder()
                .setAccountSnapshot(original.accountSnapshot.toBuilder().setRevision(3)).build())
            poll()
            node(USAGE_CONFIRM_TAG).assertDoesNotExist()
            stored("s1", first, linked, unrelated)
            poll()
            open()
            use(work)
            // The stored account survives withdrawal, but a pending linked confirmation does not.
            val empty = scenarios.getValue("withdrawal").steps.single { it.name == "complete-empty" }.response!!
            server.respond(READINGS, empty)
            poll()
            node(USAGE_CONFIRM_TAG).assertDoesNotExist()
            open()
            assertEquals(listOf("stored/n3/use", "stored/s2/use"), buttons())
            assertEquals(listOf("No quota accounts", SPEND_LINE), node(USAGE_BAND_TAG).fetchSemanticsNode().texts)
            use("stored/s2/use")
            rule.onNodeWithText("Make Stored destination the default?").assertIsDisplayed()
            node(USAGE_CONFIRM_CANCEL_TAG).performClick()
            open()
            use(USAGE_SHEET_ACCOUNTS_TAG)
            assertEquals(1, opened)
            node(USAGE_SHEET_TAG).assertDoesNotExist()
            assertEquals(listOf("s2", "s2"), writes)
            assertEquals("session-a", UsageSessionTotalsRequest.parseFrom(server.requests.single { it.rawPath == SESSION }.body).session)
            assertEquals(3_770_000_000L, session.readout)
            session.open = true
            node("usage-list").assertTextEquals("$3.77")
            node("usage-requests").assertTextEquals("at list price · 17 requests")
        }
    }

    private companion object {
        const val ACCOUNTS = "/orrery.v1.Accounts/List"
        const val SET_DEFAULT = "/orrery.v1.Accounts/SetDefault"
        const val READINGS = "/orrery.v1.Usage/Readings"
        const val SPEND = "/orrery.v1.Usage/Spend"
        const val SESSION = "/orrery.v1.Usage/SessionTotals"
        const val SPEND_LINE = "Billed 7d $2.00 list $8.00"
    }
}
