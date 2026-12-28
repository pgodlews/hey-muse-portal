package io.github.pgodlews.heymuse

import java.net.URI

/** The cloud speech server and the key it gets. An empty [base] is OpenAI's. */
internal data class SpeechEndpoint(val base: String, val key: String) {
    /**
     * What to save once somebody has given a new address, a new key or both; null is not given. A
     * saved key belongs to the server it was entered for, so a new address on another server comes
     * with its own key or leaves none.
     */
    fun with(newBase: String?, newKey: String?): SpeechEndpoint {
        val b = newBase?.trim() ?: base
        val k = newKey?.trim() ?: if (sameServer(base, b)) key else ""
        return SpeechEndpoint(b, k)
    }

    companion object {
        /** What an empty address means (core/speech's DefaultBase). */
        const val DEFAULT_BASE = "https://api.openai.com/v1"

        /** Whether two addresses are the same scheme, host and port. The path may differ. */
        fun sameServer(a: String, b: String): Boolean {
            val x = a.trim().ifEmpty { DEFAULT_BASE }
            val y = b.trim().ifEmpty { DEFAULT_BASE }
            if (x == y) return true
            val server = server(x) ?: return false
            return server == server(y)
        }

        /** Null for anything that is not a plain http(s) address: that is never the same server. */
        private fun server(base: String): String? {
            val u = runCatching { URI(base) }.getOrNull() ?: return null
            val scheme = u.scheme?.lowercase() ?: return null
            val host = u.host?.lowercase() ?: return null
            if (u.rawUserInfo != null) return null
            val port = if (u.port != -1) u.port else when (scheme) {
                "https" -> 443
                "http" -> 80
                else -> return null
            }
            return "$scheme://$host:$port"
        }
    }
}
