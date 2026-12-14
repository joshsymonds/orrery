package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.Conversation
import io.github.joshsymonds.orrery.api.ConversationContext
import io.github.joshsymonds.orrery.api.ConversationDelta
import io.github.joshsymonds.orrery.api.ConversationItem
import io.github.joshsymonds.orrery.api.ConversationState
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.PendingItem
import io.github.joshsymonds.orrery.api.QueuedItem
import io.github.joshsymonds.orrery.api.SessionRequest
import io.github.joshsymonds.orrery.api.UnfinishedText
import io.github.joshsymonds.orrery.api.WaitingItem
import org.junit.Assert.assertEquals
import org.junit.Test
import kotlinx.coroutines.runBlocking
import io.github.joshsymonds.orrery.api.SessionOlderPage

class ConversationStreamTest {
    private fun item(text: String) = ConversationItem("reply", 0L, text, "", "", "", false)

    private fun numbered(from: Int, to: Int) = (from..to).map { item("item-$it") }

    private fun pane(id: String) = Pane(id, "host", "session", 0, 0, "/cwd", "claude", "idle", "", "label", 0L, 0L, "", "")

    private fun state(origin: String, pane: Pane? = null) = ConversationState(
        origin = origin,
        goal = "goal-$origin",
        waiting = listOf(WaitingItem("queued-$origin", 0L, false)),
        context = ConversationContext(tokens = 10L, window = 100L),
        pane = pane,
    )

    private fun unfinished(text: String) = UnfinishedText("msg-1", 0, "", "text", text)

    private fun request(id: String) = SessionRequest(id, "question", "question-$id", listOf("yes", "no"))

    private fun queuedItem(id: String, state: String = "queued") = QueuedItem(id, "text-$id", state, "turn")

    private fun delta(
        seq: Long,
        reset: Boolean = false,
        items: List<ConversationItem> = emptyList(),
        state: ConversationState? = null,
        transcript: String = "t1",
        unfinished: List<UnfinishedText> = emptyList(),
        queued: List<QueuedItem> = emptyList(),
    ) = ConversationDelta(transcript, seq, reset, items, state, unfinished, queued)

    private fun held(
        items: List<ConversationItem> = listOf(item("old-1")),
        pane: Pane? = pane("old-pane"),
        unfinished: List<UnfinishedText> = emptyList(),
        request: SessionRequest? = null,
    ) = StreamedConversation(
        transcript = "t1",
        seq = 1L,
        conversation = Conversation(
            origin = "old-origin",
            items = items,
            goal = "old-goal",
            waiting = listOf(WaitingItem("old-queued", 0L, true)),
            context = ConversationContext(tokens = 5L, window = 50L),
        ),
        pane = pane,
        unfinished = unfinished,
        request = request,
    )

    @Test
    fun firstDeltaWithNothingHeldHoldsItsItemsAndStateAndPane() {
        val absent: StreamedConversation? = null

        val result = absent.applyDelta(
            delta(seq = 3L, items = listOf(item("a"), item("b")), state = state("new", pane("p1"))),
        )

        assertEquals(
            StreamedConversation(
                transcript = "t1",
                seq = 3L,
                conversation = Conversation(
                    origin = "new",
                    items = listOf(item("a"), item("b")),
                    goal = "goal-new",
                    waiting = listOf(WaitingItem("queued-new", 0L, false)),
                    context = ConversationContext(tokens = 10L, window = 100L),
                ),
                pane = pane("p1"),
            ),
            result,
        )
    }

    @Test
    fun firstDeltaKeepsTheWholePage() {
        val absent: StreamedConversation? = null

        val result = absent.applyDelta(delta(seq = 2L, items = numbered(1, 5)))

        assertEquals(numbered(1, 5), result.conversation.items)
    }

    @Test
    fun resetReplacesHeldItemsAndStateAndTakesNewTranscript() {
        val result = held().applyDelta(
            delta(seq = 7L, reset = true, items = listOf(item("c")), state = state("new", pane("p2")), transcript = "t2"),
        )

        assertEquals(
            StreamedConversation(
                transcript = "t2",
                seq = 7L,
                conversation = Conversation(
                    origin = "new",
                    items = listOf(item("c")),
                    goal = "goal-new",
                    waiting = listOf(WaitingItem("queued-new", 0L, false)),
                    context = ConversationContext(tokens = 10L, window = 100L),
                ),
                pane = pane("p2"),
            ),
            result,
        )
    }

