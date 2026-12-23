package io.github.joshsymonds.orrery.ui

import java.time.Instant
import java.time.ZoneOffset
import org.junit.Assert.assertEquals
import org.junit.Test

class DockStateWordsTest {
    private val now = 1_000_000L
    private val zone = ZoneOffset.UTC
    private val name = "the auth work"

    private fun facts(
        kind: DockKind = DockKind.SESSION,
        state: String = "",
        interrupting: Boolean = false,
        interruptingSince: Long = 0L,
        turnSince: Long = 0L,
        tool: DockTool? = null,
        changed: Long = 0L,
        reason: String = "",
        interruptedAt: Long = 0L,
        putOff: Boolean = false,
        archived: Boolean = false,
    ) = DockFacts(
        kind = kind,
        name = name,
        state = state,
        interrupting = interrupting,
        interruptingSince = interruptingSince,
        turnSince = turnSince,
        tool = tool,
        changed = changed,
        reason = reason,
        interruptedAt = interruptedAt,
        putOff = putOff,
        archived = archived,
    )

    private fun line(facts: DockFacts, zone: java.time.ZoneId = this.zone) = stateLine(facts, now, zone)

    @Test
    fun anMcpToolReadsItsShortNameItsArgAndElapsedFromTurn() {
        val f = facts(
            state = "working",
            turnSince = now - 75,
            tool = DockTool("mcp__orrery__step_start", "build the app", now - 3),
        )
        assertEquals(
            StateLine("working", "working", "step_start", "build the app", "1:15", DockControl.INTERRUPT),
            line(f),
        )
    }

    @Test
    fun interruptingWhileWorkingSaysInterruptingWithElapsedSinceInterrupt() {
        val f = facts(state = "working", interrupting = true, interruptingSince = now - 10)
        assertEquals(
            StateLine(
                "interrupting",
                "interrupting…",
                "",
                "waiting for the turn to end",
                "0:10",
                DockControl.INTERRUPTING,
            ),
            line(f),
        )
    }

    @Test
    fun clockIsEmptyWhenInterruptingSinceIsUnknown() {
        val f = facts(state = "working", interrupting = true, interruptingSince = 0L)
        assertEquals(
            StateLine("interrupting", "interrupting…", "", "waiting for the turn to end", "", DockControl.INTERRUPTING),
            line(f),
        )
    }

    @Test
    fun interruptingStopsOnceTheStateIsNoLongerWorking() {
        val f = facts(state = "waiting", interrupting = true, interruptingSince = now - 10)
        assertEquals(
            StateLine("waiting", "waiting on you", "", "", "", DockControl.NONE),
            line(f),
        )
    }

    @Test
    fun runningShellUsesTheSameCompactPreviewAsTheTranscript() {
        val tool = DockTool("commandExecution", "/bin/zsh -lc 'git status'", now - 5)
        assertEquals(
            StateLine("working", "working", "Shell", "git status", "0:05", DockControl.INTERRUPT),
            line(facts(state = "working", tool = tool)),
        )
    }

    @Test
    fun workingClockPrefersTurnSinceThenToolStartThenChanged() {
        val tool = DockTool("Bash", "ls -la", now - 5)
        assertEquals(
            StateLine("working", "working", "Shell", "ls -la", "1:15", DockControl.INTERRUPT),
            line(facts(state = "working", turnSince = now - 75, tool = tool, changed = now - 100)),
        )
        assertEquals(
            StateLine("working", "working", "Shell", "ls -la", "0:05", DockControl.INTERRUPT),
            line(facts(state = "working", tool = tool, changed = now - 100)),
        )
        assertEquals(
            StateLine("working", "working", "", "thinking", "1:40", DockControl.INTERRUPT),
            line(facts(state = "working", changed = now - 100)),
        )
        assertEquals(
            StateLine("working", "working", "", "thinking", "", DockControl.INTERRUPT),
            line(facts(state = "working")),
        )
    }

    @Test
    fun emptyToolArgSaysThinking() {
        assertEquals(
            StateLine("working", "working", "Shell", "thinking", "0:05", DockControl.INTERRUPT),
            line(facts(state = "working", tool = DockTool("Bash", "", now - 5))),
        )
    }

    @Test
    fun waitingOnAPutOffQuestionIsIdle() {
        assertEquals(
            StateLine("idle", "waiting on a question you put off", "", "", "", DockControl.NONE),
            line(facts(state = "waiting", putOff = true)),
        )
    }

    @Test
    fun waitingReadsWaitingOnYou() {
        assertEquals(
            StateLine("waiting", "waiting on you", "", "", "", DockControl.NONE),
            line(facts(state = "waiting")),
        )
    }

    @Test
    fun archivedWaitingSessionReadsIdle() {
        assertEquals(
            StateLine("idle", "idle", "", "", "", DockControl.NONE),
            line(facts(state = "waiting", archived = true)),
        )
    }

    @Test
    fun archivedAndPutOffWaitingSessionStillReadsThePutOffWords() {
        assertEquals(
            StateLine("idle", "waiting on a question you put off", "", "", "", DockControl.NONE),
            line(facts(state = "waiting", archived = true, putOff = true)),
        )
    }

