package io.github.pgodlews.heymuse

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SpeechEndpointTest {
    private val saved = SpeechEndpoint("", "sk-saved")

    @Test
    fun `a new server never gets the saved key`() {
        assertEquals(SpeechEndpoint("https://other.example/v1", ""), saved.with("https://other.example/v1", null))
    }

    @Test
    fun `a new server takes the key given with it`() {
        assertEquals(SpeechEndpoint("https://other.example/v1", "k2"), saved.with(" https://other.example/v1 ", " k2 "))
    }

    @Test
    fun `going back to the default is a change of server too`() {
        assertEquals("", SpeechEndpoint("https://other.example/v1", "k2").with("", null).key)
    }

    @Test
    fun `the key stays while the server does`() {
        assertEquals("sk-saved", saved.with(null, null).key)
        assertEquals("sk-saved", saved.with("https://api.openai.com/v1/", null).key)
        assertEquals("sk-saved", saved.with("https://API.openai.com:443/v2", null).key)
    }

    @Test
    fun `an empty key given on purpose clears it`() {
        assertEquals("", saved.with(null, "").key)
    }

    @Test
    fun `look-alikes and downgrades are other servers`() {
        val base = "https://api.openai.com/v1"
        for (other in listOf(
            "http://api.openai.com/v1",
            "https://api.openai.com:8443/v1",
            "https://api.openai.com@evil.example/v1",
            "https://api.openai.com.evil.example/v1",
            "https://user@api.openai.com/v1",
            "https://evil.example\\@api.openai.com/v1",
            "api.openai.com/v1",
        )) assertFalse(other, SpeechEndpoint.sameServer(base, other))
        assertTrue(SpeechEndpoint.sameServer("not an address", "not an address"))
    }
}
