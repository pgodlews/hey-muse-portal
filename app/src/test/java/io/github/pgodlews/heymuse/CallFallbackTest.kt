package io.github.pgodlews.heymuse

import org.junit.Assert.assertEquals
import org.junit.Test

class CallFallbackTest {
    @Test
    fun `a video call that never started falls back to a voice-only call`() {
        assertEquals(AfterCall.VOICE_CALL, afterCall(live = false, wasVideo = true, hungUp = false))
    }

    @Test
    fun `a voice-only call that never started falls back to a voice note`() {
        assertEquals(AfterCall.VOICE_NOTE, afterCall(live = false, wasVideo = false, hungUp = false))
    }

    @Test
    fun `hanging up while a call is being set up ends it`() {
        assertEquals(AfterCall.IDLE, afterCall(live = false, wasVideo = true, hungUp = true))
        assertEquals(AfterCall.IDLE, afterCall(live = false, wasVideo = false, hungUp = true))
    }

    @Test
    fun `a call that was live is simply over`() {
        for (video in listOf(true, false)) for (hungUp in listOf(true, false)) {
            assertEquals(AfterCall.IDLE, afterCall(live = true, wasVideo = video, hungUp = hungUp))
        }
    }
}
