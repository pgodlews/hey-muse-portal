package io.github.pgodlews.heymuse

import android.view.KeyEvent
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class RemoteNavigationTest {

    @Test
    fun `menu key opens settings from home`() {
        assertEquals(true, RemoteNavigation.onKey(KeyEvent.KEYCODE_MENU, showSettings = false))
    }

    @Test
    fun `menu key closes settings`() {
        assertEquals(false, RemoteNavigation.onKey(KeyEvent.KEYCODE_MENU, showSettings = true))
    }

    @Test
    fun `settings key toggles settings both ways`() {
        assertEquals(true, RemoteNavigation.onKey(KeyEvent.KEYCODE_SETTINGS, showSettings = false))
        assertEquals(false, RemoteNavigation.onKey(KeyEvent.KEYCODE_SETTINGS, showSettings = true))
    }

    @Test
    fun `d-pad and enter keys are left to focus navigation`() {
        // Arrows, OK/Enter and Back must not toggle Settings: Compose moves focus on arrows
        // and activates the focused control on centre/enter.
        for (keyCode in listOf(
            KeyEvent.KEYCODE_DPAD_UP, KeyEvent.KEYCODE_DPAD_DOWN,
            KeyEvent.KEYCODE_DPAD_LEFT, KeyEvent.KEYCODE_DPAD_RIGHT,
            KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER,
            KeyEvent.KEYCODE_BACK, KeyEvent.KEYCODE_ESCAPE,
        )) {
            assertNull("key $keyCode", RemoteNavigation.onKey(keyCode, showSettings = false))
            assertNull("key $keyCode", RemoteNavigation.onKey(keyCode, showSettings = true))
        }
    }

    @Test
    fun `only menu and settings keys are settings keys`() {
        assertTrue(RemoteNavigation.isSettingsKey(KeyEvent.KEYCODE_MENU))
        assertTrue(RemoteNavigation.isSettingsKey(KeyEvent.KEYCODE_SETTINGS))
        assertFalse(RemoteNavigation.isSettingsKey(KeyEvent.KEYCODE_DPAD_CENTER))
        assertFalse(RemoteNavigation.isSettingsKey(KeyEvent.KEYCODE_UNKNOWN))
    }

    @Test
    fun `show_settings extra opens settings only when true`() {
        assertTrue(RemoteNavigation.opensSettings(true))
        assertFalse(RemoteNavigation.opensSettings(false))
        assertFalse(RemoteNavigation.opensSettings(null))
    }
}
