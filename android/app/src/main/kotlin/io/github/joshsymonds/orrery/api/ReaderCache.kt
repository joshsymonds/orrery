package io.github.joshsymonds.orrery.api

import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.security.MessageDigest

/**
 * Disposable snapshots under Android's private cache directory (excluded from backup).
 * Keys include the server and device. A corrupt file, eviction or a full disk is a cache miss.
 * Readers see either complete version even if Android stops a writer mid-save.
 */
internal class ReaderCache(directory: File, server: String, device: String) {
    private val root = File(directory, "reader-v1")
    private val namespace = "$server\u0000$device\u0000"

    private fun file(key: String): File {
        val hash = MessageDigest.getInstance("SHA-256").digest((namespace + key).toByteArray())
        return File(root, hash.joinToString("") { "%02x".format(it) })
    }

    fun <T> read(key: String, decode: (ByteArray) -> T): T? = try {
        val source = file(key)
        if (source.length() in 1..MAX_BYTES) {
            decode(source.readBytes()).also { source.setLastModified(System.currentTimeMillis()) }
        } else null
    } catch (_: IOException) {
        null
    }

    fun write(key: String, bytes: ByteArray) {
        try {
            root.mkdirs()
            val target = file(key)
            if (bytes.size > MAX_BYTES || bytes.isEmpty()) {
                target.delete()
                return
            }
            val temp = File.createTempFile("write", ".tmp", root)
            try {
                temp.writeBytes(bytes)
                Files.move(temp.toPath(), target.toPath(), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING)
            } finally {
                temp.delete()
            }
            var used = 0L
            root.listFiles()?.filterNot { it.name.endsWith(".tmp") }?.sortedByDescending { it.lastModified() }?.forEach {
                used += it.length()
                if (used > MAX_BYTES) it.delete()
            }
        } catch (_: IOException) {
            // A cache write must never fail a live read.
        }
    }

    private companion object {
        const val MAX_BYTES = 32L * 1024 * 1024
    }
}
