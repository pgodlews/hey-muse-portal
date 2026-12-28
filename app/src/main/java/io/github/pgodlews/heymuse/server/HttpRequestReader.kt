package io.github.pgodlews.heymuse.server

import java.io.ByteArrayOutputStream
import java.io.IOException
import java.io.InputStream
import java.net.URLDecoder

/** Request line and headers of one HTTP request. */
internal class HttpRequestHead(
    val method: String,
    val path: String,
    val query: Map<String, String>,
    val contentLength: Int
)

/** Thrown when a client sends more, or takes longer, than the local server accepts. */
internal class HttpLimitExceeded(message: String) : IOException(message)

/**
 * Reads requests for the local setup server with fixed limits, because the request line
 * and headers arrive before the session token can be checked.
 */
internal object HttpRequestReader {
    const val MAX_LINE_BYTES = 8192
    const val MAX_HEADER_LINES = 100
    const val MAX_BODY_BYTES = 65536
    const val MAX_REQUEST_NANOS = 15_000_000_000L

    /** Returns null when the client closes the connection or sends no usable request line. */
    fun readHead(input: InputStream, deadlineNanos: Long): HttpRequestHead? {
        val requestLine = readLine(input, deadlineNanos) ?: return null
        val parts = requestLine.split(" ")
        if (parts.size < 2) return null

        val pathParts = parts[1].split("?", limit = 2)
        val query = mutableMapOf<String, String>()
        if (pathParts.size > 1) {
            for (param in pathParts[1].split("&")) {
                val kv = param.split("=", limit = 2)
                query[kv[0]] = if (kv.size > 1) URLDecoder.decode(kv[1], "UTF-8") else ""
            }
        }

        var contentLength = 0
        var headerLines = 0
        while (true) {
            val line = readLine(input, deadlineNanos) ?: break
            if (line.isBlank()) break
            if (++headerLines > MAX_HEADER_LINES) throw HttpLimitExceeded("Too many header lines")
            val lower = line.lowercase()
            if (lower.startsWith("content-length:")) {
                contentLength = lower.substringAfter(":").trim().toIntOrNull() ?: 0
            }
        }
        return HttpRequestHead(parts[0], pathParts[0], query, contentLength)
    }

    /** Reads [length] bytes (Content-Length counts bytes, not characters) and decodes them as UTF-8. */
    fun readBody(input: InputStream, length: Int, deadlineNanos: Long): String {
        if (length < 0 || length > MAX_BODY_BYTES) throw HttpLimitExceeded("Body length not accepted")
        val body = ByteArray(length)
        var total = 0
        while (total < length) {
            checkDeadline(deadlineNanos)
            val read = input.read(body, total, length - total)
            if (read == -1) break
            total += read
        }
        return String(body, 0, total, Charsets.UTF_8)
    }

    private fun readLine(input: InputStream, deadlineNanos: Long): String? {
        val line = ByteArrayOutputStream(128)
        while (true) {
            checkDeadline(deadlineNanos)
            val b = input.read()
            if (b == -1) {
                if (line.size() == 0) return null
                break
            }
            if (b == '\n'.code) break
            if (line.size() >= MAX_LINE_BYTES) throw HttpLimitExceeded("Request line or header too long")
            line.write(b)
        }
        return line.toString("UTF-8").removeSuffix("\r")
    }

    private fun checkDeadline(deadlineNanos: Long) {
        if (System.nanoTime() - deadlineNanos > 0) throw HttpLimitExceeded("Request took too long")
    }
}
