package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.LlmAccount
import io.github.joshsymonds.orrery.api.LlmRoutes
import io.github.joshsymonds.orrery.api.LlmSeat
import io.github.joshsymonds.orrery.api.SeatSpendRow
import io.github.joshsymonds.orrery.api.UsageReadingRow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class UsageModelTest {
    private val now = 1_800_000_000L
    private val hour = 3600L
    private val day = 86400L

    @Test
    fun aDroppedReadingAndOneWhoseResetHasPassedAreUndrawn() {
        val readings = listOf(
            reading("max-1", "5h", utilization = 0.3, dropped = true),
            reading("max-1", "7d", utilization = 0.4, reset = now),
            reading("max-1", "7d_oi", utilization = 0.5, reset = null),
        )
        val row = usageRows(listOf(account("max-1")), "", readings, now).single()
        assertNull(row.windows[0])
        assertNull(row.windows[1])
        assertEquals(50, row.windows[2]?.percent)
        assertFalse(row.none)
    }

    @Test
    fun aPercentIsTheRoundedUtilizationAndItsLevelIsWarnFromSixtyAndCritFromEighty() {
        val readings = listOf(
            reading("max-1", "5h", utilization = 0.594),
            reading("max-1", "7d", utilization = 0.604),
            reading("max-1", "7d_oi", utilization = 0.796),
        )
        val windows = usageRows(listOf(account("max-1")), "", readings, now).single().windows
        assertEquals(59, windows[0]?.percent)
        assertEquals(UsageLevel.OK, windows[0]?.level)
        assertEquals(60, windows[1]?.percent)
        assertEquals(UsageLevel.WARN, windows[1]?.level)
        assertEquals(80, windows[2]?.percent)
        assertEquals(UsageLevel.CRIT, windows[2]?.level)
    }

    @Test
    fun aLimitedAccountIsCritAndLiftsAtItsLatestRejectedReset() {
        val readings = listOf(
            reading("max-3", "5h", utilization = 1.0, reset = now + hour, status = "rejected"),
            reading("max-3", "7d", utilization = 0.96, reset = now + day, status = "rejected"),
            reading("max-3", "7d_oi", utilization = 0.3, reset = now + 3 * day, status = "allowed"),
        )
        val row = usageRows(listOf(account("max-3")), "", readings, now).single()
        assertTrue(row.limited)
        assertEquals(now + day, row.liftsAt)
        assertEquals(listOf(UsageLevel.CRIT, UsageLevel.CRIT, UsageLevel.CRIT), row.windows.map { it?.level })
        assertEquals(LastColumn.Lift(now + day), row.last)
    }

    @Test
    fun anOverageOnlyRejectionDoesNotLimitAnAccount() {
        val readings = listOf(
            reading("pro-1", "overage", utilization = null, reset = null, status = "rejected"),
            reading("pro-1", "5h", utilization = 0.5, reset = now + hour, status = "allowed"),
        )
        val row = usageRows(listOf(account("pro-1")), "", readings, now).single()
        assertFalse(row.limited)
        assertNull(row.liftsAt)
        assertEquals(UsageLevel.OK, row.windows[0]?.level)
    }

    @Test
    fun aRejectedWindowWhoseResetHasPassedDoesNotLimitTheAccount() {
        val readings = listOf(
            reading("max-2", "5h", utilization = 1.0, reset = now - 1, status = "rejected"),
            reading("max-2", "7d", utilization = 0.2, reset = now + day, status = "allowed"),
        )
        val row = usageRows(listOf(account("max-2")), "", readings, now).single()
        assertFalse(row.limited)
        assertNull(row.windows[0])
        assertEquals(LastColumn.Reset(now + day), row.last)
    }

    @Test
    fun aStaleRowShowsTheAgeOfItsOldestDrawnReadingAndAnHourOldIsNotStale() {
        val readings = listOf(
            reading("max-2", "5h", observed = now - 60),
            reading("max-2", "7d_oi", observed = now - 2 * hour),
            reading("pro-1", "5h", observed = now - hour),
        )
        val rows = usageRows(listOf(account("max-2"), account("pro-1")), "", readings, now)
        assertTrue(rows[0].stale)
        assertEquals(now - 2 * hour, rows[0].readAt)
        assertEquals(LastColumn.Age(2 * hour), rows[0].last)
        assertFalse(rows[1].stale)
        assertEquals(now - hour, rows[1].readAt)
    }

    @Test
    fun anAccountWithNoCurrentReadingDrawsNoWindowAndHasNoLastColumn() {
        val readings = listOf(reading("pro-1", "7d", dropped = true))
        val row = usageRows(listOf(account("pro-1")), "", readings, now).single()
        assertTrue(row.none)
        assertTrue(row.windows.all { it == null })
        assertNull(row.readAt)
        assertFalse(row.stale)
        assertNull(row.last)
    }

    @Test
    fun theDefaultAccountIsTheOneInUseAndTheOthersAreNot() {
        val rows = usageRows(
            listOf(account("max-1"), account("pro-1"), account("max-9")),
            defaultAccount = "max-1",
            readings = emptyList(),
            now = now,
        )
        assertTrue(rows[0].isDefault)
        assertFalse(rows[1].isDefault)
        assertFalse(rows[2].isDefault)
    }

    @Test
    fun noAccountIsInUseWhenTheDefaultIsTheCallersOwnLogin() {
        val rows = usageRows(
            listOf(account("max-1"), account("pro-1")),
            defaultAccount = "",
            readings = emptyList(),
            now = now,
        )
        assertTrue(rows.none { it.isDefault })
    }

    @Test
    fun spendTotalsCountForwardAndSubscriptionSeatsAtListPrice() {
        val registry = routes(
            seats = listOf(
                seat("api", authMode = "inject", billing = "metered"),
                seat("fwd", authMode = "forward", billing = ""),
                seat("sub", authMode = "inject", billing = "subscription"),
                seat("lab", authMode = "sigv4", billing = "metered"),
            ),
        )
        val spend = listOf(
            SeatSpendRow("api", billedNanoUsd = 4_000L, listNanoUsd = 9_000L, unknownCostRequests = 0L),
            SeatSpendRow("fwd", billedNanoUsd = 0L, listNanoUsd = 5_000L, unknownCostRequests = 0L),
            SeatSpendRow("sub", billedNanoUsd = 0L, listNanoUsd = 7_000L, unknownCostRequests = 0L),
            SeatSpendRow("lab", billedNanoUsd = 1_000L, listNanoUsd = 2_000L, unknownCostRequests = 1L),
            SeatSpendRow("gone", billedNanoUsd = 0L, listNanoUsd = 100L, unknownCostRequests = 0L),
        )
        val totals = spendTotals(spend, registry)
        assertEquals(5_000L, totals.billed)
        assertEquals(23_100L, totals.list)
        assertEquals(listOf("api", "lab"), totals.billedSeats.map { it.seat })
        assertEquals(12_000L, totals.subscriptionList)
    }

    private fun account(id: String): LlmAccount =
        LlmAccount(
            id = id,
            name = "$id name",
            provider = "anthropic",
            plan = "max",
            fingerprint = "fp-$id",
            created = 0L,
        )

    private fun seat(id: String, authMode: String, billing: String): LlmSeat =
        LlmSeat(
            id = id,
            authMode = authMode,
            upstream = "https://upstream.invalid",
            model = "",
            billing = billing,
            speed = "",
            awsProfile = "",
            awsRegion = "",
            modelMapEnvFile = "",
        )

    private fun routes(seats: List<LlmSeat>): LlmRoutes =
        LlmRoutes(defaultContext = "own", seats = seats, contexts = emptyList())

    private fun reading(
        account: String,
        claim: String,
        utilization: Double? = 0.5,
        reset: Long? = now + hour,
        status: String = "allowed",
        observed: Long = now - 60,
        dropped: Boolean = false,
    ): UsageReadingRow =
        UsageReadingRow(
            account = account,
            claim = claim,
            utilization = utilization,
            reset = reset,
            status = status,
            observed = observed,
            dropped = dropped,
        )
}
