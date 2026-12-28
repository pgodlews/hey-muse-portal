package io.github.pgodlews.heymuse.server

/** The parts of the phone setup page that depend on what is saved on the Portal. */
internal object SetupForm {
    const val BUILT_IN = "builtin"

    private val descriptions = mapOf(
        "coral" to "Warm & Natural",
        "alloy" to "Balanced",
        "echo" to "Smooth",
        "fable" to "British Accent",
        "onyx" to "Deep",
        "nova" to "Energetic",
        "shimmer" to "Clear",
        "sage" to "Gentle",
        "verse" to "Dynamic",
    )

    /** Escapes text for HTML, including inside a quoted attribute. */
    fun escape(text: String): String = buildString(text.length) {
        for (c in text) {
            when (c) {
                '&' -> append("&amp;")
                '<' -> append("&lt;")
                '>' -> append("&gt;")
                '"' -> append("&quot;")
                '\'' -> append("&#39;")
                else -> append(c)
            }
        }
    }

    /**
     * The voice list: the built-in voice, then the cloud voices the app itself offers. The saved
     * voice is always in the list and selected, so saving the form without touching it keeps it.
     */
    fun voiceOptions(current: String, cloudVoices: List<String>): String {
        val voices = (listOf(BUILT_IN) + cloudVoices + current).filter { it.isNotBlank() }.distinct()
        return voices.joinToString("\n") { voice ->
            val label = when {
                voice == BUILT_IN -> "Built-in Voice (SVOX Pico · offline)"
                else -> {
                    val name = voice.replaceFirstChar { it.uppercase() }
                    descriptions[voice]?.let { "$name ($it · OpenAI)" } ?: "$name (OpenAI)"
                }
            }
            val selected = if (voice == current) " selected" else ""
            "<option value=\"${escape(voice)}\"$selected>${escape(label)}</option>"
        }
    }

    /** A secret is never shown on the page, so an empty field means "keep what is saved". */
    fun keepIfEmpty(sent: String, saved: String): String = sent.ifEmpty { saved }
}
