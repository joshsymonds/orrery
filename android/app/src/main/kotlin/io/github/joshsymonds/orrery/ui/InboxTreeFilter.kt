package io.github.joshsymonds.orrery.ui

/** The two chips: the conversations that wait on you, and the unseen rows. */
internal data class Counts(val waiting: Int, val fresh: Int)

/** The narrowing a chip picks: [NONE] for the whole tree, [WAITING] for what waits on you, [NEW] for unseen rows. */
internal enum class Narrow { NONE, WAITING, NEW }

private val WHITESPACE = Regex("\\s+")

/** The chips' counts over the cards in the tree: each waiting conversation and each unseen row once. */
internal fun countsOf(projects: List<Project>): Counts = Counts(
    waiting = projects.sumOf { project -> project.convos.count { waitsOnYou(it.pane) } },
    fresh = projects.sumOf { unseenRows(it).size },
)

/** A folded card's waiting number: the chip's count over that card alone. */
internal fun projectWaiting(project: Project): Int = countsOf(listOf(project)).waiting

/** The cards narrowed to the conversations that wait on you, or to unseen rows. Either narrowing drops the ended line. */
internal fun narrow(projects: List<Project>, by: Narrow): List<Project> = when (by) {
    Narrow.NONE -> projects
    Narrow.WAITING -> projects.mapNotNull { project -> project.withOnly(project.convos.filter { waitsOnYou(it.pane) }) }
    Narrow.NEW -> projects.mapNotNull { project -> project.withOnly(unseenRows(project)) }
}

private fun Project.withOnly(rows: List<Convo>): Project? =
    if (rows.isEmpty()) null else copy(convos = rows, ended = emptyList())

/** The cards with the conversations that match every word of [query], ignoring case. */
internal fun search(projects: List<Project>, query: String): List<Project> {
    val words = query.lowercase().split(WHITESPACE).filter { it.isNotEmpty() }
    return projects.mapNotNull { project ->
        val convos = project.convos.filter { matches(words, rowFields(project, it)) }
        val ended = project.ended.filter { matches(words, rowFields(project, it)) }
        if (convos.isEmpty() && ended.isEmpty()) null else project.copy(convos = convos, ended = ended)
    }
}

/** A card's unseen rows, archived ones never. Each conversation draws in one place, so each is listed once. */
private fun unseenRows(project: Project): List<Convo> =
    (project.convos + project.ended).filter { it.pane.unread() && !it.pane.archived }

/** Whether every word appears in the fields' text, ignoring case. */
private fun matches(words: List<String>, fields: List<String>): Boolean {
    val text = fields.joinToString(" ").lowercase()
    return words.all { text.contains(it) }
}

private fun rowFields(project: Project, convo: Convo): List<String> =
    listOf(convo.pane.label, convo.pane.state, convo.pane.host, project.name, project.path,
        convo.pane.cwd, convo.pane.serviceRole, convo.pane.roleStatus, convo.pane.placementReason)
