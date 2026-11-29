package io.github.joshsymonds.orrery.ui

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class FollowAfterReaderMoveTest {
    @Test
    fun aMoveTowardTheEndShortOfItKeepsFollowing() {
        assertTrue(followAfterReaderMove(following = true, towardEnd = true, atEnd = false))
    }

    @Test
    fun aMoveAwayFromTheEndShortOfItStopsFollowing() {
        assertFalse(followAfterReaderMove(following = true, towardEnd = false, atEnd = false))
    }

    @Test
    fun aMoveTowardTheEndDoesNotStartFollowingBeforeTheEnd() {
        assertFalse(followAfterReaderMove(following = false, towardEnd = true, atEnd = false))
    }

    @Test
    fun reachingTheEndAlwaysFollows() {
        assertTrue(followAfterReaderMove(following = false, towardEnd = true, atEnd = true))
        assertTrue(followAfterReaderMove(following = false, towardEnd = false, atEnd = true))
    }
}
