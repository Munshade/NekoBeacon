package io.github.munshade.nekobeacon.crypto

import java.net.URI
import java.net.URLDecoder

data class ParsedPairing(
    val relayUrl: String,
    val roomId: String,
    val publisherToken: String,
    val subHash: String,
    val e2eeKey: String,
    val relayAccessKey: String = "",
)

object PairingUriParser {
    const val MAX_ACCESS_KEY_LENGTH = 256

    fun normalizeRelayUrl(rawUrl: String): String? {
        val trimmed = rawUrl.trim().trimEnd('/')
        if (trimmed.isEmpty()) return null
        return try {
            val uri = URI(trimmed)
            if (!"https".equals(uri.scheme, ignoreCase = true) ||
                uri.isOpaque ||
                uri.host.isNullOrBlank() ||
                uri.rawUserInfo != null ||
                uri.rawQuery != null ||
                uri.rawFragment != null
            ) {
                return null
            }
            val normalized = URI(
                "https",
                null,
                uri.host.lowercase(),
                uri.port,
                uri.path?.trimEnd('/')?.ifEmpty { null },
                null,
                null,
            )
            normalized.toString().trimEnd('/')
        } catch (_: Exception) {
            null
        }
    }

    fun isValidRelayUrl(rawUrl: String): Boolean = normalizeRelayUrl(rawUrl) != null

    fun isValidRelayAccessKey(value: String): Boolean {
        if (value.isEmpty()) return true
        if (value.length > MAX_ACCESS_KEY_LENGTH) return false
        for (ch in value) {
            if (ch.code !in 0x21..0x7e) {
                return false
            }
        }
        return true
    }

    fun parse(raw: String): ParsedPairing {
        val trimmed = raw.trim()
        require(trimmed.isNotEmpty()) { "Pairing link is empty" }

        val uri = URI(trimmed)
        require("nekobeacon".equals(uri.scheme, ignoreCase = true) && uri.host == "pair") {
            "Expected a nekobeacon://pair link"
        }

        val params = parseQuery(uri.rawQuery.orEmpty())
        require(params["v"] == "2") { "Unsupported pairing version" }

        val relayUrl = normalizeRelayUrl(params["r"].orEmpty())
            ?: throw IllegalArgumentException(
                "Relay URL must be a clean HTTPS URL without credentials, query, or fragment",
            )

        val roomId = params["id"].orEmpty().trim()
        val pubToken = params["p"].orEmpty().trim()
        val subHash = params["sh"].orEmpty().trim()
        val e2eeKey = params["k"].orEmpty().trim()
        val accessKey = params["ak"].orEmpty().trim()

        require(PayloadEncryptor.isValidBase64Url43(roomId)) { "Invalid roomId" }
        require(PayloadEncryptor.isValidBase64Url43(pubToken)) { "Invalid publisherToken" }
        require(PayloadEncryptor.isValidBase64Url43(subHash)) { "Invalid subHash" }
        require(PayloadEncryptor.isValidBase64Url43(e2eeKey)) { "Invalid e2eeKey" }
        require(isValidRelayAccessKey(accessKey)) { "Invalid relayAccessKey" }

        val derived = PayloadEncryptor.deriveRoomId(PayloadEncryptor.derivePubHash(pubToken), subHash)
        require(derived == roomId) { "Pairing roomId checksum mismatch" }

        PayloadEncryptor.decodeKeyBase64Url(e2eeKey).fill(0)

        return ParsedPairing(
            relayUrl = relayUrl,
            roomId = roomId,
            publisherToken = pubToken,
            subHash = subHash,
            e2eeKey = e2eeKey,
            relayAccessKey = accessKey,
        )
    }

    private fun parseQuery(rawQuery: String): Map<String, String> {
        if (rawQuery.isEmpty()) return emptyMap()
        val result = LinkedHashMap<String, String>()
        for (pair in rawQuery.split('&')) {
            if (pair.isEmpty()) continue
            val idx = pair.indexOf('=')
            val key = if (idx >= 0) pair.substring(0, idx) else pair
            val value = if (idx >= 0) pair.substring(idx + 1) else ""
            result[URLDecoder.decode(key, "UTF-8")] = URLDecoder.decode(value, "UTF-8")
        }
        return result
    }
}
