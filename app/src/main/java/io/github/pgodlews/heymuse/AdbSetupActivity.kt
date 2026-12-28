package io.github.pgodlews.heymuse

import android.app.Activity
import android.content.Intent
import android.os.Bundle
import android.util.Log
import android.widget.Toast

/**
 * Takes settings handed over with adb, which beats typing a long token on the Portal, and then opens
 * the app:
 *
 *     adb shell am start -n io.github.pgodlews.heymuse/.AdbSetupActivity --es sdk_token mgst_...
 *
 * and likewise speech_key, voice, speech_base, speech_model, speech_style and display_name.
 *
 * With `--ez import_pairing true` it also takes a muse.json pushed to the app's external files, see
 * [Assistant.importPairing].
 *
 * The manifest asks its caller for android.permission.DUMP. The adb shell holds it and an ordinary
 * app cannot get it, so no other app on the Portal can change these. Do not take settings from the
 * intent of an activity without that permission. It has no screen of its own.
 */
class AdbSetupActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        takeSettings(intent)
        // Before MainActivity starts the core, which reads the pairing.
        if (intent.getBooleanExtra("import_pairing", false)) Assistant.importPairing(applicationContext)?.let { tell(it) }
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
            if (s.saveSpeech(given["speech_base"], given["speech_key"])) {
                tell("The speech endpoint changed, so the saved speech key was removed. Send speech_key as well.")
            }
        }
        Log.i(TAG, "settings taken over adb: ${given.keys.joinToString()}")
        // Nothing to do when the app is not running yet: it reads them as it starts.
        Assistant.settingsChanged()
    }

    private fun tell(text: String) {
        Log.w(TAG, text)
        Toast.makeText(applicationContext, text, Toast.LENGTH_LONG).show()
    }

    companion object {
        private const val TAG = "HeyMuse"
        val SETTINGS = listOf("sdk_token", "speech_key", "voice", "speech_base", "speech_model", "speech_style", "display_name")
    }
}
