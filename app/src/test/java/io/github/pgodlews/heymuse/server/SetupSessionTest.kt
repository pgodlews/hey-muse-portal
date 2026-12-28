package io.github.pgodlews.heymuse.server

import io.github.pgodlews.heymuse.server.SetupSession.Answer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SetupSessionTest {
    private var clock = 5_000L
    private val session = SetupSession("secret", lifetimeMs = 1_000) { clock }

    @Test
    fun `the first device with the token keeps the session`() {
        assertEquals(Answer.OK, session.admit("secret", "192.168.1.5"))
        assertEquals(Answer.OTHER_DEVICE, session.admit("secret", "192.168.1.66"))
        assertEquals(Answer.OK, session.admit("secret", "192.168.1.5"))
    }

    @Test
    fun `a wrong or missing token does not claim the session`() {
        assertEquals(Answer.BAD_TOKEN, session.admit("guess", "192.168.1.66"))
        assertEquals(Answer.BAD_TOKEN, session.admit(null, "192.168.1.66"))
        assertEquals(Answer.OK, session.admit("secret", "192.168.1.5"))
    }

    @Test
    fun `it saves once`() {
        session.admit("secret", "192.168.1.5")
        assertTrue(session.finish())
        assertFalse(session.finish())
        assertEquals(Answer.OVER, session.admit("secret", "192.168.1.5"))
    }

    @Test
    fun `it runs out, also for a form that was already open`() {
        assertEquals(Answer.OK, session.admit("secret", "192.168.1.5"))
        clock += 1_000
        assertEquals(Answer.OVER, session.admit("secret", "192.168.1.5"))
        assertFalse(session.finish())
    }
}
