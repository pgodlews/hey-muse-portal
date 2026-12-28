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
 * Any app can start this activity, so in every build it takes nothing from its intent but the wish to
 * be opened. What adb can set or start goes to [AdbSetupActivity].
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
        noteIgnoredExtras(intent)
        askForMicrophone()
        avatar = Avatar.load(this)

        lifecycleScope.launch {
            var wasResting = true
            Assistant.state.collect { s ->
                val resting = s.resting
                if (resting != wasResting) {
                    if (resting) scheduleAutoDismiss() else cancelAutoDismiss()
                    applyKeepScreenOn(resting)
                }
                wasResting = resting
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
                    BackHandler {
                        showSettings = false
                        avatar = Avatar.load(this)
                        scheduleAutoDismiss()
                    }
                    SettingsScreen(
                        state = state,
                        settings = Assistant.settings,
                        avatarLoaded = avatar != null,
                        avatarPath = Avatar.dir(this)?.absolutePath ?: "",
                        canOverlay = AndroidSettings.canDrawOverlays(this),
                        onAllowOverlay = ::askForOverlay,
                        onKeepScreenOn = ::applyKeepScreenOn,
                        onClose = {
                            showSettings = false
                            avatar = Avatar.load(this)
                            scheduleAutoDismiss()
                        },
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
                state.picture?.let {
                    BackHandler { Assistant.dismissPicture() }
                    PictureScreen(it)
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        noteIgnoredExtras(intent)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
            setTurnScreenOn(true)
        }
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

    override fun onStop() {
        // Somebody went elsewhere: a picture that has not had its time is not there when they come back.
        if (!isChangingConfigurations) Assistant.dismissPicture()
        super.onStop()
    }

    override fun onUserInteraction() {
        super.onUserInteraction()
        cancelAutoDismiss()
        if (!showSettings && Assistant.state.value.resting) {
            Assistant.coversMedia = false // Somebody is using this screen now.
            scheduleAutoDismiss()
        }
    }

    private fun scheduleAutoDismiss() {
        cancelAutoDismiss()
        if (showSettings) return
        dismissRunnable = Runnable {
            if (!showSettings && Assistant.state.value.resting) {
                Log.i("HeyMuse", "nothing going on; moving to the background")
                Assistant.coversMedia = false
                moveTaskToBack(true)
            }
        }
        handler.postDelayed(dismissRunnable!!, dismissDelayMs(Assistant.coversMedia))
    }

    private fun cancelAutoDismiss() {
        dismissRunnable?.let {
            handler.removeCallbacks(it)
            dismissRunnable = null
        }
    }

    /** The screen saver stays away from a turn, a call and a ring, whatever the setting. */
    private fun applyKeepScreenOn(resting: Boolean = Assistant.state.value.resting) {
        if (Assistant.settings.keepScreenOn || !resting) window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        else window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
    }

    /** Only a line in the log, for someone still using the adb command of an earlier version. */
    private fun noteIgnoredExtras(intent: Intent?) {
        val extras = intent?.extras ?: return
        if ((AdbSetupActivity.SETTINGS + AdbSetupActivity.DEBUG_ACTIONS).any { extras.containsKey(it) }) {
            Log.w("HeyMuse", "extras in the intent ignored; over adb, send them to .AdbSetupActivity")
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
