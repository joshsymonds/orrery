package io.github.joshsymonds.orrery.magnum

/**
 * The phone's Magnum routes, as the round 11 wireframe draws them (`web/visual/wireframe/round11/alchemy-mobile`,
 * INTERACTIONS.md section 1): the field, a piece opened as its card, a conversation, and an Ask. Each route names what
 * it shows by id and carries no screen; nothing reads these routes yet.
 */
sealed interface MagnumRoute {
    /** The field: the everyday view of the pieces, with its list. */
    data object Field : MagnumRoute

    /** A piece opened as its card: the design or part [id]. */
    data class Piece(val id: String) : MagnumRoute

    /** A conversation, full screen, by [id]. [about] is the piece it is asked about, on its about line, or null. */
    data class Conversation(val id: String, val about: String? = null) : MagnumRoute

    /** An Ask about the part [part]. */
    data class Ask(val part: String) : MagnumRoute
}
