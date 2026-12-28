package io.github.pgodlews.heymuse

import android.app.Activity
import android.content.Intent
import android.os.Bundle
import android.util.Log
import android.widget.Toast
import heymuse.Heymuse

/**
 * Takes settings handed over with adb, which beats typing a long token on the Portal, and then opens
 * the app:
 *
 *     adb shell am start -n io.github.pgodlews.heymuse/.AdbSetupActivity --es sdk_token mgst_...
 *
 * and likewise speech_key, voice, speech_base, speech_model, speech_style and display_name.
 *
 * `--es import_pairing` takes a whole muse.json in base64, see [Assistant.importPairing].
 *
 * A debug build also takes `--ez probe_voice true` (with `--ez probe_call true` to ask about a call as
 * well), see [Assistant.probeVoice], and `--ez sync_avatar true`, see [Assistant.syncAvatar].
 *
 * The manifest asks its caller for android.permission.DUMP. The adb shell holds it and an ordinary
 * app cannot get it, so no other app on the Portal can use these. Do not act on the extras of the
 * intent of an activity without that permission. It has no screen of its own.
 */
class AdbSetupActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        takeSettings(intent)
        // Before MainActivity starts the core, which reads the pairing.
        if (intent.hasExtra("import_pairing")) {
            Assistant.importPairing(applicationContext, intent.getStringExtra("import_pairing") ?: "")?.let { tell(it) }
        }
        if (BuildConfig.DEBUG) runDebugActions(intent)
        startActivity(Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        finish()
    }

    private fun takeSettings(intent: Intent) {
        val given = SETTINGS.mapNotNull { name -> intent.getStringExtra(name)?.let { name to it } }.toMap()
        if (given.isEmpty()) return
        val s = Settings(this)
        given["sdk_token"]?.let { s.sdkToken = it }
        given["voice"]?.let { s.voice = it }
        given["speech_model"]?.let { s.speechModel = it }
        given["speech_style"]?.let { s.speechStyle = it }
        given["display_name"]?.let { s.displayName = it }
        if ("speech_base" in given || "speech_key" in given) {
            val problem = given["speech_base"]?.let { Heymuse.speechBaseProblem(it) } ?: ""
            if (problem.isNotEmpty()) {
                // The key that came with it is for that server, so neither is kept.
                tell("speech_base and speech_key were not saved. $problem")
            } else if (s.saveSpeech(given["speech_base"], given["speech_key"])) {
                tell("The speech endpoint changed, so the saved speech key was removed. Send speech_key as well.")
            }
        }
        Log.i(TAG, "settings sent over adb: ${given.keys.joinToString()}")
        // Nothing to do when the app is not running yet: it reads them as it starts.
        Assistant.settingsChanged()
    }

    private fun runDebugActions(intent: Intent) {
        val probe = intent.getBooleanExtra("probe_voice", false)
        val avatar = intent.getBooleanExtra("sync_avatar", false)
        if (!probe && !avatar) return
        // Both need the core, which MainActivity would only start later: started here as it does.
        MuseService.start(this)
        Assistant.start(applicationContext)
        if (probe) Assistant.probeVoice(call = intent.getBooleanExtra("probe_call", false))
        if (avatar) Assistant.syncAvatar()
    }

    private fun tell(text: String) {
        Log.w(TAG, text)
        Toast.makeText(applicationContext, text, Toast.LENGTH_LONG).show()
    }

    companion object {
        private const val TAG = "HeyMuse"
        val SETTINGS = listOf("sdk_token", "speech_key", "voice", "speech_base", "speech_model", "speech_style", "display_name")
        /** What a debug build can be asked to do. */
        val DEBUG_ACTIONS = listOf("probe_voice", "sync_avatar")
    }
}
