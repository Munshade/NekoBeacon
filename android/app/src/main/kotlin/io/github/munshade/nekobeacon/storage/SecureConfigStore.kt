package io.github.munshade.nekobeacon.storage

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import androidx.datastore.core.DataStore
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.core.booleanPreferencesKey
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.preferencesDataStore
import io.github.munshade.nekobeacon.crypto.ParsedPairing
import io.github.munshade.nekobeacon.crypto.PayloadEncryptor
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.flowOn
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.security.KeyStore
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

private val Context.configDataStore: DataStore<Preferences> by preferencesDataStore(name = "nekobeacon_cfg")

data class RelayConfig(
    val relayUrl: String = "",
    val roomId: String = "",
    val publisherToken: String = "",
    val subHash: String = "",
    val e2eeKey: String = "",
    val relayAccessKey: String = "",
    val pausedSharing: Boolean = false,
) {
    fun isComplete(): Boolean {
        return relayUrl.startsWith("https://", ignoreCase = true) &&
            PayloadEncryptor.isValidBase64Url43(roomId) &&
            PayloadEncryptor.isValidBase64Url43(publisherToken) &&
            PayloadEncryptor.isValidBase64Url43(subHash) &&
            PayloadEncryptor.isValidBase64Url43(e2eeKey)
    }
}

class SecureConfigStore private constructor(private val context: Context) {
    private val keyEncryptedBlob = stringPreferencesKey("encrypted_blob")
    private val keyPaused = booleanPreferencesKey("paused_sharing")
    private val keySyncStatus = stringPreferencesKey("sync_status")

    val configFlow: Flow<RelayConfig> = context.configDataStore.data
        .map { prefs -> Pair(prefs[keyEncryptedBlob], prefs[keyPaused] ?: false) }
        .distinctUntilChanged()
        .map { (blob, paused) ->
            if (blob == null) {
                RelayConfig(pausedSharing = paused)
            } else {
                decryptConfig(blob)?.copy(pausedSharing = paused) ?: RelayConfig(pausedSharing = paused)
            }
        }
        .flowOn(Dispatchers.IO)

    val syncStatusFlow: Flow<String> = context.configDataStore.data
        .map { prefs -> prefs[keySyncStatus] ?: "Not paired yet" }
        .distinctUntilChanged()

    suspend fun savePairing(pairing: ParsedPairing) {
        val json = JSONObject()
            .put("relayUrl", pairing.relayUrl.trim().trimEnd('/'))
            .put("roomId", pairing.roomId.trim())
            .put("publisherToken", pairing.publisherToken.trim())
            .put("subHash", pairing.subHash.trim())
            .put("e2eeKey", pairing.e2eeKey.trim())
            .put("relayAccessKey", pairing.relayAccessKey.trim())
            .toString()
        val encrypted = encryptString(json)
        context.configDataStore.edit { prefs ->
            prefs[keyEncryptedBlob] = encrypted
            prefs[keySyncStatus] = "Paired — verifying connection..."
        }
    }

    suspend fun clearPairing() {
        context.configDataStore.edit { prefs ->
            prefs.remove(keyEncryptedBlob)
            prefs[keySyncStatus] = "Unpaired"
        }
    }

    suspend fun setPausedSharing(paused: Boolean) {
        context.configDataStore.edit { prefs ->
            prefs[keyPaused] = paused
        }
    }

    suspend fun setSyncStatus(status: String) {
        context.configDataStore.edit { prefs ->
            prefs[keySyncStatus] = status
        }
    }

    private fun getOrCreateKey(): SecretKey {
        synchronized(keyLock) {
            val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
            val existing = ks.getKey(KEY_ALIAS, null) as? SecretKey
            if (existing != null) {
                return existing
            }
            val keyGen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
            val spec = KeyGenParameterSpec.Builder(
                KEY_ALIAS,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
            keyGen.init(spec)
            return keyGen.generateKey()
        }
    }

    private fun deleteKey() {
        synchronized(keyLock) {
            try {
                val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
                if (ks.containsAlias(KEY_ALIAS)) {
                    ks.deleteEntry(KEY_ALIAS)
                }
            } catch (_: Exception) {
                // Best-effort cleanup before regenerating alias.
            }
        }
    }

    private fun encryptWithKey(plain: String, key: SecretKey): String {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, key)
        val iv = Base64.getEncoder().encodeToString(cipher.iv)
        val enc = Base64.getEncoder().encodeToString(cipher.doFinal(plain.toByteArray(Charsets.UTF_8)))
        return "$iv:$enc"
    }

    private suspend fun encryptString(plain: String): String = withContext(Dispatchers.IO) {
        try {
            encryptWithKey(plain, getOrCreateKey())
        } catch (_: Exception) {
            // Recover from an invalidated or corrupted Keystore key by recreating the alias once.
            deleteKey()
            encryptWithKey(plain, getOrCreateKey())
        }
    }

    private suspend fun decryptConfig(blob: String): RelayConfig? = withContext(Dispatchers.IO) {
        try {
            val parts = blob.split(":", limit = 2)
            if (parts.size != 2) return@withContext null
            val iv = Base64.getDecoder().decode(parts[0])
            val enc = Base64.getDecoder().decode(parts[1])
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.DECRYPT_MODE, getOrCreateKey(), GCMParameterSpec(128, iv))
            val json = String(cipher.doFinal(enc), Charsets.UTF_8)
            val obj = JSONObject(json)
            RelayConfig(
                relayUrl = obj.optString("relayUrl", ""),
                roomId = obj.optString("roomId", ""),
                publisherToken = obj.optString("publisherToken", ""),
                subHash = obj.optString("subHash", ""),
                e2eeKey = obj.optString("e2eeKey", ""),
                relayAccessKey = obj.optString("relayAccessKey", ""),
            )
        } catch (_: Exception) {
            null
        }
    }

    companion object {
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val KEY_ALIAS = "nekobeacon_keystore_key"
        private const val TRANSFORMATION = "AES/GCM/NoPadding"

        private val keyLock = Any()

        @Volatile
        private var instance: SecureConfigStore? = null

        fun getInstance(context: Context): SecureConfigStore {
            return instance ?: synchronized(this) {
                instance ?: SecureConfigStore(context.applicationContext).also { instance = it }
            }
        }
    }
}
