package io.github.munshade.nekobeacon.crypto

import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

data class TrackState(
    val v: Int = 1,
    val source: String = "android",
    val bootId: String,
    val seq: Long,
    val sentAtMs: Long,
    val status: String,
    val title: String,
    val artist: String,
    val album: String,
    val durationMs: Long,
    val positionMs: Long,
    val videoId: String = "",
    val artworkUrl: String = "",
) {
    fun toCanonicalJson(): String {
        val sb = StringBuilder(256)
        sb.append("{")
        sb.append("\"v\":").append(v)
        sb.append(",\"source\":\"").append(escapeJson(source)).append("\"")
        sb.append(",\"bootId\":\"").append(escapeJson(bootId)).append("\"")
        sb.append(",\"seq\":").append(seq)
        sb.append(",\"sentAtMs\":").append(sentAtMs)
        sb.append(",\"status\":\"").append(escapeJson(status)).append("\"")
        sb.append(",\"title\":\"").append(escapeJson(title)).append("\"")
        sb.append(",\"artist\":\"").append(escapeJson(artist)).append("\"")
        sb.append(",\"album\":\"").append(escapeJson(album)).append("\"")
        sb.append(",\"durationMs\":").append(durationMs.coerceAtLeast(0L))
        sb.append(",\"positionMs\":").append(positionMs.coerceAtLeast(0L))
        sb.append(",\"videoId\":\"").append(escapeJson(videoId)).append("\"")
        sb.append(",\"artworkUrl\":\"").append(escapeJson(artworkUrl)).append("\"")
        sb.append("}")
        return sb.toString()
    }
}

internal fun escapeJson(value: String): String {
    val sb = StringBuilder(value.length + 8)
    for (ch in value) {
        when (ch) {
            '"' -> sb.append("\\\"")
            '\\' -> sb.append("\\\\")
            '\b' -> sb.append("\\b")
            '\u000C' -> sb.append("\\f")
            '\n' -> sb.append("\\n")
            '\r' -> sb.append("\\r")
            '\t' -> sb.append("\\t")
            else -> {
                if (ch.code < 0x20) {
                    sb.append(String.format("\\u%04x", ch.code))
                } else {
                    sb.append(ch)
                }
            }
        }
    }
    return sb.toString()
}

object PayloadEncryptor {
    const val KEY_BYTES = 32
    const val NONCE_BYTES = 12
    const val MAX_PLAINTEXT_BYTES = 2200
    private const val GCM_TAG_BITS = 128
    private const val AAD_PREFIX_V2 = "nekobeacon:v2:"
    private val BASE64URL_43_REGEX = Regex("^[A-Za-z0-9_-]{43}$")
    private val random = SecureRandom()
    private val b64Encoder = Base64.getUrlEncoder().withoutPadding()
    private val b64Decoder = Base64.getUrlDecoder()

    fun isValidBase64Url43(value: String): Boolean = BASE64URL_43_REGEX.matches(value)

    private fun sha256Base64Url(input: String): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(input.toByteArray(Charsets.UTF_8))
        return b64Encoder.encodeToString(digest)
    }

    fun derivePubHash(pubToken: String): String = sha256Base64Url("pub:$pubToken")

    fun deriveSubHash(subToken: String): String = sha256Base64Url("sub:$subToken")

    fun deriveRoomId(pubHash: String, subHash: String): String =
        sha256Base64Url("room:v2:$pubHash:$subHash")

    fun aadForRoom(roomId: String): ByteArray = (AAD_PREFIX_V2 + roomId).toByteArray(Charsets.UTF_8)

    fun decodeKeyBase64Url(encoded: String): ByteArray {
        val decoded = b64Decoder.decode(encoded.trim())
        require(decoded.size == KEY_BYTES) { "Invalid E2EE key size: ${decoded.size}" }
        return decoded
    }

    fun encrypt(
        key: ByteArray,
        roomId: String,
        plaintext: ByteArray,
        ttlSec: Int,
        nonceOverride: ByteArray? = null,
    ): String {
        require(key.size == KEY_BYTES) { "Key must be 32 bytes" }
        require(isValidBase64Url43(roomId)) { "Invalid roomId" }
        require(plaintext.size <= MAX_PLAINTEXT_BYTES) {
            "Plaintext exceeds $MAX_PLAINTEXT_BYTES bytes"
        }
        val nonce = if (nonceOverride != null) {
            require(nonceOverride.size == NONCE_BYTES) { "Nonce must be 12 bytes" }
            nonceOverride
        } else {
            ByteArray(NONCE_BYTES).also { random.nextBytes(it) }
        }

        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(
            Cipher.ENCRYPT_MODE,
            SecretKeySpec(key, "AES"),
            GCMParameterSpec(GCM_TAG_BITS, nonce),
        )
        cipher.updateAAD(aadForRoom(roomId))
        val sealed = cipher.doFinal(plaintext)

        val nonceB64 = b64Encoder.encodeToString(nonce)
        val cipherB64 = b64Encoder.encodeToString(sealed)
        val clampedTtl = ttlSec.coerceIn(15, 900)
        return """{"v":1,"nonce":"$nonceB64","ciphertext":"$cipherB64","ttlSec":$clampedTtl}"""
    }

    fun decrypt(key: ByteArray, roomId: String, nonceB64u: String, ciphertextB64u: String): ByteArray {
        require(key.size == KEY_BYTES) { "Key must be 32 bytes" }
        require(isValidBase64Url43(roomId)) { "Invalid roomId" }
        val nonce = b64Decoder.decode(nonceB64u)
        require(nonce.size == NONCE_BYTES) { "Invalid nonce size" }
        val sealed = b64Decoder.decode(ciphertextB64u)

        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(
            Cipher.DECRYPT_MODE,
            SecretKeySpec(key, "AES"),
            GCMParameterSpec(GCM_TAG_BITS, nonce),
        )
        cipher.updateAAD(aadForRoom(roomId))
        return cipher.doFinal(sealed)
    }
}
