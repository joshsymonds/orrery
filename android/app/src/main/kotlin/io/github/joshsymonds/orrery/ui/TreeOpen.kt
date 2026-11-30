package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.Pane

/**
 * Where a press on a row of the inbox's tree or of a project's page goes on the phone (round 8, F1; flows.md): a
 * conversation opens as itself; a design, contract, epic, one of an epic's steps, a design's running step, or a design's
 * draft, which opens as the contract being drafted, whose conversation is drawn opens that conversation with the thing as
 * the phone sheet over it, held under its work link; a thing on its own row, with no conversation drawn, opens its own
 * page.
 */
internal sealed interface TreeOpening {
    /** The conversation of [pane], opened on its chat. */
    data class Conversation(val pane: Pane) : TreeOpening

    /** The conversation of [pane], opened with [subject] as its phone sheet. */
    data class Sheet(val pane: Pane, val subject: SheetSubject) : TreeOpening

    /** The epic [id]'s own page. */
    data class Epic(val id: String) : TreeOpening

    /** The contract [id]'s own page, which no drawn conversation holds. */
    data class Contract(val id: String) : TreeOpening

    /** The design [id]'s own page, which no drawn conversation works. */
    data class Design(val id: String) : TreeOpening
}

private const val EPIC_PREFIX = "epic:"
private const val STEP_PREFIX = "step:"

/**
 * Where a press on the row keyed [key] in [projects] goes. [epicOfStep] names the epic of each running step by the step's
 * id, so an epic's step opens its epic. Null for a key the tree does not hold.
 */
internal fun treeOpeningOf(key: String, projects: List<Project>, epicOfStep: Map<String, String>): TreeOpening? {
    val convos = projects.flatMap { it.convos + it.ended }
    convos.firstOrNull { it.key == key }?.pane?.let { return TreeOpening.Conversation(it) }
    val thingKey = if (key.startsWith(STEP_PREFIX)) {
        epicOfStep[key.removePrefix(STEP_PREFIX)]?.let { "$EPIC_PREFIX$it" } ?: return null
    } else {
        key
    }
    for (convo in convos) {
        val pane = convo.pane
        convo.designs.firstOrNull { it.key == thingKey }?.let { block ->
            val id = block.design.id
            return if (pane != null) TreeOpening.Sheet(pane, SheetSubject.Thing(designLinkOf(block.design))) else TreeOpening.Design(id)
        }
        for (block in convo.designs) {
            val step = runningStepsOf(block.design.id, block.record).firstOrNull { it.key == thingKey } ?: continue
            return if (pane != null) {
                TreeOpening.Sheet(pane, SheetSubject.Running(step.id, step.design))
            } else {
                TreeOpening.Design(step.design)
            }
        }
        for (block in convo.designs) {
            val draft = block.design.drafts.firstOrNull { DRAFT_KEY_PREFIX + it.id == thingKey } ?: continue
            return if (pane != null) TreeOpening.Sheet(pane, SheetSubject.Thing(draftLinkOf(draft))) else TreeOpening.Contract(draft.id)
        }
        val hung = (convo.allHung + convo.folded).firstOrNull { it.key == thingKey } ?: continue
        return when (hung) {
            is EpicNode -> if (pane != null) {
                TreeOpening.Sheet(pane, SheetSubject.Thing(linkOfKid(hung)))
            } else {
                TreeOpening.Epic(hung.epic.id)
            }
            is ContractNode -> {
                val id = hung.contract.id
                if (pane != null) {
                    TreeOpening.Sheet(pane, SheetSubject.Thing(linkOfKid(hung)))
                } else {
                    TreeOpening.Contract(id)
                }
            }
        }
    }
    return null
}
