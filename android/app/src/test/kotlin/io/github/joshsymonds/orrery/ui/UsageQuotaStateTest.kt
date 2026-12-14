package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.CompositionLocalProvider
import androidx.lifecycle.Lifecycle
import com.connectrpc.Code
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Quiescence
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.api.UsageReplayStep
import io.github.joshsymonds.orrery.api.usageReplay
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.AccountsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RoutesGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageAccountSnapshot
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageReadingsResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageSpendResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.concurrent.CountDownLatch

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class UsageQuotaStateTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val scenarios = usageReplay().associateBy { it.key }

    private fun FakeOrreryServer.reader(environment: UsageReadEnvironment): UsageReads {
        respond(ACCOUNTS, AccountsListResponse.getDefaultInstance())
        respond(ROUTES, RoutesGetResponse.getDefaultInstance())
        respond(SPEND, UsageSpendResponse.getDefaultInstance())
        return UsageReads(OrreryClient(baseUrl), environment)
    }

    private val UsageReads.state get() = quota.presentation.value

    @Test
    fun quotaCacheRejectsLateSnapshotsAndSupersededFailures() = runBlocking {
        val steps = scenarios.getValue("withdrawal").steps
        val legacy = scenarios.getValue("legacy").steps.single()
        val environment = UsageReadEnvironment(now = { steps.first().now })
        FakeOrreryServer().use { server ->
            val reads = server.reader(environment)
            suspend fun read(response: UsageReadingsResponse) {
                server.respond(READINGS, response)
                reads.read()
            }
            read(legacy.response!!)
            legacy.assertQuota(reads.state)
            assertTrue(reads.readings!!.first().dropped)
            assertEquals(0.0, reads.readings!!.first().utilization)

            for (step in steps) {
                read(step.response!!)
                step.assertQuota(reads.state)
                assertNull(reads.readings)
            }
            val empty = reads.state
            assertEquals(6uL, empty.revision)
            read(legacy.response)
            assertEquals(empty, reads.state)
            assertNull(reads.readings)

            val seed = steps.first().response!!
            fun revision(value: Long) = seed.toBuilder()
                .setAccountSnapshot(seed.accountSnapshot.toBuilder().setRevision(value)).build()
            server.fail(READINGS, Code.UNAVAILABLE)
            reads.read()
            read(revision(6))
            assertEquals(empty.copy(mode = QuotaMode.Unavailable, readFailed = true), reads.state)
            assertTrue(reads.failed)

            // Hold one real RPC while a second read finishes, then deliver the first result last.
            suspend fun overlap(late: Reply, newer: suspend () -> Unit) = coroutineScope {
                val arrived = CompletableDeferred<Unit>()
                val release = CountDownLatch(1)
                server.route(READINGS) {
                    arrived.complete(Unit)
                    release.await()
                    late
                }
                val pending = launch { reads.read() }
                try {
                    arrived.await()
                    newer()
                } finally {
                    release.countDown()
                }
                pending.join()
            }
            overlap(Reply.Failure(Code.UNAVAILABLE, "late", 0)) { read(revision(7)) }
            assertEquals(7uL, reads.state.revision)
            assertFalse(reads.failed)
            overlap(Reply.Message(revision(Long.MIN_VALUE), 0)) { read(revision(Long.MAX_VALUE)) }
            assertEquals(1uL shl 63, reads.state.revision)
            read(revision(Long.MAX_VALUE))
            assertEquals(1uL shl 63, reads.state.revision)

            FakeOrreryServer().use { other ->
                val switched = other.reader(environment)
                other.respond(READINGS, revision(0))
                switched.read()
                assertEquals(QuotaPresentation(), switched.state)
                overlap(Reply.Message(revision(-1), 0)) {
                    other.respond(READINGS, seed)
                    switched.read()
                }
                steps.first().assertQuota(switched.state)
                assertEquals(1uL, switched.state.revision)
                val returned = server.reader(environment)
                server.respond(READINGS, steps.first { it.name == "complete-empty" }.response!!)
                returned.read()
                assertEquals(ULong.MAX_VALUE, returned.state.revision)
                steps.first().assertQuota(returned.state)
            }
        }
    }

    @Test
    fun quotaClockExpiresOfflineAndRecoversOnResume() {
        val steps = scenarios.getValue("refresh").steps.associateBy { it.name }
        val owner = HandLifecycleOwner()
        owner.lifecycle.currentState = Lifecycle.State.STARTED
        var clock = steps.getValue("initial").now
        val environment = UsageReadEnvironment(lifecycle = owner.lifecycle, now = { clock })
        FakeOrreryServer().use { server ->
            server.respond(ACCOUNTS, AccountsListResponse.getDefaultInstance())
            server.respond(ROUTES, RoutesGetResponse.getDefaultInstance())
            server.respond(SPEND, UsageSpendResponse.getDefaultInstance())
            server.respond(READINGS, steps.getValue("initial").response!!)
            val client = OrreryClient(server.baseUrl)
            lateinit var reads: UsageReads
            composeRule.mainClock.autoAdvance = false
            composeRule.setContent {
                CompositionLocalProvider(LocalUsageReadEnvironment provides environment) {
                    reads = rememberUsageReads(client)
                }
            }
            fun settle() = Quiescence.awaitUntil("the usage read finishes", step = { composeRule.waitForIdle() }) {
                Quiescence.inFlight() == null
            }
            fun advance(millis: Long) = composeRule.mainClock.advanceTimeBy(millis, ignoreFrameDuration = true)
            fun tick(name: String) {
                val step = steps.getValue(name)
                clock = step.now
                advance(1_001)
                step.assertQuota(reads.state)
            }
            composeRule.awaitUntil("first snapshot") { reads.state.revision == 1uL }
            settle()
            steps.getValue("initial").assertQuota(reads.state)
            val partial = steps.getValue("omits-fable")
            clock = partial.now
            server.respond(READINGS, partial.response!!)
            advance(60_001)
            composeRule.awaitUntil("partial snapshot") { reads.state.revision == 2uL }
            settle()
            partial.assertQuota(reads.state)
            assertFalse(reads.failed)

            server.fail(READINGS, Code.UNAVAILABLE)
            clock = steps.getValue("offline").now - 1
            advance(60_001)
            composeRule.awaitUntil("read unavailable") { reads.state.readFailed }
            settle()
            fun fable() = reads.state.rows.flatMap { it.windows }.single { it.key.claim == "7d_oi" }
            assertEquals(QuotaFreshness.Fresh, fable().freshness)
            tick("offline") // exactly stale_at
            server.respond(READINGS, steps.getValue("late").response!!)
            clock = steps.getValue("late").now
            advance(60_001)
            composeRule.awaitUntil("late response") { server.requests.count { it.rawPath == READINGS } == 4 }
            settle()
            steps.getValue("late").assertQuota(reads.state)
            val before = server.requests.size
            tick("before-reset")
            tick("at-reset")
            tick("after-reset")
            composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
            val foreground = steps.getValue("foreground")
            clock = foreground.now
            advance(180_000)
            assertEquals(before, server.requests.size)
            assertEquals(121L, fable().ageSeconds)

            // The clock must catch up before even the accounts call answers, and keep advancing under it.
            val release = CountDownLatch(1)
            val recovery = steps.getValue("recovery")
            server.respond(READINGS, recovery.response!!)
            server.route(ACCOUNTS) {
                release.await()
                Reply.Message(AccountsListResponse.getDefaultInstance(), 0)
            }
            try {
                composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.STARTED }
                composeRule.awaitUntil("foreground fetch held") { server.requests.size > before }
                foreground.assertQuota(reads.state)
                // A second start cannot wait for cancellation of the first blocking fetch.
                composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
                clock += 5
                composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.STARTED }
                composeRule.waitForIdle()
                assertEquals(135L, fable().ageSeconds)
                clock = recovery.now
                advance(1_001)
                assertEquals(140L, fable().ageSeconds)
                assertEquals(before + 1, server.requests.size)
            } finally {
                release.countDown()
            }
            composeRule.awaitUntil("newer snapshot clears read failure") { reads.state.revision == 3uL }
            settle()
            recovery.assertQuota(reads.state)
            assertFalse(reads.failed)
            val oldValue = reads.state.rows.flatMap { it.windows }.single { it.key.claim == "5h" }
            assertEquals(100L, oldValue.ageSeconds)
            clock += 90
            advance(1_001)
            val expired = reads.state.rows.flatMap { it.windows }.single { it.key.claim == "5h" }
            assertEquals(oldValue.copy(
                reset = QuotaReset.Expired, freshness = QuotaFreshness.Expired, ageSeconds = 190,
                percent = null, status = null, limited = null,
            ), expired)
            composeRule.runOnIdle { owner.lifecycle.currentState = Lifecycle.State.CREATED }
        }
    }

    @Test
    fun quotaProjectionKeepsVerifiedActionsSeparate() = runBlocking {
        for (key in listOf("native", "presence", "mixed")) {
            val scenario = scenarios.getValue(key)
            var clock = scenario.steps.first().now
            var actions = scenario.storedActions
            val environment = UsageReadEnvironment(now = { clock }, capabilities = { actions })
            FakeOrreryServer().use { server ->
                val reads = server.reader(environment)
                for (step in scenario.steps) {
                    clock = step.now
                    if (step.response == null) server.fail(READINGS, Code.UNAVAILABLE) else server.respond(READINGS, step.response)
                    reads.read()
                    step.assertQuota(reads.state)
                    assertNull(reads.readings)
                }
                if (key != "mixed") return@use
                val seed = scenario.steps.last().response!!.accountSnapshot
                val work = seed.rowsList.single { it.storedAccountId == "s2" }
                val unresolved = seed.rowsList.single { it.identity.hasSourceKey() }
                val source = unresolved.sourcesList.single().toBuilder().setKey("k1")
                val collision = unresolved.toBuilder()
                    .setIdentity(unresolved.identity.toBuilder().setSourceKey("k1"))
                    .setSources(0, source).setLabel("Work").setStoredAccountId("s2").setCurrent(true).setIsDefault(true)
                val primary = work.windowsList.single { it.claim == "primary" }
                val nextPeriod = UsageAccountSnapshot.Window.newBuilder().setClaim("primary").setPeriodKey("next")
                    .setDurationSeconds(5400).setStatus("rejected").setObservedAt(clock)
                val changed = work.toBuilder().clearStoredAccountId().clearCurrent().clearIsDefault().setLabel("Renamed")
                    .clearSources().addSources(source).clearWindows().addWindows(nextPeriod)
                val removal = UsageAccountSnapshot.Removal.newBuilder().setIdentity(work.identity).setClaim("primary")
                    .setPeriodKey(primary.periodKey)
                suspend fun read(snapshot: UsageAccountSnapshot.Builder) {
                    server.respond(READINGS, UsageReadingsResponse.newBuilder().setAccountSnapshot(snapshot).build())
                    reads.read()
                }
                read(UsageAccountSnapshot.newBuilder().setRevision(3).addRows(changed).addRows(collision).addRemovals(removal))
                val rows = reads.state.rows.associateBy { it.identity }
                assertEquals(5, rows.size)
                val unknown = rows.getValue(QuotaIdentity("codex", QuotaKeyKind.Source, "k1"))
                assertEquals("Account unknown", unknown.label)
                assertEquals(18, unknown.windows.single().percent)
                val renamed = rows.getValue(QuotaIdentity("codex", QuotaKeyKind.Account, "k1"))
                assertEquals("Renamed", renamed.label)
                assertEquals(listOf(QuotaSource("k1", "native", "A", null)), renamed.sources)
                for (row in listOf(unknown, renamed)) {
                    assertNull(row.storedAccountId)
                    assertNull(row.current)
                    assertNull(row.isDefault)
                    assertTrue(row.actions.isEmpty())
                }
                assertEquals(12, renamed.windows.single { it.key.claim == "secondary" }.percent)
                assertEquals(
                    QuotaWindow(QuotaClaim("primary", "next"), "Primary 90m", 5400, null, 0, QuotaReset.Unknown,
                        QuotaFreshness.Unknown, "rejected", null),
                    renamed.windows.single { it.key.claim == "primary" },
                )
                actions = mapOf("k1" to listOf("use"))
                reads.updateQuota()
                assertTrue(reads.state.rows.all { it.actions.isEmpty() })
                read(UsageAccountSnapshot.newBuilder().setRevision(4).addRows(work).addRemovals(removal.clearPeriodKey()))
                val restored = reads.state.rows.single { it.identity == renamed.identity }
                assertEquals("s2", restored.storedAccountId)
                assertTrue(restored.actions.isEmpty())
                assertEquals("secondary", restored.windows.single().key.claim)
                read(UsageAccountSnapshot.newBuilder().setRevision(5).setComplete(true).addRows(changed))
                assertEquals("primary", reads.state.rows.single().windows.single().key.claim)
            }
        }
    }

    private companion object {
        const val ACCOUNTS = "/orrery.v1.Accounts/List"
        const val ROUTES = "/orrery.v1.Routes/Get"
        const val READINGS = "/orrery.v1.Usage/Readings"
        const val SPEND = "/orrery.v1.Usage/Spend"
    }
}

