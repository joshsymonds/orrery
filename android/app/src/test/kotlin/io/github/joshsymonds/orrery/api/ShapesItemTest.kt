package io.github.joshsymonds.orrery.api

import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as ConversationItemProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Test

class ShapesItemTest {
    @Test
    fun shapesStreamedItemKeepsItsSenderAndPromptId() {
        val delta = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(1L)
            .setReset(true)
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("prompt")
                    .setTime(1700000000L)
                    .setText("Example engine prompt.")
                    .setSender("engine")
                    .setPromptId("prompt-1"),
            )
            .build()
        FakeOrreryServer().use { server ->
            server.route(SESSION_WATCH_CONVERSATION) { Reply.Stream(listOf(delta), StreamEnd.Clean) }
            val received = mutableListOf<ConversationItem>()

            runBlocking {
                OrreryClient(server.baseUrl).watchSession(SESSION_ID, 0L) { received.addAll(it.items) }
            }

            val item = received.single()
            assertEquals("engine", item.sender)
            assertEquals("prompt-1", item.promptId)
        }
    }

    // Round 8 (audit 1 S11): a sub-agent's own tool line carries the tool use of the call it belongs to; the
    // conversation's own lines carry none.
    @Test
    fun shapesStreamedItemKeepsTheSubAgentCallItBelongsTo() {
        val delta = SessionsWatchConversationResponse.newBuilder()
            .setTranscript(SESSION_ID)
            .setSeq(1L)
            .setReset(true)
            .addItems(ConversationItemProto.newBuilder().setKind("tool").setTool("Agent").setId("toolu_parent"))
            .addItems(ConversationItemProto.newBuilder().setKind("tool").setTool("Grep").setId("toolu_child").setParent("toolu_parent"))
            .build()
        FakeOrreryServer().use { server ->
            server.route(SESSION_WATCH_CONVERSATION) { Reply.Stream(listOf(delta), StreamEnd.Clean) }
            val received = mutableListOf<ConversationItem>()

            runBlocking {
                OrreryClient(server.baseUrl).watchSession(SESSION_ID, 0L) { received.addAll(it.items) }
            }

            assertEquals(listOf("", "toolu_parent"), received.map { it.parent })
        }
    }

    @Test
    fun shapesFetchedItemKeepsItsSenderAndPromptId() {
        val response = ConversationResponse.newBuilder()
            .addItems(
                ConversationItemProto.newBuilder()
                    .setKind("prompt")
                    .setTime(1700000000L)
                    .setText("Example owner prompt.")
                    .setSender("owner")
                    .setPromptId("prompt-2"),
            )
            .build()
        FakeOrreryServer().use { server ->
            server.respond(CONVERSATION, response)

            val item = requireNotNull(OrreryClient(server.baseUrl).conversation("%3", "example-host")).items.single()

            assertEquals("owner", item.sender)
            assertEquals("prompt-2", item.promptId)
        }
    }

    private companion object {
        const val SESSION_ID = "0123456789abcdef0123456789abcdef"
        const val SESSION_WATCH_CONVERSATION = "/orrery.v1.Sessions/WatchConversation"
        const val CONVERSATION = "/orrery.v1.Panes/Conversation"
    }
}
