package io.github.barteo.kc

import java.io.ByteArrayOutputStream

/**
 * The byte format of libkc's requests and responses; the twin of Go's
 * internal/kcabi/wire. A message is a sequence of values with no framing or
 * tags: both sides know an operation's layout.
 *
 * - Uint is an unsigned LEB128 varint, Int a zigzag one;
 * - Bool is a byte, 0 or 1;
 * - String and Bytes are a Uint length and the bytes, UTF-8 for String.
 */
object Wire {
    /** Builds a message. */
    class Writer {
        private val out = ByteArrayOutputStream()

        fun message(): ByteArray = out.toByteArray()

        fun writeUint(x: Long): Writer {
            var v = x
            while ((v and 0x7FL.inv()) != 0L) {
                out.write(((v and 0x7F) or 0x80).toInt())
                v = v ushr 7
            }
            out.write(v.toInt())
            return this
        }

        fun writeInt(x: Long): Writer = writeUint((x shl 1) xor (x shr 63))

        fun writeBool(b: Boolean): Writer {
            out.write(if (b) 1 else 0)
            return this
        }

        fun writeBytes(b: ByteArray): Writer {
            writeUint(b.size.toLong())
            out.write(b, 0, b.size)
            return this
        }

        fun writeString(s: String): Writer = writeBytes(s.toByteArray(Charsets.UTF_8))
    }

    /** Reads a message. A malformed message throws [IllegalArgumentException]. */
    class Reader(private val buf: ByteArray) {
        private var pos = 0

        fun atEnd(): Boolean = pos == buf.size

        fun readUint(): Long {
            var x = 0L
            var shift = 0
            while (shift < 64) {
                if (pos >= buf.size) throw malformed()
                val b = buf[pos++].toInt() and 0xFF
                x = x or ((b and 0x7F).toLong() shl shift)
                if ((b and 0x80) == 0) return x
                shift += 7
            }
            throw malformed()
        }

        fun readInt(): Long {
            val u = readUint()
            return (u ushr 1) xor -(u and 1)
        }

        fun readBool(): Boolean {
            if (pos >= buf.size || (buf[pos].toInt() and 0xFF) > 1) throw malformed()
            return buf[pos++].toInt() == 1
        }

        fun readBytes(): ByteArray {
            val n = length()
            val b = buf.copyOfRange(pos, pos + n)
            pos += n
            return b
        }

        fun readString(): String {
            val n = length()
            val s = String(buf, pos, n, Charsets.UTF_8)
            pos += n
            return s
        }

        private fun length(): Int {
            val n = readUint()
            if (n > buf.size - pos) throw malformed()
            return n.toInt()
        }

        private fun malformed() = IllegalArgumentException("wire: malformed message")
    }
}
