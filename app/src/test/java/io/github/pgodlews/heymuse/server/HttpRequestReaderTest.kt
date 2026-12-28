package io.github.pgodlews.heymuse.server

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test
import java.io.ByteArrayInputStream
import java.io.InputStream

class HttpRequestReaderTest {
    private fun farDeadline() = System.nanoTime() + HttpRequestReader.MAX_REQUEST_NANOS

    private fun stream(text: String): InputStream = ByteArrayInputStream(text.toByteArray(Charsets.UTF_8))

    @Test
    fun `reads method, path, query and content length`() {
        val head = HttpRequestReader.readHead(
            stream("POST /api/setup?token=abc%2Ddef&x HTTP/1.1\r\nHost: portal\r\nContent-Length: 12\r\n\r\n"),
            farDeadline()
        )!!
        assertEquals("POST", head.method)
        assertEquals("/api/setup", head.path)
        assertEquals("abc-def", head.query["token"])
        assertEquals("", head.query["x"])
        assertEquals(12, head.contentLength)
    }

    @Test
    fun `an empty connection or a short request line gives no request`() {
        assertNull(HttpRequestReader.readHead(stream(""), farDeadline()))
        assertNull(HttpRequestReader.readHead(stream("GET\r\n\r\n"), farDeadline()))
    }

    @Test
    fun `body length is counted in bytes, not characters`() {
        val body = "{\"displayName\":\"kl\u00fccz-\u043a\u043b\u044e\u0447\"}"
        val bytes = body.toByteArray(Charsets.UTF_8)
        val input = ByteArrayInputStream(
            "POST /api/setup?token=t HTTP/1.1\r\nContent-Length: ${bytes.size}\r\n\r\n".toByteArray() + bytes
        )
        val deadline = farDeadline()
        val head = HttpRequestReader.readHead(input, deadline)!!
        assertEquals(body, HttpRequestReader.readBody(input, head.contentLength, deadline))
    }

    @Test
    fun `a request line without an end is refused at the limit`() {
        val endless = object : InputStream() {
            var served = 0L
            override fun read(): Int {
                served++
                return 'A'.code
            }
        }
        assertThrows(HttpLimitExceeded::class.java) { HttpRequestReader.readHead(endless, farDeadline()) }
        assertEquals(HttpRequestReader.MAX_LINE_BYTES + 1L, endless.served)
    }

    @Test
    fun `too many header lines are refused`() {
        val request = "GET / HTTP/1.1\r\n" + "X-A: b\r\n".repeat(HttpRequestReader.MAX_HEADER_LINES + 1) + "\r\n"
        assertThrows(HttpLimitExceeded::class.java) { HttpRequestReader.readHead(stream(request), farDeadline()) }
    }

    @Test
    fun `negative and oversized body lengths are refused`() {
        assertThrows(HttpLimitExceeded::class.java) { HttpRequestReader.readBody(stream(""), -1, farDeadline()) }
        assertThrows(HttpLimitExceeded::class.java) {
            HttpRequestReader.readBody(stream(""), HttpRequestReader.MAX_BODY_BYTES + 1, farDeadline())
        }
    }

    @Test
    fun `a request that runs past its deadline is refused`() {
        val expired = System.nanoTime() - 1
        assertThrows(HttpLimitExceeded::class.java) { HttpRequestReader.readHead(stream("GET / HTTP/1.1\r\n\r\n"), expired) }
    }

    @Test
    fun `a body cut short by the client returns what arrived`() {
        assertEquals("abc", HttpRequestReader.readBody(stream("abc"), 10, farDeadline()))
    }
}
