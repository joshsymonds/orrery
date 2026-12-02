package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.HostEntry

/** A host silent for longer than this many seconds is offline. */
const val OFFLINE_AFTER_SECONDS = 60L

/** A host silent for longer than this many seconds, but not yet offline, is quiet: its heartbeat is late. */
const val HEARTBEAT_SECONDS = 10L

/**
 * One host's presence at a clock. [heard] is the unix seconds it was last heard from, 0 when never. [offline] and
 * [quiet] say whether it has gone silent. [inboxQueued] and [inboxOldestAge] describe its untaken inbox, and [waiting]
 * is whether it is waiting on that inbox while not offline.
 */
data class HostPresence(
    val host: String,
    val heard: Long,
    val offline: Boolean,
    val quiet: Boolean,
    val inboxQueued: Int,
    val inboxOldestAge: Long,
    val waiting: Boolean,
)

/**
 * The presence of [host] at [nowSeconds], from the host status [hosts]. A host the list does not name, or an empty list,
 * is live. A named host is offline when [flagged] (its pane's own unreachable flag), when its entry is not reachable, or
 * when it was heard more than [OFFLINE_AFTER_SECONDS] ago. It is quiet when it is not offline and was heard more than
 * [HEARTBEAT_SECONDS] ago.
 */
fun presenceOf(hosts: List<HostEntry>, host: String, nowSeconds: Long, flagged: Boolean = false): HostPresence {
    val entry = hosts.firstOrNull { it.name == host }
        ?: return HostPresence(
            host = host,
            heard = 0L,
            offline = false,
            quiet = false,
            inboxQueued = 0,
            inboxOldestAge = 0L,
            waiting = false,
        )
    val heardAt = entry.heard > 0L
    val silence = nowSeconds - entry.heard
    val offline = flagged || !entry.reachable || (heardAt && silence > OFFLINE_AFTER_SECONDS)
    val quiet = !offline && heardAt && silence > HEARTBEAT_SECONDS
    return HostPresence(
        host = host,
        heard = entry.heard,
        offline = offline,
        quiet = quiet,
        inboxQueued = entry.inboxQueued,
        inboxOldestAge = entry.inboxOldestAge,
        waiting = entry.waiting && !offline,
    )
}

/** How long ago [heard] was at [nowSeconds], as '<n> s ago', '<n> min ago', '<n> h ago' or '<n> d ago', in whole units. */
fun heardAgo(heard: Long, nowSeconds: Long): String {
    val seconds = (nowSeconds - heard).coerceAtLeast(0L)
    return when {
        seconds < 60L -> "$seconds s ago"
        seconds < 3_600L -> "${seconds / 60} min ago"
        seconds < 86_400L -> "${seconds / 3_600} h ago"
        else -> "${seconds / 86_400} d ago"
    }
}

/**
 * The words that say [presence] at [nowSeconds]: 'offline · last heard <ago>' or 'offline · never heard' when offline,
 * 'last heard <ago>' when quiet, and null for a live host.
 */
fun presenceWords(presence: HostPresence, nowSeconds: Long): String? = when {
    presence.offline && presence.heard > 0L -> "offline · last heard ${heardAgo(presence.heard, nowSeconds)}"
    presence.offline -> "offline · never heard"
    presence.quiet -> "last heard ${heardAgo(presence.heard, nowSeconds)}"
    else -> null
}

/** The words for [presence]'s inbox, 'inbox <queued> · oldest <age>', while it is waiting on it, else null. */
fun inboxWords(presence: HostPresence): String? {
    if (!presence.waiting) return null
    return "inbox ${presence.inboxQueued} · oldest ${ageWords(presence.inboxOldestAge)}"
}

/** An age in seconds as '<n> s', '<n> min' or '<n> h', in whole units. */
private fun ageWords(seconds: Long): String {
    val whole = seconds.coerceAtLeast(0L)
    return when {
        whole < 60L -> "$whole s"
        whole < 3_600L -> "${whole / 60} min"
        else -> "${whole / 3_600} h"
    }
}
