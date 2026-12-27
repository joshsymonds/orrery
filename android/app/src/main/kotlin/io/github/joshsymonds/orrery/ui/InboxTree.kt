package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.HostEntry
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.reachableOf

/**
 * One row of a card: a conversation's [pane], a tmux pane or a headless session. [presence] is the presence of the host
 * the pane runs on, with the pane's own unreachable flag, at the clock the tree was placed at.
 */
internal data class Convo(val key: String, val pane: Pane, val presence: HostPresence? = null)

/**
 * A card of the tree: [convos] in the tree's order, and [ended] behind its ended line, newest ended first. [dir] is the
 * absolute directory, empty for the No directory card; [path] abbreviates home only for unmapped rows.
 * [presence] is the presence of [host] at the clock the tree was placed at, which the card's head draws.
 */
internal data class Project(
    val key: String,
    val dir: String,
    val name: String,
    val path: String,
    val host: String,
    val convos: List<Convo>,
    val ended: List<Convo>,
    val presence: HostPresence? = null,
)

/** The inbox lists what is not archived; the archived view lists what is. */
internal enum class TreeView { INBOX, ARCHIVED }

/** A row is unseen while its newest reply is after the owner last saw it. */
internal fun Pane.unread(): Boolean = newestReply > seen

private const val SHELL_SESSION_PREFIX = "_orrery-shell-"
private const val STATE_WAITING = "waiting"
private const val NO_DIRECTORY_KEY = "nodir"
private const val NO_DIRECTORY_NAME = "No directory"
private val HOME_PARENTS = setOf("home", "Users")
private val WORKTREE_SUFFIXES = listOf(".worktrees", "-worktrees")

/** The key a conversation is drawn and named by: its headless session's id, or its tmux pane's host and id. */
internal fun convoKeyOf(pane: Pane): String =
    if (pane.headless) "session:${pane.id}" else "pane:${pane.host}:${pane.id}"

/**
 * Where a card sits: its key, absolute directory, name, shown path, and its host, which the card names on its heading.
 * [noDirectory] marks the No directory card, which sorts last.
 */
private data class CardPlace(
    val key: String,
    val dir: String,
    val name: String,
    val path: String,
    val host: String,
    val noDirectory: Boolean = false,
    val fleet: Boolean = false,
)

/**
 * The tree [view] draws from the rows: conversations grouped by directory, the ended line behind each card, and both in
 * the tree's order. The inbox draws what is not archived, with what serve marks ended behind the ended line; the archived
 * view draws every archived conversation in its card. [hosts] is the host status the tree reads reach from: a card and a
 * headless session on a host that does not answer draw its offline words. [nowSeconds] is the clock the hosts' presence
 * reads, which each row and card carries; placement does not read it.
 */
internal fun inboxTree(
    panes: List<Pane>,
    archivedIds: Set<String>,
    host: String,
    view: TreeView,
    hosts: List<HostEntry> = emptyList(),
    nowSeconds: Long = 0L,
): List<Project> {
    val rows = panes
        .filterNot { it.session.startsWith(SHELL_SESSION_PREFIX) }
        .filter { drawsAsConversation(it) && archivedOf(it, archivedIds) == (view == TreeView.ARCHIVED) }
        .distinctBy { convoKeyOf(it) }
    // A repository may span unrelated checkout paths. Prefer its Shipper's display
    // context, but only the opaque server mapping can join two rows.
    val repositories = rows.filter { it.repositoryId.isNotEmpty() }.groupBy { it.repositoryId }
        .mapValues { (id, members) ->
            val display = members.firstOrNull { it.serviceRole == "shipper" } ?: members.first()
            // The server already chose this repository. Folding a worktree-like
            // name or replacing different users' homes with ~ can hide its identity.
            val dir = display.cwd
            val path = dir.ifEmpty { id }
            val name = dir.trimEnd('/').substringAfterLast('/').ifEmpty { path }
            CardPlace("repo:$id", dir, name, path, display.host.ifEmpty { host })
        }
    val cards = rows.groupBy { pane ->
        when (pane.serviceRole) {
            "scheduler" -> CardPlace("fleet:${pane.id}", "", "Fleet", "", "", fleet = true)
            else -> repositories[pane.repositoryId] ?: placeOfConversation(pane, host)
        }
    }
    return cards.entries
        .sortedWith(
            compareBy<Map.Entry<CardPlace, List<Pane>>> { !it.key.fleet }
                .thenBy { it.key.noDirectory }
                .thenBy { it.key.name.lowercase() }
                .thenBy { it.key.path }
                .thenBy { it.key.host }
                .thenBy { it.key.key },
        )
        .map { (place, members) ->
            val convos = members.map { pane ->
                // The convo's pane carries the archived flag a tmux pane takes from Sessions.List, so readers of the tree
                // need no archivedIds of their own. It carries the unreachable flag the same way, which a headless session
                // takes from hosts.
                val listed = pane.copy(archived = view == TreeView.ARCHIVED, unreachable = unreachableOf(pane, host, hosts))
                Convo(
                    convoKeyOf(pane),
                    listed,
                    rowPresenceOf(hosts, listed.host.ifEmpty { host }, nowSeconds, listed.unreachable),
                )
            }
            val (behind, inTree) = convos.partition { view == TreeView.INBOX && it.pane.ended && it.pane.serviceRole.isEmpty() }
            Project(
                key = place.key,
                dir = place.dir,
                name = place.name,
                path = place.path,
                host = place.host,
                // Keep the Shipper ahead of ordinary conversations regardless of activity.
                convos = inTree.sortedWith(compareBy<Convo> { it.pane.serviceRole != "shipper" }
                    .thenByDescending { it.pane.started }.thenBy { it.key }),
                ended = behind.sortedWith(compareByDescending<Convo> { it.pane.endedAt }.thenBy { it.key }),
                presence = presenceOf(hosts, place.host, nowSeconds),
            )
        }
}

