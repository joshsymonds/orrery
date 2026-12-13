package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import io.github.joshsymonds.orrery.api.LlmAccount

/** Snapshot surfaces only. The inbox retains ownership of navigation and the existing Use confirmation. */
internal interface UsageQuotaViews {
    @Composable
    fun Band(
        quota: QuotaPresentation,
        spend: SpendTotals?,
        onOpen: () -> Unit,
        modifier: Modifier = Modifier,
    )

    /** Resolve a verified link against eligible stored accounts before offering Use; never pass a quota key. */
    @Composable
    fun Sheet(
        quota: QuotaPresentation,
        eligibleUse: Map<String, LlmAccount>,
        onClose: () -> Unit,
        onOpenAccounts: () -> Unit,
        onUse: (LlmAccount) -> Unit,
    )
}
