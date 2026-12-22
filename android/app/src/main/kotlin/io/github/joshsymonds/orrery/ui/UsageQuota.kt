package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.State
import androidx.compose.runtime.mutableStateOf
import io.github.joshsymonds.orrery.api.UsageReadings
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageAccountSnapshot
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageAccountSnapshot.Row
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageAccountSnapshot.Window
import java.io.IOException
import kotlin.math.roundToInt

internal enum class QuotaKeyKind { Account, Source }

internal data class QuotaIdentity(val provider: String, val kind: QuotaKeyKind, val key: String)
internal val QuotaIdentity.nodeSubscription: Boolean
    get() = provider == "antigravity" || provider == "muse"

internal val QuotaIdentity.showInUsageBand: Boolean
    get() = kind == QuotaKeyKind.Account || nodeSubscription

internal data class QuotaSource(val key: String, val kind: String, val host: String?, val seat: String?)
internal data class QuotaClaim(val claim: String, val period: String?)

internal enum class QuotaFreshness { NoReadingYet, Unknown, Fresh, Stale, Expired }

internal sealed interface QuotaReset {
    data class Remaining(val seconds: Long) : QuotaReset
    data object Unknown : QuotaReset
    data object Expired : QuotaReset
}

internal data class QuotaWindow(
    val key: QuotaClaim,
    val label: String,
    val durationSeconds: Long?,
    val percent: Int?,
    val ageSeconds: Long?,
    val reset: QuotaReset,
    val freshness: QuotaFreshness,
    val status: String?,
    val limited: Boolean?,
)

/** Actions come only from the accounts context, keyed by stored id, never from quota evidence. */
internal typealias QuotaCapabilities = Map<String, List<String>>

internal data class QuotaRow(
    val identity: QuotaIdentity,
    val label: String,
    val sources: List<QuotaSource>,
    val storedAccountId: String?,
    val actions: List<String>,
    val current: Boolean?,
    val isDefault: Boolean?,
    val unavailable: Boolean,
    val windows: List<QuotaWindow>,
)

internal enum class QuotaMode { Pending, Legacy, Complete, Incomplete, Unavailable }

/** Mode and read failure are independent of the retained snapshot, even when its inventory is empty. */
internal data class QuotaPresentation(
    val mode: QuotaMode = QuotaMode.Pending,
    val readFailed: Boolean = false,
    val revision: ULong? = null,
    val rows: List<QuotaRow> = emptyList(),
)

/** One instance per serving controller. Each attempt belongs to its issuer, even across a controller switch. */
internal interface UsageQuota {
    val presentation: State<QuotaPresentation>

    /** Recompute on clock advances and resume, independently of network completion. */
    fun update(now: Long, capabilities: QuotaCapabilities)

    fun begin(): Attempt

    interface Attempt {
        fun success(result: UsageReadings)
        fun failure(error: IOException)
    }
}

/** Reads resume on the UI thread. Keep the original observations, not the last display values. */
internal class QuotaCache : UsageQuota {
    override val presentation = mutableStateOf(QuotaPresentation())
    private val inventory = linkedMapOf<QuotaIdentity, CachedRow>()
    private var now = 0L
    private var capabilities: QuotaCapabilities = emptyMap()
    private var latest: UsageQuota.Attempt? = null

    override fun update(now: Long, capabilities: QuotaCapabilities) {
        if (this.now == now && this.capabilities == capabilities) return
        this.now = now
        this.capabilities = capabilities
        if (inventory.isNotEmpty()) presentation.value = presentation.value.copy(rows = project())
    }

    // A newer request supersedes an error or an unversioned reply, but even an earlier request
    // can deliver the newest published revision. Never use the presence of rows as the fence.
    override fun begin(): UsageQuota.Attempt = object : UsageQuota.Attempt {
        override fun success(result: UsageReadings) {
            val snapshot = result.snapshot
            val revision = presentation.value.revision
            if (snapshot == null) {
                if (latest === this && revision == null) presentation.value = QuotaPresentation(QuotaMode.Legacy)
                return
            }
            val incoming = snapshot.revision.toULong()
            if (incoming <= (revision ?: 0uL)) return
            reconcile(snapshot)
            presentation.value = QuotaPresentation(
                mode = if (snapshot.complete) QuotaMode.Complete else QuotaMode.Incomplete,
                revision = incoming,
                rows = project(),
            )
        }

        override fun failure(error: IOException) {
            if (latest === this) {
                presentation.value = presentation.value.copy(mode = QuotaMode.Unavailable, readFailed = true)
            }
        }
    }.also { latest = it }

