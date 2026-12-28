package io.github.pgodlews.heymuse.server

/**
 * Who may use one phone setup, and for how long. The page is plain HTTP, so its [token] can be read
 * off the Wi-Fi by others. That is why it works only for the first device that shows it, only until
 * the settings are saved once, and only for [lifetimeMs]. [now] is a clock in milliseconds.
 */
internal class SetupSession(val token: String, private val lifetimeMs: Long, private val now: () -> Long) {
    enum class Answer { OK, BAD_TOKEN, OTHER_DEVICE, OVER }

    private val startedAt = now()
    private var phone: String? = null
    private var over = false

    /** Whether a request with [token] from [address] may go on. The first good one claims the session. */
    @Synchronized
    fun admit(token: String?, address: String): Answer {
        if (token != this.token) return Answer.BAD_TOKEN
        if (over || now() - startedAt >= lifetimeMs) return Answer.OVER
        if (phone == null) phone = address
        return if (phone == address) Answer.OK else Answer.OTHER_DEVICE
    }

    /** Ends the session. True for the one caller that ended it, who may then save. */
    @Synchronized
    fun finish(): Boolean {
        if (over || now() - startedAt >= lifetimeMs) return false
        over = true
        return true
    }
}
