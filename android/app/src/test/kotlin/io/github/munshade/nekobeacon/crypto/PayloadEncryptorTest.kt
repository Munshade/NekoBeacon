package io.github.munshade.nekobeacon.crypto

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test
import java.util.Base64

class PayloadEncryptorTest {
    @Test
    fun roundTripRoomBoundAadAndRejectWrongRoom() {
        val key = PayloadEncryptor.decodeKeyBase64Url("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8")
        val nonce = Base64.getUrlDecoder().decode("oaKjpKWmp6ipqqus")

        val pubA = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
        val subA = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
        val roomA = PayloadEncryptor.deriveRoomId(
            PayloadEncryptor.derivePubHash(pubA),
            PayloadEncryptor.deriveSubHash(subA),
        )
        val roomB = PayloadEncryptor.deriveRoomId(
            PayloadEncryptor.derivePubHash("CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"),
            PayloadEncryptor.deriveSubHash("DDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDD"),
        )

        val track = TrackState(
            v = 1,
            source = "android",
            bootId = "11111111-2222-4333-8444-555555555555",
            seq = 1L,
            sentAtMs = 1795700000000L,
            status = "playing",
            title = "Test Track",
            artist = "Test Artist",
            album = "Test Album",
            durationMs = 200000L,
            positionMs = 15000L,
            videoId = "dQw4w9WgXcQ",
            artworkUrl = "https://lh3.googleusercontent.com/test",
        )
        val plain = track.toCanonicalJson()
        val env = PayloadEncryptor.encrypt(key, roomA, plain.toByteArray(Charsets.UTF_8), 300, nonce)

        val cipherRegex = Regex("\"ciphertext\":\"([^\"]+)\"")
        val ciphertext = cipherRegex.find(env)!!.groupValues[1]

        val decrypted = String(
            PayloadEncryptor.decrypt(key, roomA, "oaKjpKWmp6ipqqus", ciphertext),
            Charsets.UTF_8,
        )
        assertEquals(plain, decrypted)

        // Cross-room replay must fail GCM AAD check.
        assertThrows(Exception::class.java) {
            PayloadEncryptor.decrypt(key, roomB, "oaKjpKWmp6ipqqus", ciphertext)
        }
    }

    @Test
    fun enforcesPlaintextByteCapBeforeEncrypt() {
        val key = PayloadEncryptor.decodeKeyBase64Url("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8")
        val roomId = PayloadEncryptor.deriveRoomId(
            PayloadEncryptor.derivePubHash("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"),
            PayloadEncryptor.deriveSubHash("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"),
        )

        // Exactly 2200 bytes succeeds
        val atCap = ByteArray(PayloadEncryptor.MAX_PLAINTEXT_BYTES) { 'x'.code.toByte() }
        val env = PayloadEncryptor.encrypt(key, roomId, atCap, 60)
        assertEquals(true, env.contains("\"ciphertext\":\""))

        // 2201 bytes rejected
        val overCap = ByteArray(PayloadEncryptor.MAX_PLAINTEXT_BYTES + 1) { 'x'.code.toByte() }
        assertThrows(IllegalArgumentException::class.java) {
            PayloadEncryptor.encrypt(key, roomId, overCap, 60)
        }
    }
}
