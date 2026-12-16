package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Column
import androidx.compose.material3.Text
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.getBoundsInRoot
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasProgressBarRangeInfo
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.api.LlmAccount
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w320dp-h640dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class UsageQuotaViewsTest {
    @get:Rule
    val rule = mainThreadAndroidComposeRule<ComponentActivity>()

    private fun reading(claim: String, label: String, percent: Int?, age: Long, reset: Long) = QuotaWindow(
        QuotaClaim(claim, "period"), label, null, percent, age, QuotaReset.Remaining(reset),
        QuotaFreshness.Fresh, null, null,
    )

    private val max = QuotaRow(
        QuotaIdentity("claude", QuotaKeyKind.Account, "k1"), "Max", emptyList(), "stored", emptyList(),
        true, false, false, listOf(
            reading("5h", "5h", 42, 10, 90),
            reading("7d", "7d", 30, 15, 300),
            reading("7d_oi", "Fable 7d_oi", 21, 20, 100),
        ),
    )
    private val work = QuotaRow(
        QuotaIdentity("codex", QuotaKeyKind.Account, "k1"), "Work",
        listOf(QuotaSource("native", "native", "A", null)), null, emptyList(), false, true, false,
        listOf(
            reading("primary", "Primary 7d", 36, 3, 50).copy(durationSeconds = 604800),
            reading("secondary", "Secondary 5h", 12, 5, 30).copy(durationSeconds = 18000),
        ),
    )
    private val unknown = work.copy(
        identity = QuotaIdentity("codex", QuotaKeyKind.Source, "k1"), label = "Account unknown",
        sources = listOf(QuotaSource("k1", "native", "A", null)), current = null, isDefault = null,
        windows = listOf(reading("primary", "Primary", 18, 8, 30).copy(reset = QuotaReset.Unknown)),
    )

    private fun inside(tag: String, matcher: SemanticsMatcher) =
        rule.onNode(hasAnyAncestor(hasTestTag(tag)) and matcher, useUnmergedTree = true)

    private fun visible(tag: String, text: String) =
        inside(tag, hasText(text)).performScrollTo().assertIsDisplayed()

    @Test
    fun unreportedColumnsFollowTheIdentifiedGroup() {
        val weekly = max.copy(windows = max.windows.drop(1))
        val primary = work.copy(windows = work.windows.take(1))
        val rows = mutableStateOf(listOf(weekly, primary, unknown.copy(windows = work.windows)))
        rule.setContent {
            SnapshotQuotaViews.Band(QuotaPresentation(QuotaMode.Complete, rows = rows.value), null, {})
        }
        for (head in listOf("5h", "Secondary")) rule.onAllNodesWithText(head, useUnmergedTree = true).assertCountEquals(0)
        for (head in listOf("7d", "Fable", "Primary")) rule.onNodeWithText(head, useUnmergedTree = true).assertIsDisplayed()
        rows.value = listOf(max, work)
        for (head in listOf("5h", "Secondary")) rule.onNodeWithText(head, useUnmergedTree = true).assertIsDisplayed()
    }

    @Test
    fun quotaCardsStackAndKeepEachWindowReadable() {
        val other = work.copy(identity = work.identity.copy(key = "k2"), isDefault = null)
        val rows = listOf(max, work, other, unknown)
        val quota = QuotaPresentation(QuotaMode.Complete, rows = rows)
        val sheet = mutableStateOf(false)
        rule.setContent {
            if (sheet.value) {
                SnapshotQuotaViews.Sheet(quota, emptyMap(), {}, {}, {})
            } else {
                Column {
                    SnapshotQuotaViews.Band(quota, SpendTotals(0, 0, emptyList(), 0), { sheet.value = true })
                    Text("Projects")
                }
            }
        }
        rule.onNodeWithText("Projects").assertIsDisplayed()
        for (surface in listOf("band", "sheet")) {
            fun rowTag(row: QuotaRow) = quotaRowTag(surface, row.identity)
            fun bounds(tag: String) = rule.onNodeWithTag(tag, true).getBoundsInRoot()
            assertTrue(bounds(rowTag(max)).bottom <= bounds(rowTag(work)).top)
            rule.onAllNodesWithText("Account unknown", substring = true, useUnmergedTree = true).assertCountEquals(0)
            if (!sheet.value) {
                visible(rowTag(max), "Max")
                visible(rowTag(max), "Current")
                visible(rowTag(work), "Work · k1")
                visible(rowTag(other), "Work · k2")
                visible(rowTag(work), "Default")
                val cells = max.windows.map { bounds(quotaWindowTag(surface, max.identity, it.key.claim)) }
                assertTrue(cells.zipWithNext().all { (a, b) -> a.right <= b.left && a.top == b.top })
                visible(quotaWindowTag(surface, work.identity, "primary"), "7d 36%")
                visible(quotaWindowTag(surface, work.identity, "secondary"), "5h 12%")
                rule.onNodeWithText("Billed 7d $0.00 list $0.00", useUnmergedTree = true)
                    .performScrollTo().assertIsDisplayed()
                rule.onNodeWithTag(USAGE_BAND_TAG).performClick()
                continue
            }
            rule.onNodeWithTag("usage-sources").performScrollTo().performClick()
            visible(rowTag(max), "Claude Max")
            visible(rowTag(max), "Current")
            visible(rowTag(work), "Codex Work · host A · k1")
            visible(rowTag(work), "Default")
            visible(rowTag(other), "Codex Work · host A · k2")
            visible(rowTag(unknown), "Codex Account unknown · host A")
            for (row in rows) {
                for (window in row.windows) {
                    val tag = quotaWindowTag(surface, row.identity, window.key.claim)
                    val label = visible(tag, if (window.key.claim == "7d_oi") "Fable" else window.label).getBoundsInRoot()
                    val value = visible(tag, "${window.percent}%").getBoundsInRoot()
                    assertTrue(label.left >= 0.dp && label.right <= value.left && value.right <= 320.dp)
                    val info = ProgressBarRangeInfo(requireNotNull(window.percent) / 100f, 0f..1f)
                    val meter = inside(tag, hasProgressBarRangeInfo(info)).performScrollTo().assertIsDisplayed()
                    with(meter.getBoundsInRoot()) { assertTrue(right - left > 150.dp) }
                }
            }
            visible(quotaWindowTag(surface, work.identity, "primary"), "3s ago · Fresh · Resets in 50s")
            visible(quotaWindowTag(surface, work.identity, "secondary"), "5s ago · Fresh · Resets in 30s")
            visible(quotaWindowTag(surface, unknown.identity, "primary"), "8s ago · Fresh · Reset unknown")

        }
    }

    @Test
    fun quotaViewsSeparateExpiredUnavailableAndNeverRead() {
        val quota = mutableStateOf(QuotaPresentation(QuotaMode.Unavailable, readFailed = true))
        val sheet = mutableStateOf(false)
        rule.setContent {
            if (sheet.value) SnapshotQuotaViews.Sheet(quota.value, emptyMap(), {}, {}, {})
            else SnapshotQuotaViews.Band(quota.value, null, {})
        }
        val row = max.copy(unavailable = true, windows = listOf(
            reading("5h", "5h", 0, 5, 45).copy(limited = false),
            reading("7d", "7d", null, 0, 0).copy(
                ageSeconds = null, freshness = QuotaFreshness.NoReadingYet, reset = QuotaReset.Unknown,
            ),
            reading("7d_oi", "Fable 7d_oi", null, 120, 0).copy(
                freshness = QuotaFreshness.Expired, reset = QuotaReset.Expired,
            ),
            reading("status", "Overage", null, 40, 10).copy(
                freshness = QuotaFreshness.Stale, status = "rejected", limited = true,
            ),
        ))
        for (surface in listOf("band", "sheet")) {
            rule.onNodeWithText("Unavailable", useUnmergedTree = true).assertIsDisplayed()
            rule.onAllNodesWithText("Account unknown", substring = true, useUnmergedTree = true).assertCountEquals(0)
            quota.value = QuotaPresentation(QuotaMode.Incomplete, readFailed = true, rows = listOf(row))
            rule.onAllNodesWithText("Unavailable", useUnmergedTree = true).assertCountEquals(2)
            visible(quotaRowTag(surface, row.identity), "Unavailable")
            fun tag(claim: String) = quotaWindowTag(surface, row.identity, claim)
            visible(tag("5h"), "0%")
            if (sheet.value) {
                visible(tag("5h"), "5s ago · Fresh · Resets in 45s")
                visible(tag("7d"), "No reading yet · Reset unknown")
                visible(tag("7d_oi"), "2m ago · Expired")
                visible(tag("status"), "40s ago · Stale · Resets in 10s · rejected · Limited")
            } else {
                visible(tag("7d"), "—")
                visible(tag("7d_oi"), "Expired")
            }
            rule.onAllNodes(SemanticsMatcher.keyIsDefined(SemanticsProperties.ProgressBarRangeInfo), true)
                .assertCountEquals(1)
            quota.value = QuotaPresentation(QuotaMode.Unavailable, readFailed = true)
            sheet.value = true
        }
    }

    @Test
    fun quotaSheetOffersOnlyEligibleStoredControls() {
        val target = LlmAccount("stored", "Stored name", "claude", "", "", 0)
        val eligible = mapOf(target.id to target, "k1" to target.copy(id = "k1", name = "Work"))
        val calls = mutableListOf<LlmAccount>()
        var closed = 0
        var accounts = 0
        val rows = listOf(
            max, work, unknown.copy(storedAccountId = "stored", actions = listOf("use")),
            max.copy(identity = max.identity.copy(key = "other"), storedAccountId = "missing"),
        )
        rule.setContent {
            SnapshotQuotaViews.Sheet(
                QuotaPresentation(QuotaMode.Complete, rows = rows), eligible,
                { closed++ }, { accounts++ }, calls::add,
            )
        }
        rule.onAllNodesWithText("Use").assertCountEquals(1)
        inside(quotaRowTag("sheet", max.identity), hasTestTag("${quotaRowTag("sheet", max.identity)}/use"))
            .performScrollTo().performClick()
        assertEquals(listOf(target), calls)
        rule.onNodeWithText("Accounts and routes").performScrollTo().performClick()
        assertEquals(1, accounts)
        rule.onNodeWithText("Close").performScrollTo().performClick()
        rule.runOnIdle { rule.activity.onBackPressedDispatcher.onBackPressed() }
        assertEquals(2, closed)
    }
}
