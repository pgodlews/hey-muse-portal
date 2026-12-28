package io.github.pgodlews.heymuse

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.Settings as AndroidSettings
import android.util.Log
import android.view.KeyEvent
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.lifecycle.lifecycleScope
import kotlinx.coroutines.launch
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.Color

/**
 * The one screen: Muse's face, and behind the gear, the settings. Opening it starts the service,
 * which goes on listening after the screen is gone.
 *
 * Settings can also be handed over with adb, which beats typing a long token on the Portal:
 *
 *     adb shell am start -n io.github.pgodlews.heymuse/.MainActivity --es sdk_token mgst_...
 *
 * and likewise speech_key, voice, speech_base, speech_model, speech_style and display_name.
 *
 * On a Portal TV there is no touchscreen, so Settings can also be opened straight over adb with
 * `--ez show_settings true`, or from the remote itself: the Menu key toggles Settings, and the
 * arrow keys move between controls. See [RemoteNavigation].
 */
class MainActivity : ComponentActivity() {
    private var showSettings by mutableStateOf(false)
    private var avatar by mutableStateOf<Avatar?>(null)

    private var dismissRunnable: Runnable? = null
    private val handler = Handler(Looper.getMainLooper())

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        volumeControlStream = AudioManager.STREAM_MUSIC

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
            setShowWhenLocked(true)
            setTurnScreenOn(true)
        }
        @Suppress("DEPRECATION")
        window.addFlags(
            WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or
            WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON or
            WindowManager.LayoutParams.FLAG_DISMISS_KEYGUARD
        )

        MuseService.start(this)
        // The service starts the assistant on its own thread of events; the screen needs its settings now.
        Assistant.start(applicationContext)
        takeExtras(intent)
        askForMicrophone()
        avatar = Avatar.load(this)

        lifecycleScope.launch {
            var prevPhase = Phase.IDLE
            Assistant.state.collect { s ->
                if (s.ringing != null) {
                    cancelAutoDismiss()
                } else if (s.phase == Phase.IDLE) {
                    if (prevPhase == Phase.SPEAKING || prevPhase == Phase.LISTENING) {
                        scheduleAutoDismiss()
                    }
                } else {
                    cancelAutoDismiss()
                }
                prevPhase = s.phase
            }
        }

        setContent {
            MaterialTheme(colorScheme = darkColorScheme(
                primary = Accent,
                background = Night,
                surface = Panel,
                surfaceVariant = PanelHigh,
                onSurface = Ink,
                onSurfaceVariant = InkMuted,
            )) {
                val state by Assistant.state.collectAsState()
                if (showSettings) {
                    BackHandler { closeSettings() }
                    SettingsScreen(
                        state = state,
                        settings = Assistant.settings,
                        avatarLoaded = avatar != null,
                        avatarPath = Avatar.dir(this)?.absolutePath ?: "",
                        canOverlay = AndroidSettings.canDrawOverlays(this),
                        onAllowOverlay = ::askForOverlay,
                        onKeepScreenOn = ::applyKeepScreenOn,
                        onClose = { closeSettings() },
                    )
                } else {
                    val myMuse = remember(state.avatarVersion, Assistant.settings.myMuse) {
                        if (Assistant.settings.myMuse) MyMuseAssets.load(java.io.File(filesDir, "avatar")) else null
                    }
                    HomeScreen(
                        state = state,
                        avatar = avatar,
                        myMuse = myMuse,
                        captions = Assistant.settings.captions,
                        wakeWord = Assistant.settings.wakeWord,
                        onSettings = {
                            cancelAutoDismiss()
                            showSettings = true
                        }
                    )
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        takeExtras(intent)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
            setTurnScreenOn(true)
        }
    }

    /**
     * The remote's Menu (or Settings) key toggles Settings, so a Portal TV owner who cannot tap
     * the gear can still reach it. Arrow and centre keys are left to Compose focus navigation.
     */
    override fun onKeyDown(keyCode: Int, event: KeyEvent?): Boolean {
        val next = RemoteNavigation.onKey(keyCode, showSettings)
        if (next != null) {
            if (next) {
                showSettings = true
                cancelAutoDismiss()
            } else {
                closeSettings()
            }
            return true
        }
        return super.onKeyDown(keyCode, event)
    }

    private fun closeSettings() {
        showSettings = false
        avatar = Avatar.load(this)
        scheduleAutoDismiss()
    }

    override fun onResume() {
        super.onResume()
        Assistant.visible = true
        applyKeepScreenOn()
    }

    override fun onPause() {
        cancelAutoDismiss()
        Assistant.visible = false
        super.onPause()
    }

    override fun onUserInteraction() {
        super.onUserInteraction()
        cancelAutoDismiss()
        if (!showSettings && Assistant.state.value.phase == Phase.IDLE && Assistant.state.value.ringing == null) {
            scheduleAutoDismiss()
        }
    }

    private fun scheduleAutoDismiss() {
        cancelAutoDismiss()
        if (showSettings) return
        dismissRunnable = Runnable {
            val current = Assistant.state.value
            if (!showSettings && current.phase == Phase.IDLE && current.ringing == null) {
                Log.i("HeyMuse", "Inactivity timeout (10s) reached; moving to background")
                moveTaskToBack(true)
            }
        }
        handler.postDelayed(dismissRunnable!!, AUTO_DISMISS_DELAY_MS)
    }

    private fun cancelAutoDismiss() {
        dismissRunnable?.let {
            handler.removeCallbacks(it)
            dismissRunnable = null
        }
    }

    private fun applyKeepScreenOn() {
        if (Assistant.settings.keepScreenOn) window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        else window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
    }

    private fun takeExtras(intent: Intent?) {
        val extras = intent?.extras ?: return
        if (BuildConfig.DEBUG && extras.containsKey("probe_voice")) {
            Assistant.probeVoice(call = extras.getBoolean("probe_call", false))
        }
        if (BuildConfig.DEBUG && extras.containsKey("sync_avatar")) Assistant.syncAvatar()
        val s = Assistant.settings
        var changed = false
        extras.getString("sdk_token")?.let { s.sdkToken = it; changed = true }
        extras.getString("speech_key")?.let { s.speechKey = it; changed = true }
        extras.getString("voice")?.let { s.voice = it; changed = true }
        extras.getString("speech_base")?.let { s.speechBase = it; changed = true }
        extras.getString("speech_model")?.let { s.speechModel = it; changed = true }
        extras.getString("speech_style")?.let { s.speechStyle = it; changed = true }
        extras.getString("display_name")?.let { s.displayName = it; changed = true }
        // `--ez show_settings true`: open Settings directly, for a Portal TV remote with no
        // touchscreen to tap the gear with. takeExtras runs on create and on new intents
        // (the activity is singleTop), so this works cold and while already running.
        val showExtra = if (extras.containsKey(RemoteNavigation.EXTRA_SHOW_SETTINGS)) {
            extras.getBoolean(RemoteNavigation.EXTRA_SHOW_SETTINGS, false)
        } else null
        if (RemoteNavigation.opensSettings(showExtra)) {
            showSettings = true
            cancelAutoDismiss()
        }
        if (changed) {
            Log.i("HeyMuse", "settings taken from the intent")
            Assistant.settingsChanged()
        }
    }

    private fun askForMicrophone() {
        if (checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(arrayOf(Manifest.permission.RECORD_AUDIO), 1)
        }
    }

    private fun askForOverlay() {
        runCatching {
            startActivity(Intent(AndroidSettings.ACTION_MANAGE_OVERLAY_PERMISSION, Uri.parse("package:$packageName")))
        }
    }

    companion object {
        const val AUTO_DISMISS_DELAY_MS = 10_000L
    }
}

val Night = Color(0xFF120F1F)
val Panel = Color(0xFF17152A)
val PanelHigh = Color(0xFF221F3B)
val Edge = Color(0xFF2E2A4D)
val Accent = Color(0xFFB9A4FF)
val AccentWarm = Color(0xFFFF9E80)
val Ink = Color(0xFFF2F0FA)
val InkMuted = Color(0xFF9D98B8)
/** Secondary text that still reads from across the room (4.5:1 on Night). */
val InkSoft = Color(0xFFB9B2D6)
/** A translucent fill for pills, cards and quiet buttons. */
val Glass = Color(0x14FFFFFF)
val Good = Color(0xFF7DE2A6)
val Hangup = Color(0xFFFF8A6B)
val Warning = Color(0xFFFFC46B)
