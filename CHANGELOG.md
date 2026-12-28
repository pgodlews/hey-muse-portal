# Changes

There are no numbered releases yet: builds come from the Actions tab, as the
[README](README.md#install) says. This file says what each update to `muse` changed.

## 28 December 2026

A review of the whole app, and the changes Meta made to its Muse service and SDK since November.
Calls work again as they did, the settings can no longer be changed by another app on the Portal,
and Muse can show a picture and play a sound.

### Upgrading

`adb install -r -g hey-muse.apk` keeps the settings and the pairing. Builds from the Actions tab
are signed with a different key each time, so if adb answers `INSTALL_FAILED_UPDATE_INCOMPATIBLE`,
uninstall first, then install, set up and pair again.

What you have to do differently:

- **Settings over adb go to `.AdbSetupActivity`**, not `.MainActivity`:
  `adb shell am start -n io.github.pgodlews.heymuse/.AdbSetupActivity --es sdk_token …`
- **A pairing made on a computer** is sent with `--es import_pairing`, as
  [AGENTS.md](AGENTS.md#pairing-without-the-portals-bluetooth) shows. A `muse.json` pushed to the
  Portal is no longer read; delete one you left there.
- **A speech endpoint must be `https://`**, unless it is on your own network (an IP address, a
  `.local` name or a name without dots). Enter the endpoint first, then its key.

### New

- **Pictures and sounds.** Muse can show a picture on the Portal and play a short sound there
  (`display.show_image` and `sound.play`, as the SDK's gadgets have them). A picture stays until its
  time is up, a tap, a new question or a ring. A sound waits for an answer to end and stops on a tap.
- **"Asleep".** Meta now suspends a Muse that has been idle. The home screen says so, and says what
  wakes it. The app also asks Meta's API to wake it, as the SDK does; today the API refuses that to a
  device like this one, so in practice opening the Muse app on your phone is what wakes it.
- **Longer questions.** A question asked without a call may run a little over a minute. It used to be
  refused after 19 seconds, once it had all been heard.
- **The Portal's time zone** goes with a voice call, so Muse can know what time it is where you are.

### Following Meta's SDK

- **Muse hears the first words of a call** and may answer at length. Calls no longer present the
  Portal as a wearable, for which Muse drops speech it takes as meant for somebody else.
- **New addresses.** The device's commands and your Muse's avatar moved to the SDK's Gadget API. The
  avatar is fetched once more after the upgrade.
- **The pairing survives a bad connection.** A token refresh whose answer is lost was repeated soon
  after, which can end the pairing. The app now waits. If Muse cannot be reached for some minutes
  after a break, that is the app waiting on purpose.
- **Clearer reasons.** A connection that is refused now says with which HTTP status, on the screen
  and in the log.

### Security

- **Any app on the Portal could replace the SDK token, the speech key and the speech address** by
  starting the app with extras. Only the adb shell can now. The debug builds' test actions are
  closed the same way.
- **A saved speech key is never sent to a server it was not entered for.** Changing the speech
  address to another server removes the key.
- **An `http://` speech endpoint on the internet is not used any more.** It sent the key and the
  words of every answer in clear text. The home screen shows **Cloud voice refused**.
- **The phone setup link** works for one phone, one save and ten minutes, and ends when you close the
  code or leave the app. Its page says that it is not encrypted. Requests to it are limited in size
  and number.
- **A `muse.json` on the Portal's storage is no longer read.** A pairing made on a computer now
  comes over adb itself, which only the adb shell can send.
- **The Muse tokens do not follow a redirect** to another address.

### Fixed

- A video call that cannot start falls back to a voice call once, instead of trying over and over.
- Ending a call while it is still connecting ends it.
- Muse's goodbye hangs up the call it was said in, not one you started meanwhile.
- The screen could go on saying Muse was speaking after it had finished.
- Saving the phone setup form does not erase a speech key or an option you did not touch, and a
  device name with accented letters is saved.
- The end of an answer you cut off is not spoken as part of the next one.
- Two questions at once no longer leave one that cannot be cancelled.

### Sharing the Portal with other apps

Written with [Wormhole Display](https://github.com/pgodlews/wormhole-display) in mind, and done with
Android's ordinary means, so it holds for any player.

- "Hey Muse" or a timer coming to the front no longer ends what another app was showing, and Muse
  steps back afterwards: after three seconds when it covers something that plays, ten otherwise.
- Muse holds the audio focus for as long as a call, an answer, a ring or a sound needs it, and gives
  it back after.
- While another app plays, the wake word is no easier to trigger than **Normal**, and a call it
  started ends after ten seconds in which nobody spoke.

### Under the hood

- CI runs `go vet`, the Go tests with the race detector, the app's unit tests and lint. Its actions
  are pinned to commits, and the signing secrets go only to the steps that sign.
- New tests: the Noise handshake against a published test vector, what a session does with a
  changed message, the setup server, the token refresh and the wake call.

### How this was tested

On a Portal+ (Gen 2, Android 10) with a live Muse account in the UK, 28 December 2026:

- A voice call, heard and answered from its first word; a video call; a 24-second question.
- A picture shown for ten seconds, also during a call; a three-second sound.
- The token refresh an hour after connecting, and reconnecting after the service closed the stream.
- The wake call against Meta's API, which answered 401.
- A video call while an AirPlay sender mirrored to Wormhole Display: neither ended the other.
- The phone setup page: refused without its token and from a second device, shows no saved secret,
  gone when the code is closed.

Not tried on a device: saving the phone setup form and importing a pairing with this build (unit
tests only), a lost answer to a token refresh (a fake server only), a Muse that stays suspended, the
wake word over another app's sound, and Portal Go, Mini and TV.

### Known limits

- Pairing accepts whatever API address the Muse app sends; it is not held to Meta's hosts.
- The setup page is plain HTTP. Use it only on a network where you trust everyone.
