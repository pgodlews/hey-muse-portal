package io.github.pgodlews.heymuse

import android.view.KeyEvent

/**
 * Remote-control keys and the Settings deep link, decided without any view or Android runtime so
 * the choices can be unit-tested (`app/src/test`).
 *
 * A Portal TV has no touchscreen to fall back on: the owner reaches Settings with the remote's
 * Menu (or Settings) key, or from a computer with
 * `adb shell am start -n io.github.pgodlews.heymuse/.MainActivity --ez show_settings true`.
 * Arrow keys themselves are not decided here: Compose focus movement handles them once a screen
 * gives its first control focus (see HomeScreen and SettingsScreen).
 */
object RemoteNavigation {
    /** Boolean intent extra that opens Settings on launch or on a new intent. */
    const val EXTRA_SHOW_SETTINGS = "show_settings"

    fun isSettingsKey(keyCode: Int): Boolean =
        keyCode == KeyEvent.KEYCODE_MENU || keyCode == KeyEvent.KEYCODE_SETTINGS

    /** The new `showSettings` value after a key press, or null when the key is not ours. */
    fun onKey(keyCode: Int, showSettings: Boolean): Boolean? =
        if (isSettingsKey(keyCode)) !showSettings else null

    /** Whether an intent's `show_settings` extra asks for Settings. Absent or false does not. */
    fun opensSettings(extra: Boolean?): Boolean = extra == true
}
