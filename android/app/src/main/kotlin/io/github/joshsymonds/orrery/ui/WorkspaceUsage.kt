package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import io.github.joshsymonds.orrery.api.LlmAccount
import io.github.joshsymonds.orrery.api.LlmRoutes
import io.github.joshsymonds.orrery.api.OrreryClient
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** One reader and confirmation flow across Inbox and conversation switches. */
@Composable
internal fun UsagePanel(
    client: OrreryClient,
    onOpenAccounts: () -> Unit,
    now: () -> Long = LocalUsageReadEnvironment.current.now,
    compact: Boolean = false,
    collapsed: Boolean = false,
    content: @Composable (@Composable () -> Unit) -> Unit,
) {
    val scope = rememberCoroutineScope()
    val usage = rememberUsageReads(client, now)
    var usageOpen by remember(client) { mutableStateOf(false) }
    var selectedProvider by remember(client) { mutableStateOf("claude") }
    val quota by usage.quota.presentation
    val accounts = usage.accounts
    val eligible = usage.eligibleUse
    // A confirmation belongs to this controller, stored selection and verified links, not a display name.
    val links = quota.storedLinks()
    val defaults = quota.rows.filter { it.isDefault == true }.map { it.identity }.toSet()
    var useTarget by remember(client, accounts?.defaultAccount, eligible, links, defaults) { mutableStateOf<LlmAccount?>(null) }
    var useRefusal by remember(client, accounts?.defaultAccount, eligible, links, defaults) { mutableStateOf<String?>(null) }
    // Once a snapshot has arrived, even a complete empty inventory supersedes field 1.
    val at = now()
    val legacy = accounts?.takeIf { quota.revision == null && it.accounts.isNotEmpty() }
        ?.let { usageRows(it.accounts, it.defaultAccount, usage.readings.orEmpty(), at) }
    val showQuota = quota.revision != null || (quota.readFailed && legacy == null)
    val spend = usage.spend?.let { spendTotals(it, accounts?.routes ?: LlmRoutes("", emptyList(), emptyList())) }

    Box(Modifier.fillMaxSize()) {
        content {
            if (compact) {
                if (!collapsed) {
                    LimitStrip(if (showQuota) quota else null, legacy.orEmpty(), at, accounts) {
                        selectedProvider = it
                        usageOpen = true
                    }
                }
            } else if (showQuota) {
                SnapshotQuotaViews.Band(quota, spend, onOpen = { usageOpen = true })
            } else if (legacy != null) {
                UsageBand(legacy, spend, at, onOpen = { usageOpen = true }, unavailable = quota.readFailed)
            }
        }
        if (usageOpen) {
            val close = { usageOpen = false }
            val openAccounts = {
                close()
                onOpenAccounts()
            }
            val confirm: (LlmAccount) -> Unit = { account ->
                close()
                useRefusal = null
                useTarget = eligible[account.id]
            }
            if (compact) {
                key(client) {
                    WorkspaceAccounts(client, usage, if (showQuota) quota else null, legacy.orEmpty(), spend, at,
                        selectedProvider, { selectedProvider = it }, close, openAccounts)
                }
            } else if (showQuota) {
                SnapshotQuotaViews.Sheet(quota, eligible, close, openAccounts, confirm, accounts)
            } else if (legacy != null) {
                UsageSheet(legacy, at, close, openAccounts, { confirm(it.account) }, unavailable = quota.readFailed)
            } else {
                LaunchedEffect(Unit) { close() }
            }
        }
        val target = useTarget
        if (target != null) {
            UsageConfirmSheet(
                target = target,
                refusal = useRefusal,
                onCancel = {
                    useTarget = null
                    useRefusal = null
                },
                onMakeDefault = {
                    scope.launch {
                        val refusal = withContext(Dispatchers.IO) { useAccount(client, target.id) }
                        if (refusal == null) {
                            useTarget = null
                            useRefusal = null
                        } else {
                            useRefusal = refusal
                        }
                        usage.read()
                    }
                },
            )
        }
    }
}

internal data class Limit(val name: String, val percent: Int?, val seconds: Long?, val limited: Boolean)
internal data class ProviderLimits(
    val provider: String,
    val limits: List<Limit>,
    val stale: Boolean,
    val extra: Int,
    val title: String? = null,
) {
    val next get() = limits.mapNotNull { it.seconds }.filter { it > 0 }.minOrNull()
}

// Antigravity reports separate pools in no guaranteed order. Never combine their percentages.
internal val QuotaRow.geminiPool: Boolean
    get() = identity.provider == "antigravity" && sources.any { it.seat == "Gemini Models" }

internal fun countdown(seconds: Long): String = when {
    seconds >= 86400 -> "${seconds / 86400}d ${seconds / 3600 % 24}h"
    seconds >= 3600 -> "${seconds / 3600}h ${seconds / 60 % 60}m"
    else -> untilWords(seconds)
}
