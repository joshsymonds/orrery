package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.api.Pane
import org.junit.Assert.assertEquals
import org.junit.Test

// The words an inbox row says, over synthetic panes at a synthetic clock.
class InboxTreeWordsTest {
    private val now = 100_000L

    private fun pane(
        state: String,
        summary: String = "",
        question: String = "",
        tool: String = "",
        changed: Long = now - 300,
    ) = Pane(
        id = "p1",
        host = "laptop",
        session = "work",
        window = 0,
        pane = 0,
        cwd = "/home/user/lighthouse",
        command = "",
        state = state,
        summary = summary,
        label = "",
        changed = changed,
        seen = 0L,
        question = question,
        questionHash = "",
        tool = tool,
        orreryId = "conv-1",
    )

    private fun convo(pane: Pane) = Convo(key = "k", pane = pane)

    @Test
    fun aWaitingPaneLeadsItsAskedQuestionWithAQuestionMark() {
        val asked = """{"questions":[{"question":"Which branch?","options":[{"label":"main"},{"label":"dev"}]}]}"""
        val line = convoLineOf(convo(pane("waiting", question = asked)), now)

        assertEquals("? Which branch?", line)
    }

    @Test
    fun aWaitingPermissionReadsItsToolAndArgumentAsItsQuestion() {
        val permission = """{"tool":"Bash","input":{"command":"rm -rf build"}}"""
        val line = convoLineOf(convo(pane("waiting", question = permission)), now)

        assertEquals("? Bash: rm -rf build", line)
    }

    @Test
    fun aWaitingPaneWithNoQuestionWaitsOnYou() {
        assertEquals("waits on you", convoLineOf(convo(pane("waiting")), now))
    }

    @Test
    fun aWaitingHeadlessSessionWithNoQuestionSaysItsLastWordsAndAPaneNeverRepeatsItsTitle() {
        val session = pane("waiting", summary = "Its turn ended on a question in words").copy(headless = true)
        assertEquals("Its turn ended on a question in words", convoLineOf(convo(session), now))
        assertEquals("waits on you", convoLineOf(convo(pane("waiting", summary = "build green")), now))
    }

    @Test
    fun aWorkingPaneReadsItsToolItsArgumentAndItsClock() {
        val tool = """{"id":"t1","name":"Bash","input":"go test ./...","start":${now - 46}}"""
        val line = convoLineOf(convo(pane("working", tool = tool)), now)

        assertEquals("Shell go test ./... · 0:46", line)
    }

    @Test
    fun aWorkingPaneDrawsNoClockWhenTheToolHasNoStart() {
        val tool = """{"id":"t1","name":"Bash","input":"go test ./...","start":0}"""
        val line = convoLineOf(convo(pane("working", tool = tool, changed = now - 300)), now)

        assertEquals("Shell go test ./...", line)
    }

    @Test
    fun anMcpToolReadsItsShortName() {
        val tool = """{"id":"t1","name":"mcp__orrery__step_start","input":"","start":${now - 46}}"""
        val line = convoLineOf(convo(pane("working", tool = tool)), now)

        assertEquals("step_start · 0:46", line)
    }

    @Test
    fun aWorkingSessionWithNoToolReadsItsLastWordsAndAPaneNothing() {
        val session = pane("working", summary = "Reading the parser.").copy(headless = true)

        assertEquals("Reading the parser.", convoLineOf(convo(session), now))
        assertEquals("", convoLineOf(convo(pane("working", summary = "Reading the parser.")), now))
    }

    @Test
    fun aSessionThatIsNotWaitingOrWorkingReadsItsLastWordsAndAPaneNeverRepeatsItsTitle() {
        val session = pane("done", summary = "Wrote the tests.").copy(headless = true)

        assertEquals("Wrote the tests.", convoLineOf(convo(session), now))
        assertEquals("", convoLineOf(convo(pane("done", summary = "Wrote the tests.")), now))
    }

    @Test
    fun aPaneWithNoStateIsATerminalWithNoConversation() {
        assertEquals("a terminal with no conversation", convoLineOf(convo(pane("")), now))
    }
}
