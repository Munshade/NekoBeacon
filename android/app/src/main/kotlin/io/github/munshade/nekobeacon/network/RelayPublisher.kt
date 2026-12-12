package io.github.munshade.nekobeacon.network

import io.github.munshade.nekobeacon.crypto.PairingUriParser
import io.github.munshade.nekobeacon.crypto.PayloadEncryptor
import io.github.munshade.nekobeacon.storage.RelayConfig
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException
import java.net.SocketTimeoutException
import java.net.URI
import java.util.concurrent.TimeUnit

class HttpStatusException(val code: Int) : IOException("HTTP $code")

class RelayPublisher {
    private val client = OkHttpClient.Builder()
        .connectTimeout(5, TimeUnit.SECONDS)
        .writeTimeout(5, TimeUnit.SECONDS)
        .readTimeout(5, TimeUnit.SECONDS)
        .followRedirects(false)
        .followSslRedirects(false)
        .build()

    private val jsonMediaType = "application/json; charset=utf-8".toMediaType()

    suspend fun publish(
        cfg: RelayConfig,
        envelopeJson: String,
    ): Result<Unit> = withContext(Dispatchers.IO) {
        if (!PayloadEncryptor.isValidBase64Url43(cfg.roomId) ||
            !PayloadEncryptor.isValidBase64Url43(cfg.publisherToken) ||
            !PayloadEncryptor.isValidBase64Url43(cfg.subHash)
        ) {
            return@withContext Result.failure(IllegalArgumentException("Invalid room credentials"))
        }

        val accessKey = cfg.relayAccessKey.trim()
        if (!PairingUriParser.isValidRelayAccessKey(accessKey)) {
            return@withContext Result.failure(IllegalArgumentException("Invalid relay access key"))
        }

        val publishUrl = try {
            val baseRaw = cfg.relayUrl.trim().trimEnd('/')
            val baseUri = URI(baseRaw)
            if (baseUri.isOpaque ||
                !"https".equals(baseUri.scheme, ignoreCase = true) ||
                baseUri.host.isNullOrBlank() ||
                baseUri.rawUserInfo != null ||
                baseUri.rawQuery != null ||
                baseUri.rawFragment != null
            ) {
                return@withContext Result.failure(IllegalArgumentException("Invalid relay URL"))
            }
            val uri = URI(baseUri.toString().trimEnd('/') + "/v2/rooms/${cfg.roomId}/publish")
            uri.toString()
        } catch (_: Exception) {
            return@withContext Result.failure(IllegalArgumentException("Invalid relay URL"))
        }

        val payloadBytes = envelopeJson.toByteArray(Charsets.UTF_8)
        if (payloadBytes.size > 4096) {
            return@withContext Result.failure(IllegalStateException("Payload too large"))
        }

        val request = try {
            val reqBuilder = Request.Builder()
                .url(publishUrl)
                .header("Authorization", "Bearer ${cfg.publisherToken}")
                .header("X-Room-Peer", cfg.subHash)
                .post(payloadBytes.toRequestBody(jsonMediaType))

            if (accessKey.isNotEmpty()) {
                reqBuilder.header("X-Relay-Key", accessKey)
            }

            reqBuilder.build()
        } catch (e: Exception) {
            return@withContext Result.failure(IllegalArgumentException("Invalid request parameters", e))
        }

        var lastError: Throwable? = null
        repeat(2) { attempt ->
            try {
                client.newCall(request).execute().use { resp ->
                    if (resp.isSuccessful) {
                        return@withContext Result.success(Unit)
                    }
                    lastError = HttpStatusException(resp.code)
                    if (resp.code in 300..499) {
                        return@withContext Result.failure(lastError!!)
                    }
                }
            } catch (e: SocketTimeoutException) {
                lastError = e
            } catch (e: IOException) {
                lastError = e
            }
            if (attempt == 0) {
                delay(1500)
            }
        }
        Result.failure(lastError ?: IOException("Network error"))
    }

    companion object {
        val shared: RelayPublisher by lazy { RelayPublisher() }

        fun safeErrorLabel(err: Throwable?): String {
            return when (err) {
                is HttpStatusException -> "HTTP ${err.code}"
                is SocketTimeoutException -> "Timeout"
                is IllegalArgumentException -> "Invalid config"
                is IllegalStateException -> "Payload too large"
                else -> "Network error"
            }
        }
    }
}
