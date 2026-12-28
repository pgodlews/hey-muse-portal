package io.github.pgodlews.heymuse

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MediaTest {
    private fun picture(phase: Phase = Phase.IDLE, inCall: Boolean = false, ringing: Boolean = false, may: Boolean = true) =
        pictureProblem(phase, inCall, ringing, may)

    private fun sound(
        phase: Phase = Phase.IDLE, inCall: Boolean = false, ringing: Boolean = false, playing: Boolean = false,
        muted: Boolean = false, may: Boolean = true,
    ) = soundProblem(phase, inCall, ringing, playing, muted, may)

    @Test
    fun `a picture may come while Muse waits, thinks, speaks or is in a call`() {
        for (p in listOf(Phase.IDLE, Phase.THINKING, Phase.SPEAKING)) assertNull(picture(phase = p))
        for (p in listOf(Phase.LISTENING, Phase.SPEAKING)) assertNull(picture(phase = p, inCall = true))
    }

    @Test
    fun `a picture does not cover a ring or a question being asked, nor what it may not interrupt`() {
        assertNotNull(picture(ringing = true))
        assertNotNull(picture(phase = Phase.LISTENING))
        assertNotNull(picture(may = false))
    }

    @Test
    fun `a sound never plays while the microphone sends to Muse`() {
        assertNotNull(sound(phase = Phase.LISTENING))
        for (p in Phase.values()) assertNotNull(sound(phase = p, inCall = true))
    }

    @Test
    fun `one sound at a time, and none over a ring, at no volume, or where it may not interrupt`() {
        assertNotNull(sound(playing = true))
        assertNotNull(sound(ringing = true))
        assertTrue(sound(muted = true)!!.startsWith("muted: "))
        assertNotNull(sound(may = false))
        assertNull(sound())
        assertNull(sound(phase = Phase.THINKING))
    }

    @Test
    fun `a sound waits for the end of an answer`() {
        assertEquals(SoundStart.AFTER_ANSWER, soundStart(Phase.SPEAKING, null))
        assertEquals(SoundStart.NOW, soundStart(Phase.THINKING, null))
        assertEquals(SoundStart.NOW, soundStart(Phase.IDLE, null))
        assertEquals(SoundStart.REFUSED, soundStart(Phase.IDLE, "busy: no"))
    }
}