/** Shared semantic oracle, separate from the wire input and independent of row and window order. */
internal fun UsageReplayStep.assertQuota(actual: QuotaPresentation) {
    assertEquals(name, expected.getString("mode"), actual.mode.name)
    assertEquals(name, actual.mode == QuotaMode.Unavailable, actual.readFailed)
    val rows = expected.getJSONObject("rows")
    assertEquals(name, rows.length(), actual.rows.size)
    val keyed = actual.rows.associateBy { with(it.identity) { "$provider/${kind.name.lowercase()}/$key" } }
    assertEquals(name, rows.keys().asSequence().toSet(), keyed.keys)
    for ((id, row) in keyed) {
        val here = "$name: $id"
        val want = rows.getJSONObject(id)
        assertEquals(here, want.getString("label"), row.label)
        assertEquals(here, want.strings("sources").sorted(), row.sources.map { "${it.key}:${it.kind}:${it.host ?: it.seat}" }.sorted())
        assertEquals(here, want.strings("actions"), row.actions)
        assertEquals(here, want.optional("current"), row.current)
        assertEquals(here, want.optional("isDefault"), row.isDefault)
        assertEquals(here, want.optBoolean("unavailable"), row.unavailable)
        val windows = want.getJSONObject("windows")
        assertEquals(here, windows.length(), row.windows.size)
        assertEquals(here, windows.keys().asSequence().toSet(), row.windows.map { it.key.claim }.toSet())
        for (window in row.windows) {
            val claim = "$here ${window.key.claim}"
            val w = windows.getJSONObject(window.key.claim)
            assertEquals(claim, w.getString("label"), window.label)
            assertEquals(claim, w.optional("period"), window.key.period)
            assertEquals(claim, w.optional("percent"), window.percent)
            assertEquals(claim, (w.optional("age") as Number?)?.toLong(), window.ageSeconds)
            val reset = when (val value = w.get("reset")) {
                "Reset unknown" -> QuotaReset.Unknown
                "Expired" -> QuotaReset.Expired
                else -> QuotaReset.Remaining((value as Number).toLong())
            }
            assertEquals(claim, reset, window.reset)
            val freshness = if (window.freshness == QuotaFreshness.NoReadingYet) "No reading yet" else window.freshness.name
            assertEquals(claim, w.getString("freshness"), freshness)
            assertEquals(claim, w.optional("status"), window.status)
            assertEquals(claim, w.optional("limited"), window.limited)
        }
    }
}

private fun JSONObject.optional(key: String): Any? = if (isNull(key)) null else get(key)
private fun JSONObject.strings(key: String): List<String> = getJSONArray(key).let { array ->
    List(array.length()) { array.getString(it) }
}