    private fun reconcile(snapshot: UsageAccountSnapshot) {
        if (snapshot.complete) inventory.clear()
        for (row in snapshot.rowsList) {
            val id = row.identity.key() ?: continue
            val claims = inventory[id]?.claims ?: linkedMapOf()
            for (window in row.windowsList) claims[window.claim] = window
            inventory[id] = CachedRow(row, claims)
        }
        for (removal in snapshot.removalsList) {
            val id = removal.identity.key() ?: continue
            if (!removal.hasClaim()) {
                if (!removal.hasPeriodKey()) inventory.remove(id)
                continue
            }
            val claims = inventory[id]?.claims ?: continue
            val window = claims[removal.claim] ?: continue
            if (!removal.hasPeriodKey() || window.period() == removal.periodKey) claims.remove(removal.claim)
        }
    }

    private fun project(): List<QuotaRow> = inventory.map { (id, cached) ->
        val row = cached.metadata
        val verified = id.kind == QuotaKeyKind.Account
        val storedId = row.storedAccountId.takeIf { verified && it.isNotEmpty() }
        QuotaRow(
            identity = id,
            label = when {
                verified -> row.label
                id.nodeSubscription -> row.sourcesList.flatMap { listOf(it.seat, it.host) }
                    .filter { it.isNotEmpty() }.joinToString(" · ")
                else -> "Account unknown"
            },
            sources = row.sourcesList.map {
                QuotaSource(it.key, it.kind, if (it.hasHost()) it.host else null, if (it.hasSeat()) it.seat else null)
            },
            storedAccountId = storedId,
            actions = storedId?.let { capabilities[it] }.orEmpty(),
            current = if (verified && row.hasCurrent()) row.current else null,
            isDefault = if (verified && row.hasIsDefault()) row.isDefault else null,
            unavailable = row.unavailable,
            windows = cached.claims.values.map { it.project(id.provider, now) },
        )
    }

    private class CachedRow(val metadata: Row, val claims: MutableMap<String, Window>)
}

private fun UsageAccountSnapshot.Identity.key(): QuotaIdentity? = when {
    provider.isEmpty() -> null
    accountKey.isNotEmpty() -> QuotaIdentity(provider, QuotaKeyKind.Account, accountKey)
    sourceKey.isNotEmpty() -> QuotaIdentity(provider, QuotaKeyKind.Source, sourceKey)
    else -> null
}

private fun Window.period(): String? = if (hasPeriodKey()) periodKey else null

private fun Window.project(provider: String, now: Long): QuotaWindow {
    val duration = durationSeconds.takeIf { it > 0 }
    val reset = when {
        !hasResetAt() -> QuotaReset.Unknown
        now >= resetAt -> QuotaReset.Expired
        else -> QuotaReset.Remaining(resetAt - now)
    }
    val freshness = when {
        reset == QuotaReset.Expired -> QuotaFreshness.Expired
        !hasObservedAt() -> QuotaFreshness.NoReadingYet
        !hasStaleAt() -> QuotaFreshness.Unknown
        now >= staleAt -> QuotaFreshness.Stale
        else -> QuotaFreshness.Fresh
    }
    val active = hasObservedAt() && reset != QuotaReset.Expired
    val fraction = utilization.takeIf { hasUtilization() && it in 0.0..1.0 }
    val observed = if (fraction != null && hasUtilizationObservedAt()) utilizationObservedAt else observedAt
    return QuotaWindow(
        key = QuotaClaim(claim, period()),
        label = when {
            provider == "claude" && claim == "7d_oi" -> "Fable 7d_oi"
            provider == "codex" && (claim == "primary" || claim == "secondary") ->
                claim.replaceFirstChar { it.uppercase() } + (duration?.let { " ${durationLabel(it)}" } ?: "")
            else -> claim
        },
        durationSeconds = duration,
        percent = if (active && fraction != null) (fraction * 100).roundToInt() else null,
        ageSeconds = if (hasObservedAt()) now - observed else null,
        reset = reset,
        freshness = freshness,
        status = if (active && hasStatus()) status else null,
        limited = if (active && hasLimited()) limited else null,
    )
}

private fun durationLabel(seconds: Long): String = when {
    seconds % 86400 == 0L -> "${seconds / 86400}d"
    seconds % 3600 == 0L -> "${seconds / 3600}h"
    seconds % 60 == 0L -> "${seconds / 60}m"
    else -> "${seconds}s"
}
