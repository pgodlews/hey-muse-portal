package io.github.pgodlews.heymuse.server

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SetupFormTest {
    private val cloud = listOf("alloy", "ash", "ballad", "coral")

    @Test
    fun `a name with quotes and markup stays inside its attribute`() {
        assertEquals(
            "Kitchen &quot;Portal&quot; &lt;b&gt; &amp; Tom&#39;s",
            SetupForm.escape("Kitchen \"Portal\" <b> & Tom's")
        )
    }

    @Test
    fun `every voice the app offers is listed and the saved one is selected`() {
        val html = SetupForm.voiceOptions("ash", cloud)
        assertTrue(html.contains("<option value=\"ash\" selected>Ash (OpenAI)</option>"))
        assertTrue(html.contains("<option value=\"builtin\">"))
        assertTrue(html.contains("<option value=\"coral\">Coral (Warm &amp; Natural · OpenAI)</option>"))
        assertEquals(1, Regex(" selected>").findAll(html).count())
        assertEquals(5, Regex("<option ").findAll(html).count())
    }

    @Test
    fun `a saved voice the list does not know is kept and selected`() {
        val html = SetupForm.voiceOptions("marin", cloud)
        assertTrue(html.contains("<option value=\"marin\" selected>Marin (OpenAI)</option>"))
        assertFalse(html.contains("value=\"builtin\" selected"))
    }

    @Test
    fun `an empty secret field keeps the saved secret`() {
        assertEquals("saved", SetupForm.keepIfEmpty("", "saved"))
        assertEquals("new", SetupForm.keepIfEmpty("new", "saved"))
    }
}
