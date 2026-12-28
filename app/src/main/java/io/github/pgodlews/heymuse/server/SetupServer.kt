package io.github.pgodlews.heymuse.server

import android.content.Context
import android.os.SystemClock
import android.util.Log
import heymuse.Heymuse
import io.github.pgodlews.heymuse.Assistant
import io.github.pgodlews.heymuse.Settings
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import org.json.JSONObject
import java.io.BufferedInputStream
import java.io.OutputStream
import java.net.ServerSocket
import java.net.Socket
import java.util.UUID
import java.util.concurrent.atomic.AtomicInteger

class SetupServer(
    private val context: Context,
    private val settings: Settings,
    private val onConfigSaved: (() -> Unit)? = null
) {
    companion object {
        private const val TAG = "HeyMuseSetupServer"
        private const val SCAN_AGAIN = "Open Set from phone on the Portal again and scan the new code."
        const val DEFAULT_PORT = 8080
        // One phone browser needs a few connections; more than this is not a setup.
        private const val MAX_CLIENTS = 8
        /** Long enough to fetch a token from gadgets.muse.ai, and no longer: as long as pairing. */
        private const val LIFETIME_MS = 10 * 60_000L
    }

    private val scope = CoroutineScope(Dispatchers.IO + Job())
    private var serverSocket: ServerSocket? = null
    private var serverJob: Job? = null
    private var timeoutJob: Job? = null
    private val activeClients = AtomicInteger(0)

    private val session = SetupSession(UUID.randomUUID().toString(), LIFETIME_MS) { SystemClock.elapsedRealtime() }
    private var actualPort: Int = DEFAULT_PORT

    private val _statusText = MutableStateFlow("Waiting for scan...")
    val statusText: StateFlow<String> = _statusText

    private val _isConfigSaved = MutableStateFlow(false)
    val isConfigSaved: StateFlow<Boolean> = _isConfigSaved

    private val _isStopped = MutableStateFlow(false)
    /** The server is gone: the dialog closed, or the time ran out. */
    val isStopped: StateFlow<Boolean> = _isStopped

    fun getUrl(): String? {
        val ip = NetworkUtils.getLocalIpAddress(context) ?: return null
        return "http://$ip:$actualPort/?token=${session.token}"
    }

    fun start(): Boolean {
        try {
            var ss: ServerSocket? = null
            for (p in DEFAULT_PORT..DEFAULT_PORT + 10) {
                try {
                    ss = ServerSocket(p)
                    actualPort = p
                    break
                } catch (_: Exception) {
                }
            }

            if (ss == null) {
                Log.e(TAG, "Failed to bind any port from $DEFAULT_PORT to ${DEFAULT_PORT + 10}")
                return false
            }

            serverSocket = ss
            Log.i(TAG, "SetupServer started on port $actualPort")

            timeoutJob = scope.launch {
                delay(LIFETIME_MS)
                Log.i(TAG, "nobody finished the setup in time")
                stop()
            }
            serverJob = scope.launch {
                while (isActive) {
                    try {
                        val client = ss.accept()
                        if (activeClients.incrementAndGet() > MAX_CLIENTS) {
                            activeClients.decrementAndGet()
                            try { client.close() } catch (_: Exception) {}
                            continue
                        }
                        scope.launch {
                            try {
                                handleClient(client)
                            } finally {
                                activeClients.decrementAndGet()
                            }
                        }
                    } catch (e: Exception) {
                        if (!ss.isClosed) {
                            Log.w(TAG, "Socket accept error: ${e.message}")
                        }
                        break
                    }
                }
            }
            return true
        } catch (e: Exception) {
            Log.e(TAG, "Failed to start server", e)
            return false
        }
    }

    fun stop() {
        session.finish()
        timeoutJob?.cancel()
        try {
            serverJob?.cancel()
            serverSocket?.close()
        } catch (e: Exception) {
            Log.w(TAG, "Error closing server socket: ${e.message}")
        } finally {
            serverSocket = null
            _isStopped.value = true
            Log.i(TAG, "SetupServer stopped")
        }
    }

    private fun handleClient(socket: Socket) {
        try {
            socket.soTimeout = 10000
            // The request arrives before the token can be checked, so its size and duration are bounded.
            val input = BufferedInputStream(socket.getInputStream())
            val out = socket.getOutputStream()
            val deadline = System.nanoTime() + HttpRequestReader.MAX_REQUEST_NANOS

            val head = HttpRequestReader.readHead(input, deadline) ?: return
            val method = head.method
            val path = head.path
            val queryMap = head.query
            val contentLength = head.contentLength

            val refusal = when (session.admit(queryMap["token"], socket.inetAddress?.hostAddress ?: "")) {
                SetupSession.Answer.OK -> null
                SetupSession.Answer.BAD_TOKEN -> "Invalid or missing session token."
                SetupSession.Answer.OTHER_DEVICE -> {
                    Log.w(TAG, "a second device used the setup link; refused")
                    "Another device has already opened this setup. $SCAN_AGAIN"
                }
                SetupSession.Answer.OVER -> "This setup is over. $SCAN_AGAIN"
            }
            if (refusal != null) {
                refuse(out, 403, method, refusal)
                return
            }

            _statusText.value = "Phone connected!"

            when {
                method == "GET" && (path == "/" || path.isEmpty()) -> {
                    val html = buildSetupHtml()
                    sendResponse(out, 200, "text/html; charset=utf-8", html)
                }

                method == "POST" && path == "/api/setup" -> {
                    if (contentLength < 0 || contentLength > HttpRequestReader.MAX_BODY_BYTES) {
                        refuse(out, 413, method, "The form is too large.")
                        return
                    }
                    // Content-Length counts bytes: a name with letters outside ASCII is longer in bytes.
                    val body = HttpRequestReader.readBody(input, contentLength, deadline)
                    val json = JSONObject(body)

                    val sdkToken = json.optString("sdkToken", "").trim()
                    val speechKey = json.optString("speechKey", "").trim()
                    val voice = json.optString("voice", Settings.BUILT_IN).trim()
                    val displayName = json.optString("displayName", "").trim()
                    val speechBase = json.optString("speechBase", "").trim()
                    val speechModel = json.optString("speechModel", "").trim()
                    val speechStyle = json.optString("speechStyle", "").trim()

                    val baseProblem = Heymuse.speechBaseProblem(speechBase)
                    if (baseProblem.isNotEmpty()) {
                        refuse(out, 400, method, "Nothing was saved. $baseProblem It is under Advanced Speech Options.")
                        return
                    }
                    // The page never shows the saved key, so an empty field keeps it, but only for the
                    // server it was entered for.
                    if (speechKey.isEmpty() && settings.speech.let { it.key.isNotEmpty() && it.with(speechBase, null).key.isEmpty() }) {
                        refuse(out, 409, method, "The speech endpoint is on another server. Enter the speech key for it as well.")
                        return
                    }
                    // The form can be sent once.
                    if (!session.finish()) {
                        refuse(out, 403, method, "This setup is over. $SCAN_AGAIN")
                        return
                    }

                    if (sdkToken.isNotEmpty()) {
                        settings.sdkToken = sdkToken
                    }
                    settings.voice = voice
                    if (displayName.isNotEmpty()) {
                        settings.displayName = displayName
                    }
                    settings.saveSpeech(speechBase, speechKey.ifEmpty { null })
                    settings.speechModel = speechModel
                    settings.speechStyle = speechStyle

                    Assistant.settingsChanged(micChanged = false)
                    onConfigSaved?.invoke()

                    _statusText.value = "✓ Configuration saved!"
                    _isConfigSaved.value = true

                    val resJson = JSONObject().put("status", "ok").put("message", "Configuration saved!").toString()
                    sendResponse(out, 200, "application/json", resJson)
                    // Nothing more to serve. The dialog stays a moment to say that it worked.
                    try { serverSocket?.close() } catch (_: Exception) {}
                }

                else -> {
                    sendResponse(out, 404, "text/plain", "Not Found")
                }
            }
        } catch (e: Exception) {
            Log.e(TAG, "Error handling client request (${e.javaClass.simpleName})")
        } finally {
            try { socket.close() } catch (_: Exception) {}
        }
    }

    /** Says no in the form the caller reads: the page's script wants JSON, a browser plain text. */
    private fun refuse(out: OutputStream, code: Int, method: String, message: String) {
        if (method == "POST") sendResponse(out, code, "application/json", JSONObject().put("message", message).toString())
        else sendResponse(out, code, "text/plain; charset=utf-8", message)
    }

    private fun sendResponse(out: OutputStream, code: Int, contentType: String, content: String) {
        val bytes = content.toByteArray(Charsets.UTF_8)
        val statusMsg = when (code) {
            200 -> "OK"
            400 -> "Bad Request"
            403 -> "Forbidden"
            404 -> "Not Found"
            409 -> "Conflict"
            413 -> "Payload Too Large"
            else -> "Error"
        }
        val headers = "HTTP/1.1 $code $statusMsg\r\n" +
                "Content-Type: $contentType\r\n" +
                "Content-Length: ${bytes.size}\r\n" +
                "Cache-Control: no-store\r\n" +
                "Referrer-Policy: no-referrer\r\n" +
                "X-Content-Type-Options: nosniff\r\n" +
                "Connection: close\r\n\r\n"
        out.write(headers.toByteArray(Charsets.UTF_8))
        out.write(bytes)
        out.flush()
    }

    private fun buildSetupHtml(): String {
        val voiceOptions = SetupForm.voiceOptions(
            settings.voice,
            Heymuse.cloudVoices().split(",").filter { it.isNotBlank() },
        )
        val currentDisplayName = SetupForm.escape(settings.displayName)
        // Not secrets: shown as saved, so that saving the form does not clear them.
        val currentSpeechBase = SetupForm.escape(settings.speechBase)
        val currentSpeechModel = SetupForm.escape(settings.speechModel)
        val currentSpeechStyle = SetupForm.escape(settings.speechStyle)

        return """
<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>Hey Muse · Setup</title>
    <style>
        :root {
            --bg: #0B0A16;
            --card: #17152A;
            --border: #2E2A4D;
            --text: #F2F0FA;
            --muted: #9D98B8;
            --accent: #B9A4FF;
            --warm: #FF9E80;
            --green: #7DE2A6;
        }
        * { box-sizing: border-box; margin: 0; padding: 0; }
        body {
            font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
            background: var(--bg);
            color: var(--text);
            min-height: 100vh;
            display: flex;
            align-items: center;
            justify-content: center;
            padding: 20px;
        }
        .card {
            background: var(--card);
            border: 1px solid var(--border);
            border-radius: 18px;
            max-width: 480px;
            width: 100%;
            padding: 28px;
            box-shadow: 0 10px 40px rgba(0,0,0,0.6);
        }
        .header {
            text-align: center;
            margin-bottom: 24px;
        }
        .header h1 {
            font-size: 24px;
            font-weight: 700;
            background: linear-gradient(135deg, var(--accent), var(--warm));
            -webkit-background-clip: text;
            -webkit-text-fill-color: transparent;
            margin-bottom: 6px;
        }
        .header p { color: var(--muted); font-size: 14px; }
        .form-group { margin-bottom: 20px; }
        label {
            display: block;
            font-size: 13px;
            font-weight: 600;
            margin-bottom: 8px;
            color: var(--text);
        }
        .input-row {
            display: flex;
            gap: 8px;
        }
        input, select {
            width: 100%;
            padding: 12px 14px;
            background: #0B0A16;
            border: 1px solid var(--border);
            border-radius: 8px;
            color: var(--text);
            font-size: 15px;
            outline: none;
            transition: border-color 0.2s;
        }
        input:focus, select:focus {
            border-color: var(--accent);
        }
        button.paste-btn {
            background: #221F3B;
            border: 1px solid var(--border);
            color: var(--accent);
            padding: 0 16px;
            border-radius: 8px;
            font-weight: 600;
            cursor: pointer;
            white-space: nowrap;
        }
        .help-link {
            display: block;
            margin-top: 6px;
            font-size: 12px;
            color: var(--accent);
            text-decoration: none;
        }
        .help-link:hover { text-decoration: underline; }
        .details-box {
            margin-top: 16px;
            border-top: 1px solid var(--border);
            padding-top: 16px;
        }
        details summary {
            cursor: pointer;
            color: var(--muted);
            font-size: 13px;
            font-weight: 600;
            user-select: none;
        }
        details[open] summary { margin-bottom: 14px; }
        .submit-btn {
            width: 100%;
            padding: 14px;
            background: linear-gradient(135deg, #7C5CFC, #B9A4FF);
            border: none;
            border-radius: 10px;
            color: #0B0A16;
            font-size: 16px;
            font-weight: 700;
            cursor: pointer;
            transition: transform 0.1s, opacity 0.2s;
            margin-top: 16px;
        }
        .submit-btn:active { transform: scale(0.98); }
        .submit-btn:disabled { opacity: 0.5; cursor: not-allowed; }
        .success-box {
            display: none;
            text-align: center;
            padding: 24px 0;
        }
        .success-icon {
            font-size: 48px;
            color: var(--green);
            margin-bottom: 12px;
        }
        .success-title { font-size: 20px; font-weight: 700; margin-bottom: 8px; }
        .success-desc { color: var(--muted); font-size: 14px; }
    </style>
</head>
<body>
    <div class="card">
        <div id="formView">
            <div class="header">
                <h1>Hey Muse for Portal</h1>
                <p>Configure from your phone over local Wi-Fi</p>
                <p>This page is not encrypted: use it only on a Wi-Fi network you trust.</p>
            </div>

            <form id="setupForm" onsubmit="handleSave(event)">
                <div class="form-group">
                    <label for="sdkToken">Muse SDK Token</label>
                    <div class="input-row">
                        <input type="password" id="sdkToken" placeholder="mgst_..." autocomplete="off" autocorrect="off" autocapitalize="off" />
                        <button type="button" class="paste-btn" onclick="pasteField('sdkToken')">Paste</button>
                    </div>
                    <a href="https://gadgets.muse.ai/settings/sdk-tokens" target="_blank" class="help-link">Get an SDK token at gadgets.muse.ai &rarr;</a>
                </div>

                <div class="form-group">
                    <label for="voice">Voice</label>
                    <select id="voice">
$voiceOptions
                    </select>
                </div>

                <div class="form-group">
                    <label for="speechKey">Cloud Speech Key (Optional)</label>
                    <div class="input-row">
                        <input type="password" id="speechKey" placeholder="sk-..." autocomplete="off" autocorrect="off" autocapitalize="off" />
                        <button type="button" class="paste-btn" onclick="pasteField('speechKey')">Paste</button>
                    </div>
                    <span style="font-size: 12px; color: var(--muted); display: block; margin-top: 4px;">Needed for OpenAI cloud voices; Pico built-in voice needs no key. Leave empty to keep the key already saved; a new endpoint below needs its key again.</span>
                </div>

                <div class="form-group">
                    <label for="displayName">Device Name</label>
                    <input type="text" id="displayName" value="$currentDisplayName" />
                </div>

                <details class="details-box">
                    <summary>Advanced Speech Options</summary>
                    <div class="form-group" style="margin-top: 12px;">
                        <label for="speechBase">Custom Speech Endpoint Base URL</label>
                        <input type="text" id="speechBase" value="$currentSpeechBase" placeholder="https://api.openai.com/v1" />
                    </div>
                    <div class="form-group">
                        <label for="speechModel">Speech Model</label>
                        <input type="text" id="speechModel" value="$currentSpeechModel" placeholder="gpt-4o-mini-tts" />
                    </div>
                    <div class="form-group">
                        <label for="speechStyle">Speech Style Prompt</label>
                        <input type="text" id="speechStyle" value="$currentSpeechStyle" placeholder="warmly, and not too fast" />
                    </div>
                </details>

                <button type="submit" id="submitBtn" class="submit-btn">Save to Portal</button>
            </form>
        </div>

        <div id="successView" class="success-box">
            <div class="success-icon">✓</div>
            <div class="success-title">Configuration Saved!</div>
            <div class="success-desc">Hey Muse has been updated and is ready on your Portal. You can close this page.</div>
        </div>
    </div>

    <script>
        const token = new URLSearchParams(window.location.search).get('token');

        async function pasteField(id) {
            try {
                const text = await navigator.clipboard.readText();
                if (text) document.getElementById(id).value = text.trim();
            } catch (err) {
                alert('Please paste directly into the text field.');
            }
        }

        async function handleSave(e) {
            e.preventDefault();
            const btn = document.getElementById('submitBtn');
            btn.disabled = true;
            btn.textContent = 'Saving...';

            const payload = {
                sdkToken: document.getElementById('sdkToken').value.trim(),
                voice: document.getElementById('voice').value,
                speechKey: document.getElementById('speechKey').value.trim(),
                displayName: document.getElementById('displayName').value.trim(),
                speechBase: document.getElementById('speechBase').value.trim(),
                speechModel: document.getElementById('speechModel').value.trim(),
                speechStyle: document.getElementById('speechStyle').value.trim()
            };

            try {
                const res = await fetch('/api/setup?token=' + token, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(payload)
                });
                if (res.ok) {
                    document.getElementById('formView').style.display = 'none';
                    document.getElementById('successView').style.display = 'block';
                } else {
                    const data = await res.json();
                    alert(data.message || 'Error saving configuration');
                    btn.disabled = false;
                    btn.textContent = 'Save to Portal';
                }
            } catch (err) {
                alert('The Portal did not answer. If its QR code is gone, open Set from phone on it again and scan the new one.');
                btn.disabled = false;
                btn.textContent = 'Save to Portal';
            }
        }
    </script>
</body>
</html>
        """.trimIndent()
    }
}
