package io.github.pgodlews.heymuse

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SharingTest {
    @Test
    fun `focus is asked for once and given back after the last`() {
        val f = FocusHolders()
        assertTrue(f.hold(FocusHolder.TURN))
        f.asked(true)
        assertFalse(f.hold(FocusHolder.RING))
        // The ring stops during the call: the call keeps the room.
        assertFalse(f.release(FocusHolder.RING))
        assertTrue(f.release(FocusHolder.TURN))
        assertFalse(f.release(FocusHolder.TURN))
    }

    @Test
    fun `a refused request is asked for again by the next holder`() {
        val f = FocusHolders()
        assertTrue(f.hold(FocusHolder.TURN))
        f.asked(false)
        assertTrue(f.hold(FocusHolder.RING))
    }

    @Test
    fun `focus taken by a player is asked for again, but not for ever`() {
        val f = FocusHolders()
        f.hold(FocusHolder.TURN)
        f.asked(true)
        repeat(FocusHolders.MAX_RETAKES) {
            assertTrue(f.lost())
            f.asked(true)
        }
        assertFalse(f.lost())
        // The next turn starts afresh.
        f.release(FocusHolder.TURN)
        f.hold(FocusHolder.TURN)
        f.asked(true)
        assertTrue(f.lost())
    }

    @Test
    fun `focus nobody needs is not asked for again`() {
        assertFalse(FocusHolders().lost())
    }

    @Test
    fun `a turn, a ring or a picture is not rest`() {
        assertTrue(resting(Phase.IDLE, ringing = false, picture = false))
        assertFalse(resting(Phase.IDLE, ringing = true, picture = false))
        assertFalse(resting(Phase.THINKING, ringing = false, picture = false))
        assertFalse(resting(Phase.IDLE, ringing = false, picture = true))
    }

    @Test
    fun `a covered film comes back sooner`() {
        assertTrue(dismissDelayMs(coversMedia = true) < dismissDelayMs(coversMedia = false))
    }

    @Test
    fun `the wake word is never easier than trained while something plays`() {
        assertEquals(0.5f, wakeSensitivity(1f, otherMedia = true))
        assertEquals(0.2f, wakeSensitivity(0.2f, otherMedia = true))
        assertEquals(1f, wakeSensitivity(1f, otherMedia = false))
    }

    @Test
    fun `a call nobody speaks in ends soon only when a film may have started it`() {
        assertTrue(falseWake(overMedia = true, spokenTo = false, readyForMs = FALSE_WAKE_MS))
        assertFalse(falseWake(overMedia = true, spokenTo = false, readyForMs = FALSE_WAKE_MS - 1))
        assertFalse(falseWake(overMedia = true, spokenTo = true, readyForMs = FALSE_WAKE_MS))
        assertFalse(falseWake(overMedia = false, spokenTo = false, readyForMs = FALSE_WAKE_MS))
    }

    @Test
    fun `only what was asked for interrupts another app`() {
        assertTrue(mayInterrupt(askedFor = true, otherMedia = true))
        assertTrue(mayInterrupt(askedFor = false, otherMedia = false))
        assertFalse(mayInterrupt(askedFor = false, otherMedia = true))
    }
}
