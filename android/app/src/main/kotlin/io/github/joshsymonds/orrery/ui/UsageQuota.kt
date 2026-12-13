package io.github.joshsymonds.orrery.ui

import androidx.compose.runtime.State
import io.github.joshsymonds.orrery.api.UsageReadings
import java.io.IOException

internal enum class QuotaKeyKind { Account, Source }

internal data class QuotaIdentity(val provider: String, val kind: QuotaKeyKind, val key: String)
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
