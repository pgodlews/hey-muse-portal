package io.github.pgodlews.heymuse

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.media.AudioAttributes
import android.media.MediaPlayer
import android.os.Handler
import android.util.Log
import java.io.File

/*
 * What Muse shows and plays on the Portal: display.show_image and sound.play. The Go core fetches and
 * checks the files (core/heymuse/media.go); here is when they may start, and the screen and the speaker.
 */

/** A picture Muse has put on the screen. */
class Picture(val bitmap: Bitmap)

/**
 * Why a picture may not take the screen now, for Muse to read, or null. One may during a call, where most
 * pictures are asked for, but not over a ring or a question being recorded. [mayInterrupt] is that
 * function's answer.
 */
internal fun pictureProblem(phase: Phase, inCall: Boolean, ringing: Boolean, mayInterrupt: Boolean): String? = when {
    ringing -> "busy: a timer or an alarm is ringing; try again after it"
    phase == Phase.LISTENING && !inCall -> "busy: somebody is talking to the gadget; try again after that"
    !mayInterrupt -> OCCUPIED
    else -> null
}

/** What becomes of a sound that comes now. */
internal enum class SoundStart { NOW, AFTER_ANSWER, REFUSED }

/** Why a sound may not be played now, for Muse to read, or null. Never while the microphone sends to Muse. */
internal fun soundProblem(
    phase: Phase, inCall: Boolean, ringing: Boolean, playing: Boolean, muted: Boolean, mayInterrupt: Boolean,
): String? = when {
    inCall -> "busy: a call is on, and a sound would be heard as speech; try again after it ends"
    ringing -> "busy: a timer or an alarm is ringing; try again after it"
    phase == Phase.LISTENING -> "busy: somebody is talking to the gadget; try again after that"
    playing -> "busy: another sound is playing; try again after it"
    !mayInterrupt -> OCCUPIED
    muted -> "muted: the gadget's volume is at 0"
    else -> null
}

/** Whether a sound that may be played starts at once, or after what Muse is saying. */
internal fun soundStart(phase: Phase, problem: String?): SoundStart = when {
    problem != null -> SoundStart.REFUSED
    phase == Phase.SPEAKING -> SoundStart.AFTER_ANSWER
    else -> SoundStart.NOW
}

private const val OCCUPIED =
    "busy: the gadget is in use, and nobody there has just asked for this; offer it when they next talk to you"

/** Decodes a picture at 1/[scale]. Null when Android cannot. */
internal fun decodePicture(jpeg: ByteArray, scale: Int): Bitmap? = try {
    BitmapFactory.decodeByteArray(jpeg, 0, jpeg.size, BitmapFactory.Options().apply { inSampleSize = scale })
} catch (e: OutOfMemoryError) {
    Log.w("HeyMuseMedia", "no memory for a picture of ${jpeg.size} bytes at 1/$scale")
    null
}

/**
 * The one sound Muse is playing, out of the speaker like its spoken answers. It waits while an answer is
 * spoken and goes on after it. Everything here is on the main thread but [prepare].
 */
class MuseSound(private val main: Handler, private val onEnd: () -> Unit) {
    private var player: MediaPlayer? = null
    private var file: File? = null

    /** There is a sound, playing or waiting. */
    @Volatile var active = false
        private set

    private val overdue = Runnable { Log.w(TAG, "a sound went on too long"); stop() }

    /** Takes a [prepare]d player over, and starts it unless it has to wait. */
    fun start(p: MediaPlayer, from: File, wait: Boolean) {
        stop()
        player = p
        file = from
        active = true
        p.setOnCompletionListener { if (player === it) { Log.i(TAG, "played Muse's sound"); stop() } }
        p.setOnErrorListener { mp, what, extra -> Log.w(TAG, "a sound failed: $what $extra"); if (player === mp) stop(); true }
        AudioFocus.request(FocusHolder.SOUND)
        if (!wait) resume()
    }

    fun pause() {
        main.removeCallbacks(overdue)
        player?.let { p -> runCatching { if (p.isPlaying) p.pause() } }
    }

    fun resume() {
        val p = player ?: return
        runCatching { p.start() }.onFailure { Log.w(TAG, "a sound did not start", it); stop(); return }
        main.removeCallbacks(overdue)
        main.postDelayed(overdue, MAX_MS)
    }

    /** Ends the sound for good; true when there was one. */
    fun stop(): Boolean {
        val p = player ?: return false
        player = null
        active = false
        main.removeCallbacks(overdue)
        runCatching { p.stop() }
        p.release()
        file?.delete()
        file = null
        AudioFocus.abandon(FocusHolder.SOUND)
        onEnd()
        return true
    }

    companion object {
        private const val TAG = "HeyMuseMedia"
        /** The core cuts a sound at 30 s. */
        private const val MAX_MS = 35_000L

        /** A player ready to start [file], or null when Android cannot play it. Takes a moment. */
        fun prepare(file: File): MediaPlayer? {
            val p = MediaPlayer()
            return runCatching {
                p.setAudioAttributes(
                    AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_MEDIA)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
                        .build()
                )
                p.setDataSource(file.path)
                p.prepare()
                p
            }.onFailure { Log.w(TAG, "a sound could not be prepared", it); p.release() }.getOrNull()
        }
    }
}
