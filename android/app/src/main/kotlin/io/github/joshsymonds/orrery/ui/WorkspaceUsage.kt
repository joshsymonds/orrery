package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import io.github.joshsymonds.orrery.api.LlmAccount
import io.github.joshsymonds.orrery.api.LlmRoutes
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens as T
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
                if (!collapsed && (showQuota || legacy != null)) {
                    LimitStrip(if (showQuota) quota else null, legacy.orEmpty(), at) { usageOpen = true }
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
            if (showQuota) {
                SnapshotQuotaViews.Sheet(quota, eligible, close, openAccounts, confirm, accounts, spend.takeIf { compact })
            } else if (legacy != null) {
                UsageSheet(legacy, at, close, openAccounts, { confirm(it.account) }, unavailable = quota.readFailed, spend = spend.takeIf { compact })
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
private val QuotaRow.geminiPool: Boolean
    get() = identity.provider == "antigravity" && sources.any { it.seat == "Gemini Models" }

internal fun QuotaPresentation.providerLimits(): List<ProviderLimits> =
    rows.filter { it.identity.showInUsageBand }.groupBy { it.identity.provider }.map { (provider, group) ->
        val account = group.firstOrNull { it.current == true }
            ?: group.firstOrNull { it.isDefault == true }
            ?: group.firstOrNull { it.geminiPool }
            ?: group.first()
        val windows = account.windows.sortedBy { it.durationSeconds ?: Long.MAX_VALUE }.map { w ->
            val name = when (w.key.claim) {
                "7d_oi" -> "Fable"
                "primary", "secondary" -> w.label.substringAfter(' ')
                else -> w.label
            }
            Limit(name, w.percent, (w.reset as? QuotaReset.Remaining)?.seconds, w.limited == true)
        }
        ProviderLimits(provider, windows, readFailed || account.unavailable ||
            account.windows.any { it.freshness == QuotaFreshness.Stale }, group.size - 1,
            if (account.geminiPool) "Gemini" else null)
    }

private fun legacyLimits(legacy: List<UsageRow>, now: Long): List<ProviderLimits> {
    val account = legacy.firstOrNull { it.isDefault } ?: legacy.firstOrNull() ?: return emptyList()
    val windows = account.windows.filterNotNull().map {
        Limit(if (it.claim == "7d_oi") "Fable" else it.claim, it.percent, it.resetAt?.minus(now), account.limited)
    }
    return listOf(ProviderLimits("claude", windows, account.stale, legacy.size - 1))
}

internal fun countdown(seconds: Long): String = when {
    seconds >= 86400 -> "${seconds / 86400}d ${seconds / 3600 % 24}h"
    seconds >= 3600 -> "${seconds / 3600}h ${seconds / 60 % 60}m"
    else -> untilWords(seconds)
}

@Composable
internal fun LimitStrip(quota: QuotaPresentation?, legacy: List<UsageRow>, now: Long, open: () -> Unit) {
    val groups = quota?.providerLimits() ?: legacyLimits(legacy, now)
    Column(
        Modifier.fillMaxWidth().background(T.Surface.well).testTag(USAGE_BAND_TAG)
            .clickable(onClickLabel = "Account usage", onClick = open)
            .heightIn(min = T.Size.controlTouch).padding(horizontal = T.Space.twelve, vertical = T.Space.four),
        verticalArrangement = Arrangement.Center,
    ) {
        if (groups.isEmpty()) Text(if (quota?.readFailed == true) "Usage unavailable" else "Account usage",
            style = T.Type.small, color = T.Ink.two)
        BoxWithConstraints(Modifier.fillMaxWidth()) {
            if (maxWidth >= T.Layout.breakpointPhone && groups.size == 2) {
                Row(horizontalArrangement = Arrangement.spacedBy(T.Space.twentyFour)) {
                    for (group in groups) Box(Modifier.weight(1f)) { LimitRow(group) }
                }
            } else Column { for (group in groups) LimitRow(group) }
        }
    }
}

@Composable
private fun LimitRow(group: ProviderLimits) {
    val title = group.title ?: group.provider.replaceFirstChar { it.titlecase() }
    val name = title + if (group.extra > 0) " +${group.extra}" else ""
    Row(
        Modifier.fillMaxWidth().padding(vertical = T.Space.two),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(T.Space.eight),
    ) {
        Text(name, style = T.Type.small, fontWeight = FontWeight.Bold, color = T.Ink.one, maxLines = 1)
        // Measure after reserving the provider and clock. Drop the bar before losing any
        // digits, and allow whole readings to wrap at large accessibility sizes.
        BoxWithConstraints(Modifier.weight(1f)) {
            val room = maxWidth.value / LocalDensity.current.fontScale / group.limits.size.coerceAtLeast(1)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(T.Space.eight)) {
                if (group.stale) Text("Stale", style = T.Type.small, color = T.Role.attention)
                for (limit in group.limits) LimitGauge(limit, bars = room >= 110 && !group.stale)
            }
        }
        group.next?.let { seconds ->
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.four)) {
                GlyphIcon(Glyph.CLOCK, T.Ink.two, Modifier.size(T.Space.sixteen))
                Text(countdown(seconds), style = T.Type.small, color = T.Ink.one,
                    modifier = Modifier.semantics { contentDescription = "Next reset in ${countdown(seconds)}" })
            }
        }
    }
}

@Composable
private fun LimitGauge(limit: Limit, bars: Boolean) {
    val level = if (limit.limited) UsageLevel.CRIT else limit.percent?.let(::levelOf)
    val color = levelColorOf(level) ?: when (limit.name) {
        "5h" -> T.Series.one
        "7d" -> T.Series.two
        else -> T.Series.three
    }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.four)) {
        Text(limit.name, style = T.Type.small, color = color)
        if (bars && limit.percent != null) {
            Box(Modifier.width(T.Space.thirtyTwo).height(T.Size.meterBarHeight).clip(RoundedCornerShape(T.Radius.round)).background(T.Surface.pressed)) {
                Box(Modifier.fillMaxHeight().fillMaxWidth(limit.percent / 100f).background(color))
            }
        }
        Text(if (limit.limited) "Limited" else limit.percent?.let { "$it%" } ?: "—",
            style = T.Type.small, color = if (limit.limited) color else T.Ink.one, fontWeight = FontWeight.Bold)
    }
}