    @Test
    fun interruptedByYouShowsTimeOfDayInTheGivenZone() {
        val interruptedAt = Instant.parse("2026-11-19T09:30:00Z").epochSecond
        val f = facts(state = "done", interruptedAt = interruptedAt)
        assertEquals(
            StateLine("interrupted", "interrupted by you", "", "· 09:30", "", DockControl.NONE),
            line(f),
        )
        assertEquals(
            StateLine("interrupted", "interrupted by you", "", "· 11:30", "", DockControl.NONE),
            line(f, ZoneOffset.ofHours(2)),
        )
    }

    @Test
    fun doneShowsAgoOfItsChange() {
        assertEquals(
            StateLine("done", "done", "", "· 4m ago", "", DockControl.NONE),
            line(facts(state = "done", changed = now - 240)),
        )
        assertEquals(
            StateLine("done", "done", "", "", "", DockControl.NONE),
            line(facts(state = "done")),
        )
    }

    @Test
    fun cutOffShowsReasonAndAgoAndResumes() {
        assertEquals(
            StateLine("interrupted", "cut off", "", "· tool timed out · 2h ago", "", DockControl.RESUME),
            line(facts(state = "interrupted", reason = "tool timed out", changed = now - 7_200)),
        )
        assertEquals(
            StateLine("interrupted", "cut off", "", "", "", DockControl.RESUME),
            line(facts(state = "interrupted")),
        )
    }

    @Test
    fun failedShowsReasonAndAgo() {
        assertEquals(
            StateLine("failed", "failed", "", "· boom · 1d ago", "", DockControl.NONE),
            line(facts(state = "failed", reason = "boom", changed = now - 86_400)),
        )
    }

    @Test
    fun stoppedShowsAgoJustNowUnderAMinute() {
        assertEquals(
            StateLine("stopped", "stopped", "", "· just now", "", DockControl.NONE),
            line(facts(state = "stopped", changed = now - 30)),
        )
    }

    @Test
    fun anythingElseIsIdle() {
        assertEquals(
            StateLine("idle", "idle", "", "", "", DockControl.NONE),
            line(facts(kind = DockKind.SHELL)),
        )
    }

    @Test
    fun placeholderForShellTypesACommand() {
        assertEquals("Type a command…", dockPlaceholder(facts(kind = DockKind.SHELL)))
    }

    @Test
    fun placeholderWhileInterruptingSaysStopping() {
        assertEquals(
            "Stopping the auth work…",
            dockPlaceholder(facts(state = "working", interrupting = true, interruptingSince = now - 10)),
        )
    }

    @Test
    fun placeholderWhileWorkingIsQueueForTouch() {
        assertEquals("Queue for the auth work", dockPlaceholder(facts(state = "working")))
    }

    @Test
    fun placeholderWhileWaitingIsAnswerAndOnAQuestionPutOffIsMessage() {
        assertEquals("Answer the auth work", dockPlaceholder(facts(state = "waiting")))
        assertEquals("Message the auth work", dockPlaceholder(facts(state = "waiting", putOff = true)))
    }

    @Test
    fun archivedWaitingSessionPlaceholderIsMessage() {
        assertEquals("Message the auth work", dockPlaceholder(facts(state = "waiting", archived = true)))
    }

    @Test
    fun placeholderForInterruptedByYouSaysStoppedWhereItWas() {
        assertEquals(
            "the auth work stopped where it was. Say what to do next",
            dockPlaceholder(facts(state = "done", interruptedAt = now - 60)),
        )
    }

    @Test
    fun placeholderForCutOffSaysResumeOrSay() {
        assertEquals(
            "the auth work was cut off. Resume it, or say what to do next",
            dockPlaceholder(facts(state = "interrupted")),
        )
    }

    @Test
    fun placeholderForFailedAndStoppedSaysAMessageStartsIt() {
        assertEquals(
            "the auth work failed. A message starts it again",
            dockPlaceholder(facts(state = "failed")),
        )
        assertEquals(
            "the auth work is stopped. A message starts it again",
            dockPlaceholder(facts(state = "stopped")),
        )
    }

    @Test
    fun placeholderOtherwiseIsMessage() {
        assertEquals("Message the auth work", dockPlaceholder(facts(state = "done")))
        assertEquals("Message the auth work", dockPlaceholder(facts(state = "")))
    }

    @Test
    fun elapsedTextIsMinutesAndSecondsThenHoursFromAnHour() {
        assertEquals("0:00", elapsedText(0))
        assertEquals("1:15", elapsedText(75))
        assertEquals("59:59", elapsedText(3_599))
        assertEquals("1:00:00", elapsedText(3_600))
        assertEquals("1:02:03", elapsedText(3_723))
    }

    @Test
    fun elapsedTextIsNeverNegative() {
        assertEquals("0:00", elapsedText(-5))
    }

    @Test
    fun agoTextIsJustNowUnderAMinuteAndLargestWholeUnitAfter() {
        assertEquals("just now", agoText(now - 59, now))
        assertEquals("just now", agoText(now + 30, now))
        assertEquals("1m ago", agoText(now - 60, now))
        assertEquals("59m ago", agoText(now - 3_599, now))
        assertEquals("1h ago", agoText(now - 3_600, now))
        assertEquals("1d ago", agoText(now - 86_400, now))
    }
}