    @Test
    fun resetWithoutStateClearsStateFields() {
        val result = held().applyDelta(delta(seq = 8L, reset = true, items = listOf(item("c")), state = null))

        assertEquals(
            StreamedConversation(
                transcript = "t1",
                seq = 8L,
                conversation = Conversation(origin = "", items = listOf(item("c")), goal = "", waiting = emptyList(), context = null),
                pane = null,
            ),
            result,
        )
    }

    @Test
    fun resetKeepsTheWholePage() {
        val result = held().applyDelta(delta(seq = 9L, reset = true, items = numbered(1, 5)))

        assertEquals(numbered(1, 5), result.conversation.items)
    }

    @Test
    fun laterDeltaAppendsItemsInOrder() {
        val result = held(items = listOf(item("old-1"))).applyDelta(
            delta(seq = 2L, items = listOf(item("n1"), item("n2"))),
        )

        assertEquals(listOf(item("old-1"), item("n1"), item("n2")), result.conversation.items)
        assertEquals(2L, result.seq)
    }

    @Test
    fun laterDeltaRetainsEarlierItems() {
        val result = held(items = listOf(item("o1"), item("o2"))).applyDelta(
            delta(seq = 3L, items = listOf(item("n1"), item("n2"))),
        )

        assertEquals(listOf(item("o1"), item("o2"), item("n1"), item("n2")), result.conversation.items)
    }

    @Test
    fun aLiveDeltaKeepsEveryPageAndItsCursor() = runBlocking {
        val reader = ConversationHistory("session:s", null) { asked ->
            val before = asked.oldest.toInt()
            SessionOlderPage(numbered(before - 100, before - 1), asked.oldest - 100, before > 101)
        }
        reader.accept(delta(250, true, numbered(201, 250)).copy(oldest = 201))
        reader.older()
        reader.accept(delta(251, items = numbered(251, 251)))
        reader.older()
        assertEquals(numbered(1, 251), reader.current?.conversation?.items)
        assertEquals(0L, reader.current?.oldest)
        assertEquals(251L, reader.current?.seq)
    }

    @Test
    fun aResetInvalidatesAnOlderPageEvenWhenTheCursorIsReused() = runBlocking {
        lateinit var reader: ConversationHistory
        reader = ConversationHistory("pane:h:%1", null) {
            reader.accept(delta(3, true, numbered(3, 3), transcript = "other").copy(oldest = 2))
            SessionOlderPage(numbered(1, 1), 1, false)
        }
        reader.accept(delta(2, true, numbered(2, 2)).copy(oldest = 2))
        reader.older()
        assertEquals(numbered(3, 3), reader.current?.conversation?.items)
        assertEquals(2L, reader.current?.oldest)
    }

    @Test
    fun laterDeltaWithoutStateKeepsHeldStateAndPane() {
        val heldState = held()

        val result = heldState.applyDelta(delta(seq = 4L, items = listOf(item("n1")), state = null))

        assertEquals(heldState.conversation.origin, result.conversation.origin)
        assertEquals(heldState.conversation.goal, result.conversation.goal)
        assertEquals(heldState.conversation.waiting, result.conversation.waiting)
        assertEquals(heldState.conversation.context, result.conversation.context)
        assertEquals(heldState.pane, result.pane)
    }

    @Test
    fun laterDeltaWithStateReplacesEveryStateFieldAndPane() {
        val result = held().applyDelta(
            delta(seq = 5L, items = listOf(item("n1")), state = state("new", pane("p2"))),
        )

        assertEquals(
            StreamedConversation(
                transcript = "t1",
                seq = 5L,
                conversation = Conversation(
                    origin = "new",
                    items = listOf(item("old-1"), item("n1")),
                    goal = "goal-new",
                    waiting = listOf(WaitingItem("queued-new", 0L, false)),
                    context = ConversationContext(tokens = 10L, window = 100L),
                ),
                pane = pane("p2"),
            ),
            result,
        )
    }

    @Test
    fun laterDeltaWithStateAndNoPaneClearsHeldPane() {
        val result = held(pane = pane("old-pane")).applyDelta(delta(seq = 6L, state = state("new", pane = null)))

        assertEquals(null, result.pane)
    }

    @Test
    fun laterDeltaWithEmptyStateFieldsClearsHeldOriginGoalAndWaiting() {
        val emptyState = state("new").copy(origin = "", goal = "", waiting = emptyList())

        val result = held().applyDelta(delta(seq = 6L, state = emptyState))

        assertEquals("", result.conversation.origin)
        assertEquals("", result.conversation.goal)
        assertEquals(emptyList<WaitingItem>(), result.conversation.waiting)
    }

