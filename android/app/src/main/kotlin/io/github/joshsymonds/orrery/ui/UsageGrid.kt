package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.api.LlmAccount
import io.github.joshsymonds.orrery.api.LlmAccounts
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens as T
import io.github.joshsymonds.orrery.ui.theme.UsageColors

internal data class UsageMember(
    val provider: String,
    val row: QuotaRow?,
    val stored: LlmAccount?,
    val legacy: UsageRow?,
) {
    val label get() = stored?.name ?: row?.label.orEmpty()
    fun limits(now: Long) = row?.limits() ?: legacy?.windows.orEmpty().filterNotNull().map {
        Limit(if (it.claim == "7d_oi") "Fable" else it.claim, it.percent, it.resetAt?.minus(now), legacy?.limited == true)
    }
}

private fun LlmAccount.providerKey() = when (provider) {
    "anthropic", "" -> "claude"
    "openai" -> "codex"
    else -> provider
}

// Only an explicit stored link can attach controls. A missing sample never hides a stored account.
internal fun usageMembers(quota: QuotaPresentation?, stored: LlmAccounts?, legacy: List<UsageRow>): List<UsageMember> {
    val remaining = (stored?.accounts ?: legacy.map { it.account }).associateBy { it.id }.toMutableMap()
    val links = quota?.storedLinks().orEmpty()
    return buildList {
        for (row in quota?.rows.orEmpty()) {
            val account = links[row.identity]?.let { remaining.remove(it) }
            add(UsageMember(row.identity.provider, row, account, null))
        }
        for (account in remaining.values) {
            val prior = if (quota == null) legacy.find { it.account.id == account.id } else null
            add(UsageMember(account.providerKey(), null, account, prior))
        }
    }
}

internal fun QuotaRow.limits() = windows.sortedBy { it.durationSeconds ?: Long.MAX_VALUE }.map { window ->
    val name = when (window.key.claim) {
        "7d_oi" -> "Fable"
        "primary", "secondary" -> window.label.substringAfter(' ')
        else -> window.label.replaceFirstChar { it.titlecase() }
    }
    Limit(name, window.percent, (window.reset as? QuotaReset.Remaining)?.seconds, window.limited == true)
}

internal val providerOrder = listOf("antigravity", "claude", "codex", "muse")
internal fun providerTitle(provider: String) =
    if (provider == "antigravity") "Gemini" else provider.replaceFirstChar { it.titlecase() }

internal fun providerColor(provider: String) = when (provider) {
    "antigravity" -> UsageColors.gemini
    "claude" -> UsageColors.claude
    "codex" -> UsageColors.codex
    else -> UsageColors.muse
}

@Composable
internal fun ProviderMark(provider: String) {
    val glyph = when (provider) {
        "claude" -> Glyph.CLAUDE
        "codex" -> Glyph.SHELL
        "muse" -> Glyph.MUSE
        "antigravity" -> Glyph.ANTIGRAVITY
        else -> Glyph.AGENT
    }
    GlyphIcon(glyph, providerColor(provider), Modifier.size(T.Size.glyph))
}

@Composable
internal fun LimitStrip(
    quota: QuotaPresentation?, legacy: List<UsageRow>, now: Long, stored: LlmAccounts? = null, open: (String) -> Unit,
) {
    val groups = quota.providerLimits(stored, legacy, now)
        .sortedBy { providerOrder.indexOf(it.provider).let { index -> if (index < 0) Int.MAX_VALUE else index } }
    PhoneGrid(groups, quota?.readFailed == true, open)
}

internal fun QuotaPresentation?.providerLimits(
    stored: LlmAccounts? = null, legacy: List<UsageRow> = emptyList(), now: Long = 0,
): List<ProviderLimits> {
    val quota = this
    return usageMembers(quota, stored, legacy).filter { it.row?.identity?.showInUsageBand != false }
        .groupBy { it.provider }.map { (provider, members) ->
            val selected = members.firstOrNull { it.row?.current == true }
                ?: members.firstOrNull { member ->
                    if (member.stored != null && stored != null) member.stored.id == stored.defaultAccount
                    else member.row?.isDefault == true || member.legacy?.isDefault == true
                }
                ?: members.firstOrNull { it.row?.geminiPool == true } ?: members.first()
            val limits = selected.limits(now)
            ProviderLimits(provider, limits, quota?.readFailed == true || selected.row?.unavailable == true ||
                selected.row?.windows?.any { it.freshness == QuotaFreshness.Stale } == true || selected.legacy?.stale == true,
                members.size - 1, if (selected.row?.geminiPool == true) "Gemini" else null)
        }
}

