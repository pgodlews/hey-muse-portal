package io.github.pgodlews.heymuse

/** What to do once the core says a call is over. */
internal enum class AfterCall {
    /** Nothing more: back to waiting. */
    IDLE,
    /** The video call never started: ask for a voice-only call. */
    VOICE_CALL,
    /** No call of any kind: ask the old way, with a voice note. */
    VOICE_NOTE,
}

/**
 * [live] is whether the call was ever ready, [wasVideo] whether it was a video call, and [hungUp]
 * whether the person (or the idle limit) ended it here. A call that was live or that was hung up
 * here is over. Otherwise it failed to start, and each kind falls back one step and never to itself:
 * video to a voice-only call, a voice-only call to a voice note.
 */
internal fun afterCall(live: Boolean, wasVideo: Boolean, hungUp: Boolean): AfterCall = when {
    live || hungUp -> AfterCall.IDLE
    wasVideo -> AfterCall.VOICE_CALL
    else -> AfterCall.VOICE_NOTE
}