    @Test
    fun laterDeltaWithStateWithoutContextClearsHeldContext() {
        val stateWithoutContext = state("new").copy(context = null)

        val result = held().applyDelta(delta(seq = 6L, state = stateWithoutContext))

        assertEquals(null, result.conversation.context)
    }

    @Test
    fun keepaliveChangesOnlyTranscriptAndSeq() {
        val heldState = held()

        val result = heldState.applyDelta(delta(seq = 9L, transcript = "t2"))

        assertEquals(heldState.copy(transcript = "t2", seq = 9L), result)
    }

    @Test
    fun firstDeltaWithNothingHeldHoldsUnfinishedSetAndStateRequest() {
        val absent: StreamedConversation? = null

        val result = absent.applyDelta(
            delta(seq = 3L, unfinished = listOf(unfinished("u1")), state = state("new").copy(request = request("r1"))),
        )

        assertEquals(listOf(unfinished("u1")), result.unfinished)
        assertEquals(request("r1"), result.request)
    }

    @Test
    fun resetHoldsDeltaUnfinishedSetAndTakesStateRequest() {
        val result = held(unfinished = listOf(unfinished("old-u")), request = request("old-r")).applyDelta(
            delta(
                seq = 7L,
                reset = true,
                unfinished = listOf(unfinished("u2")),
                state = state("new").copy(request = request("r2")),
            ),
        )

        assertEquals(listOf(unfinished("u2")), result.unfinished)
        assertEquals(request("r2"), result.request)
    }

    @Test
    fun resetWithoutStateHoldsNullRequestAndDeltaUnfinishedSet() {
        val result = held(unfinished = listOf(unfinished("old-u")), request = request("old-r")).applyDelta(
            delta(seq = 8L, reset = true, unfinished = listOf(unfinished("u2")), state = null),
        )

        assertEquals(listOf(unfinished("u2")), result.unfinished)
        assertEquals(null, result.request)
    }

    @Test
    fun laterDeltaWithoutStateReplacesHeldUnfinishedSet() {
        val result = held(unfinished = listOf(unfinished("old-u"))).applyDelta(
            delta(seq = 2L, unfinished = listOf(unfinished("u2"))),
        )

        assertEquals(listOf(unfinished("u2")), result.unfinished)
    }

    @Test
    fun laterDeltaWithStateReplacesHeldUnfinishedSet() {
        val result = held(unfinished = listOf(unfinished("old-u"))).applyDelta(
            delta(seq = 2L, unfinished = listOf(unfinished("u2")), state = state("new")),
        )

        assertEquals(listOf(unfinished("u2")), result.unfinished)
    }

    @Test
    fun laterDeltaWithEmptyUnfinishedSetClearsHeldSetWithAndWithoutState() {
        val withoutState = held(unfinished = listOf(unfinished("old-u"))).applyDelta(delta(seq = 2L))
        val withState = held(unfinished = listOf(unfinished("old-u"))).applyDelta(delta(seq = 2L, state = state("new")))

        assertEquals(emptyList<UnfinishedText>(), withoutState.unfinished)
        assertEquals(emptyList<UnfinishedText>(), withState.unfinished)
    }

    @Test
    fun laterDeltaWithStateTakesItsRequest() {
        val result = held(request = request("old-r")).applyDelta(
            delta(seq = 2L, state = state("new").copy(request = request("r2"))),
        )

        assertEquals(request("r2"), result.request)
    }

    @Test
    fun laterDeltaWithStateWithoutRequestClearsHeldRequest() {
        val result = held(request = request("old-r")).applyDelta(delta(seq = 2L, state = state("new")))

        assertEquals(null, result.request)
    }

    @Test
    fun laterDeltaWithoutStateKeepsHeldRequest() {
        val result = held(request = request("old-r")).applyDelta(delta(seq = 2L, items = listOf(item("n1"))))

        assertEquals(request("old-r"), result.request)
    }

    @Test
    fun firstDeltaWithNothingHeldTakesInterruptingFactsAndPending() {
        val absent: StreamedConversation? = null

        val result = absent.applyDelta(
            delta(
                seq = 3L,
                state = state("new").copy(
                    interrupting = true,
                    interruptingSince = 40L,
                    turnSince = 30L,
                    pending = listOf(PendingItem("event-1", "step_end", "speak")),
                ),
            ),
        )

        assertEquals(true, result.interrupting)
        assertEquals(40L, result.interruptingSince)
        assertEquals(30L, result.turnSince)
        assertEquals(listOf(PendingItem("event-1", "step_end", "speak")), result.pending)
    }