@Composable
private fun PhoneGrid(groups: List<ProviderLimits>, failed: Boolean, open: (String) -> Unit) {
    val maxHeight = LocalConfiguration.current.screenHeightDp.dp / 3
    BoxWithConstraints(Modifier.fillMaxWidth().background(T.Line.soft).testTag(USAGE_BAND_TAG)) {
        val width = maxWidth.value / LocalDensity.current.fontScale
        val columns = when {
            width < 320 -> 1
            width >= 760 -> 4
            else -> 2
        }.coerceAtMost(groups.size.coerceAtLeast(1))
        Column(
            Modifier.fillMaxWidth().heightIn(max = maxHeight).verticalScroll(rememberScrollState()).padding(bottom = T.Size.hairline),
            verticalArrangement = Arrangement.spacedBy(T.Size.hairline),
        ) {
            if (groups.isEmpty()) {
                Box(Modifier.fillMaxWidth().background(T.Surface.well).clickable { open("claude") }
                    .heightIn(min = T.Size.controlTouch).padding(horizontal = T.Space.sixteen), contentAlignment = Alignment.CenterStart) {
                    Text(if (failed) "Usage unavailable" else "Account usage",
                        style = T.Type.small, color = T.Ink.two)
                }
            }
            for (line in groups.chunked(columns)) {
                Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min), horizontalArrangement = Arrangement.spacedBy(T.Size.hairline)) {
                    for (group in line) {
                        Column(
                            Modifier.weight(1f).fillMaxHeight().background(T.Surface.well)
                                .testTag("usage-provider:${group.provider}")
                                .clickable(onClickLabel = "Account usage") { open(group.provider) }
                                .heightIn(min = T.Size.controlTouch).padding(horizontal = if (width / columns < 190) T.Space.eight else T.Space.twelve, vertical = T.Space.eight),
                            verticalArrangement = Arrangement.spacedBy(T.Space.four, Alignment.CenterVertically),
                        ) {
                            ProviderCell(group, showClock = width / columns >= 176)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun ProviderCell(group: ProviderLimits, showClock: Boolean) {
    val title = group.title ?: group.provider.replaceFirstChar { it.titlecase() }
    val extra = if (group.extra > 0) " +${group.extra}" else ""
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(T.Space.four)) {
        ProviderMark(group.provider)
        val name = AnnotatedString.Builder(title).apply {
            pushStyle(SpanStyle(color = T.Ink.three, fontSize = T.Type.label.fontSize, fontWeight = FontWeight.Normal))
            append(extra)
            pop()
        }.toAnnotatedString()
        Text(name, Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis,
            style = T.Type.small, fontWeight = FontWeight.Bold, color = T.Ink.one)
        group.next?.let { seconds ->
            if (showClock) GlyphIcon(Glyph.CLOCK, T.Ink.two, Modifier.size(T.Space.twelve))
            Text(countdown(seconds), style = T.Type.small, fontSize = T.Type.label.fontSize, color = T.Ink.two,
                modifier = Modifier.semantics { contentDescription = "Next reset in ${countdown(seconds)}" })
        }
    }
    if (group.stale) Text("Stale", style = T.Type.small, color = T.Role.attention)
    if (group.limits.isEmpty()) Text("No reading yet", style = T.Type.small, color = T.Ink.two)
    LimitMeters(group.limits, compact = true)
}

@Composable
internal fun LimitMeters(limits: List<Limit>, compact: Boolean) {
    if (limits.isEmpty()) return
    val space = if (compact) T.Space.eight else T.Space.twelve
    FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(space),
        verticalArrangement = Arrangement.spacedBy(T.Space.four), maxItemsInEachRow = 3) {
        for (limit in limits) {
            val hue = levelColorOf(if (limit.limited) UsageLevel.CRIT else limit.percent?.let(::levelOf))
                ?: when (limit.name.lowercase()) {
                    "5h", "current", "primary" -> UsageColors.current
                    "7d", "weekly", "secondary" -> UsageColors.weekly
                    else -> UsageColors.additional
                }
            val size = if (compact) T.Type.label.fontSize else T.Type.small.fontSize
            Column(Modifier.weight(if (compact && limit.name.length > 3) 1.32f else 1f),
                verticalArrangement = Arrangement.spacedBy(T.Size.rail)) {
                FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                    Text(limit.name, Modifier.padding(end = T.Space.two), color = T.Ink.two, style = T.Type.small, fontSize = size)
                    Text(limit.percent?.let { "$it%" } ?: "—", style = T.Type.small, fontSize = size,
                        fontWeight = FontWeight.Bold, color = T.Ink.one)
                }
                val fraction = ((limit.percent ?: 0) / 100f).coerceIn(0f, 1f)
                MeterBar(fraction, hue, Modifier.semantics {
                    if (limit.percent != null) progressBarRangeInfo = ProgressBarRangeInfo(fraction, 0f..1f)
                })
                if (limit.limited) Text("Limited", color = T.Role.bad, style = T.Type.small, fontSize = size)
            }
        }
    }
}
