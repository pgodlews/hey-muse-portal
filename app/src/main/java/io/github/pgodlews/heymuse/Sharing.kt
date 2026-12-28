package io.github.pgodlews.heymuse

import android.content.Context
import android.media.AudioManager

/*
 * How Hey Muse shares the Portal with other apps that play sound or video (an AirPlay receiver, a
 * radio): through Android's audio focus and media stream, so it works with any app and needs none.
 */

/** What Muse needs the room to itself for. */
enum class FocusHolder {
    /** A question, its answer, or a call. */
    TURN,
    /** A timer or an alarm going off. */
    RING,
    /** A sound Muse plays. */
    SOUND,
}

/**
 * Who needs audio focus. The app asks Android for it once, for the first of them, and gives it back
 * after the last, so a ring that stops during a call does not bring the music back into the call.
 */
internal class FocusHolders {
    private val holders = mutableSetOf<FocusHolder>()
    private var granted = false
    private var retakes = 0

    /** Takes note of [who]; true when Android has to be asked. */
    fun hold(who: FocusHolder): Boolean {
        holders += who
        return !granted
    }

    fun asked(granted: Boolean) {
        this.granted = granted
    }

    /** True when nobody needs the focus any more and it has to be given back. */
    fun release(who: FocusHolder): Boolean {
        holders -= who
        if (holders.isNotEmpty()) return false
        retakes = 0
        return granted.also { granted = false }
    }

    /**
     * Another app has taken the focus for good, as a player does when it starts; true when to ask for it
     * again. Somebody talking to Muse, or a ring, goes before music that starts in the middle of it, and
     * asking again makes that player wait its turn. An app that insists gets its way after [MAX_RETAKES].
     */
    fun lost(): Boolean {
        granted = false
        return holders.isNotEmpty() && retakes++ < MAX_RETAKES
    }

    companion object {
        const val MAX_RETAKES = 3
    }
}

/** Whether another app is playing. Only means that while Hey Muse itself is not playing anything. */
internal fun otherMediaPlaying(context: Context): Boolean =
    context.getSystemService(AudioManager::class.java)?.isMusicActive == true

/**
 * Whether Muse may start a sound, or put something on the screen, now. What somebody just asked for
 * always may; what Muse sends by itself waits while another app is playing ([otherMedia]).
 */
internal fun mayInterrupt(askedFor: Boolean, otherMedia: Boolean): Boolean = askedFor || !otherMedia
