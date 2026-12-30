package io.github.joshsymonds.vada.ui

import io.github.joshsymonds.vada.api.LlmAccount
import io.github.joshsymonds.vada.api.LlmAccounts
import io.github.joshsymonds.vada.api.LlmRoutes
import org.junit.Assert.*
import org.junit.Test

class UsageGridTest {
    private val quota = workspaceQuota()
    private val codex = quota.rows.last()
    private val account = LlmAccount("one", "Work", "openai", "", "", 0, 100, "active")
    private val stored = LlmAccounts(listOf(account), "", LlmRoutes("", emptyList(), emptyList()))

    private fun sample(key: String, percent: Int?, age: Long) = codex.copy(
        identity = codex.identity.copy(key = key), current = false,
        windows = listOf(codex.windows.last().copy(percent = percent, ageSeconds = age)),
    )

    @Test fun nativeCodexUsesLatestVerifiedPercentageAcrossHostsWithoutCombiningWindows() {
        val older = codex.copy(current = false, windows = listOf(
            codex.windows.first().copy(ageSeconds = 40), codex.windows.last().copy(percent = null, ageSeconds = 1),
        ))
        val latest = sample("new", 0, 5)
        val source = sample("unknown", 82, 1).copy(identity = QuotaIdentity("codex", QuotaKeyKind.Source, "host"))
        val rows = listOf(older, source, sample("missing", null, 2), latest)
        for (order in listOf(rows, rows.reversed())) {
            val group = quota.copy(rows = order).providerLimits().single()
            assertEquals(latest.limits(), group.limits)
            assertNull(group.passed)
        }
    }

    @Test fun currentThenDefaultTakePrecedenceOverRecency() {
        val current = sample("current", 11, 50).copy(current = true)
        val default = sample("default", 22, 30).copy(storedAccountId = account.id)
        val latest = sample("latest", 33, 10)
        val accounts = stored.copy(defaultAccount = account.id)
        fun selected(vararg rows: QuotaRow) = quota.copy(rows = rows.toList()).providerLimits(accounts).single().limits
        assertEquals(current.limits(), selected(latest, default, current))
        assertEquals(default.limits(), selected(latest, default))
    }

    @Test fun duplicateLinksKeepOneControlOnThePreferredReadingAndCountOnlyCheckedAccounts() {
        val older = sample("old", 91, 40).copy(storedAccountId = account.id)
        val latest = sample("new", 14, 5).copy(storedAccountId = account.id)
        val snapshot = quota.copy(rows = listOf(older, latest))
        val failed = account.copy(id = "two", accessStatus = "rejected")
        val unchecked = account.copy(id = "three", lastPingAt = null)
        val accounts = stored.copy(accounts = listOf(account, failed, unchecked))
        val members = usageMembers(snapshot, accounts, emptyList())
        assertEquals(latest, members.single { it.stored == account }.row)
        assertEquals(older, members.single { it.detailOnly }.row)
        assertEquals(3, members.count { it.stored != null })
        fun passed(vararg entries: LlmAccount) = snapshot.providerLimits(stored.copy(accounts = entries.toList())).single().passed
        assertEquals(1, passed(account, failed, unchecked))
        assertEquals(0, passed(failed, unchecked))
        assertNull(passed(unchecked))
    }
}