    @Test
    fun laterDeltaWithoutStateKeepsInterruptingFactsAndPending() {
        val heldFacts = held().copy(
            interrupting = true,
            interruptingSince = 40L,
            turnSince = 30L,
            pending = listOf(PendingItem("event-1", "step_end", "speak")),
        )

        val result = heldFacts.applyDelta(delta(seq = 2L, items = listOf(item("n1"))))

        assertEquals(true, result.interrupting)
        assertEquals(40L, result.interruptingSince)
        assertEquals(30L, result.turnSince)
        assertEquals(listOf(PendingItem("event-1", "step_end", "speak")), result.pending)
    }

    @Test
    fun laterDeltaWithStateReplacesInterruptingFactsAndPending() {
        val heldFacts = held().copy(
            interrupting = true,
            interruptingSince = 40L,
            turnSince = 30L,
            pending = listOf(PendingItem("event-1", "step_end", "speak")),
        )

        val result = heldFacts.applyDelta(delta(seq = 2L, state = state("new")))

        assertEquals(false, result.interrupting)
        assertEquals(0L, result.interruptingSince)
        assertEquals(0L, result.turnSince)
        assertEquals(emptyList<PendingItem>(), result.pending)
    }

    @Test
    fun resetWithoutStateClearsInterruptingFactsAndPending() {
        val heldFacts = held().copy(
            interrupting = true,
            interruptingSince = 40L,
            turnSince = 30L,
            pending = listOf(PendingItem("event-1", "step_end", "speak")),
        )

        val result = heldFacts.applyDelta(delta(seq = 8L, reset = true, state = null))

        assertEquals(false, result.interrupting)
        assertEquals(0L, result.interruptingSince)
        assertEquals(0L, result.turnSince)
        assertEquals(emptyList<PendingItem>(), result.pending)
    }

    @Test
    fun firstDeltaWithNothingHeldTakesItsQueue() {
        val absent: StreamedConversation? = null

        val result = absent.applyDelta(delta(seq = 1L, queued = listOf(queuedItem("q1"), queuedItem("q2"))))

        assertEquals(listOf(queuedItem("q1"), queuedItem("q2")), result.queued)
    }

    @Test
    fun queuedIsReplacedByEachDeltasQueue() {
        val absent: StreamedConversation? = null

        val first = absent.applyDelta(delta(seq = 1L, queued = listOf(queuedItem("q1"), queuedItem("q2"))))
        val second = first.applyDelta(delta(seq = 2L, queued = listOf(queuedItem("q3"))))
        val third = second.applyDelta(delta(seq = 3L, state = state("new")))

        assertEquals(listOf(queuedItem("q1"), queuedItem("q2")), first.queued)
        assertEquals(listOf(queuedItem("q3")), second.queued)
        assertEquals(emptyList<QueuedItem>(), third.queued)
    }

    @Test
    fun unsentHoldsTheCanceledAndDiscardedPromptIdsOfAResetAndNotTheQueuedOnes() {
        val absent: StreamedConversation? = null

        val result = absent.applyDelta(
            delta(
                seq = 1L,
                reset = true,
                queued = listOf(queuedItem("q1"), queuedItem("q2", "canceled"), queuedItem("q3", "discarded")),
            ),
        )

        assertEquals(listOf("q2", "q3"), result.unsent)
    }

    @Test
    fun unsentGrowsByTheCanceledAndDiscardedPromptIdsOfEachDeltaAndKeepsThem() {
        val absent: StreamedConversation? = null

        val first = absent.applyDelta(delta(seq = 1L, reset = true, queued = listOf(queuedItem("q1", "canceled"))))
        val second = first.applyDelta(delta(seq = 2L, queued = listOf(queuedItem("q2", "discarded"), queuedItem("q3"))))
        val third = second.applyDelta(delta(seq = 3L))
        val fourth = third.applyDelta(delta(seq = 4L, queued = listOf(queuedItem("q1", "canceled"), queuedItem("q4", "canceled"))))

        assertEquals(listOf("q1"), first.unsent)
        assertEquals(listOf("q1", "q2"), second.unsent)
        assertEquals(listOf("q1", "q2"), third.unsent)
        assertEquals(listOf("q1", "q2", "q4"), fourth.unsent)
    }
}