/**
 * Whether a pane draws unreachable: its own flag, which serve sets when the pane's host did not answer, or a headless
 * session whose host [hosts] says does not answer. A headless session with no host is on [serving].
 */
private fun unreachableOf(pane: Pane, serving: String, hosts: List<HostEntry>): Boolean =
    pane.unreachable || (pane.headless && !reachableOf(hosts, pane.host.ifEmpty { serving }))

/**
 * The presence of a conversation's [host] at [nowSeconds], with the pane's own unreachable [flagged] keeping the row offline
 * when the host status does not name the host: serve flagged the pane, so it is offline whatever the status lists.
 */
private fun rowPresenceOf(hosts: List<HostEntry>, host: String, nowSeconds: Long, flagged: Boolean): HostPresence {
    val presence = presenceOf(hosts, host, nowSeconds, flagged)
    return if (flagged && !presence.offline) presence.copy(offline = true) else presence
}

/**
 * Whether a pane draws as a conversation: a headless session always does, and a tmux pane only while a Claude session is
 * bound to it or claude runs in it unbound. A plain terminal draws no row.
 */
internal fun drawsAsConversation(pane: Pane): Boolean = pane.headless || pane.claudeSession.isNotEmpty() || pane.unbound

/** Whether a pane is archived: a headless session by its own flag, a tmux pane by its orrery_id's place in [archivedIds]. */
internal fun archivedOf(pane: Pane, archivedIds: Set<String>): Boolean =
    if (pane.headless) pane.archived else pane.orreryId.isNotEmpty() && pane.orreryId in archivedIds

/** Whether a pane waits on you: it is waiting, not archived, and its owner has not put its question off. */
internal fun waitsOnYou(pane: Pane): Boolean = pane.state == STATE_WAITING && !pane.archived && !pane.putOff

/**
 * The card a conversation sits in: its directory on its host, or the No directory card on its host when it has none. A
 * conversation whose pane names no host is on the serving one.
 */
private fun placeOfConversation(pane: Pane, serving: String): CardPlace {
    val host = pane.host.ifEmpty { serving }
    return if (pane.cwd.isEmpty()) {
        CardPlace("$host|$NO_DIRECTORY_KEY", "", NO_DIRECTORY_NAME, "", host, noDirectory = true)
    } else {
        placeOfDirectory(pane.cwd, host)
    }
}

/**
 * The card of a directory on [host]: a `<repo>.worktrees/<x>` or `<repo>-worktrees/<x>` pair folds to `<repo>`, and
 * home is shown as ~ under /home/<user> or /Users/<user>. Its key carries the host, so one folder on two hosts is two
 * cards.
 */
private fun placeOfDirectory(dir: String, host: String): CardPlace {
    val parts = dir.split('/').filter { it.isNotEmpty() }
    val homed = parts.size >= 2 && parts[0] in HOME_PARENTS
    val head = if (homed) parts.take(2) else emptyList()
    val folders = foldWorktrees(if (homed) parts.drop(2) else parts)
    val absolute = "/" + (head + folders).joinToString("/")
    val path = when {
        !homed -> absolute
        folders.isEmpty() -> "~"
        else -> "~/" + folders.joinToString("/")
    }
    val name = when {
        folders.isNotEmpty() -> folders.last()
        homed -> "~"
        else -> "/"
    }
    return CardPlace("$host|$absolute", absolute, name, path, host)
}

private fun foldWorktrees(parts: List<String>): List<String> {
    val folders = mutableListOf<String>()
    var index = 0
    while (index < parts.size) {
        val repo = if (index + 1 < parts.size) repoOf(parts[index]) else null
        if (repo != null) {
            folders.add(repo)
            index += 2
        } else {
            folders.add(parts[index])
            index += 1
        }
    }
    return folders
}

/** The repo a `<repo>.worktrees` or `<repo>-worktrees` segment belongs to, or null for any other name. */
private fun repoOf(name: String): String? {
    for (suffix in WORKTREE_SUFFIXES) {
        if (name.endsWith(suffix) && name.length > suffix.length) return name.dropLast(suffix.length)
    }
    return null
}
