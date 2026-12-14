package io.github.munshade.nekobeacon.crypto

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class PairingUriParserTest {
    @Test
    fun parsesValidV2PairingUriAndRejectsTamperedChecksumOrHttp() {
        val pubToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
        val subToken = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
        val subHash = PayloadEncryptor.deriveSubHash(subToken)
        val roomId = PayloadEncryptor.deriveRoomId(PayloadEncryptor.derivePubHash(pubToken), subHash)
        val key = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

        val validUri =
            "nekobeacon://pair?v=2&r=https%3A%2F%2Frelay.example.workers.dev&id=$roomId&p=$pubToken&sh=$subHash&k=$key&ak=my-secret"

        val parsed = PairingUriParser.parse(validUri)
        assertEquals("https://relay.example.workers.dev", parsed.relayUrl)
        assertEquals(roomId, parsed.roomId)
        assertEquals(pubToken, parsed.publisherToken)
        assertEquals(subHash, parsed.subHash)
        assertEquals(key, parsed.e2eeKey)
        assertEquals("my-secret", parsed.relayAccessKey)

        // Non-HTTPS rejected
        val httpUri =
            "nekobeacon://pair?v=2&r=http%3A%2F%2Frelay.example.workers.dev&id=$roomId&p=$pubToken&sh=$subHash&k=$key"
        assertThrows(IllegalArgumentException::class.java) {
            PairingUriParser.parse(httpUri)
        }

        // Tampered roomId rejected
        val badRoomUri =
            "nekobeacon://pair?v=2&r=https%3A%2F%2Frelay.example.workers.dev&id=$pubToken&p=$pubToken&sh=$subHash&k=$key"
        assertThrows(IllegalArgumentException::class.java) {
            PairingUriParser.parse(badRoomUri)
        }
    }

    @Test
    fun rejectsRelayUrlWithQueryFragmentUserinfoOrOpaque() {
        val pubToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
        val subToken = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
        val subHash = PayloadEncryptor.deriveSubHash(subToken)
        val roomId = PayloadEncryptor.deriveRoomId(PayloadEncryptor.derivePubHash(pubToken), subHash)
        val key = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

        val badRelays = listOf(
            "https%3A%2F%2Frelay.example.workers.dev%3Ffoo%3Dbar", // query
            "https%3A%2F%2Frelay.example.workers.dev%23frag", // fragment
            "https%3A%2F%2Fuser%3Apass%40relay.example.workers.dev", // userinfo
            "https%3Aopaque.example.workers.dev", // opaque
        )
        for (encodedRelay in badRelays) {
            val uri = "nekobeacon://pair?v=2&r=$encodedRelay&id=$roomId&p=$pubToken&sh=$subHash&k=$key"
            assertThrows(IllegalArgumentException::class.java) {
                PairingUriParser.parse(uri)
            }
        }
    }

    @Test
    fun validatesRelayAccessKeyPrintableAsciiAndLength() {
        val pubToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
        val subToken = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
        val subHash = PayloadEncryptor.deriveSubHash(subToken)
        val roomId = PayloadEncryptor.deriveRoomId(PayloadEncryptor.derivePubHash(pubToken), subHash)
        val key = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

        // Empty ak is allowed
        val noAkUri =
            "nekobeacon://pair?v=2&r=https%3A%2F%2Frelay.example.workers.dev&id=$roomId&p=$pubToken&sh=$subHash&k=$key"
        assertEquals("", PairingUriParser.parse(noAkUri).relayAccessKey)

        // Exactly 256 printable ASCII chars is allowed
        val maxAk = "a".repeat(256)
        val maxAkUri =
            "nekobeacon://pair?v=2&r=https%3A%2F%2Frelay.example.workers.dev&id=$roomId&p=$pubToken&sh=$subHash&k=$key&ak=$maxAk"
        assertEquals(maxAk, PairingUriParser.parse(maxAkUri).relayAccessKey)

        // 257 chars rejected
        val tooLongAk = "a".repeat(257)
        val tooLongUri =
            "nekobeacon://pair?v=2&r=https%3A%2F%2Frelay.example.workers.dev&id=$roomId&p=$pubToken&sh=$subHash&k=$key&ak=$tooLongAk"
        assertThrows(IllegalArgumentException::class.java) {
            PairingUriParser.parse(tooLongUri)
        }

        // Spaces, control chars (CRLF), and non-ASCII rejected
        val badAks = listOf(
            "bad%20key",
            "bad%0D%0Akey",
            "bad%C3%A9key",
        )
        for (badAk in badAks) {
            val uri =
                "nekobeacon://pair?v=2&r=https%3A%2F%2Frelay.example.workers.dev&id=$roomId&p=$pubToken&sh=$subHash&k=$key&ak=$badAk"
            assertThrows(IllegalArgumentException::class.java) {
                PairingUriParser.parse(uri)
            }
        }
    }

    @Test
    fun normalizesUppercaseSchemeAndHost() {
        val pubToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
        val subToken = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
        val subHash = PayloadEncryptor.deriveSubHash(subToken)
        val roomId = PayloadEncryptor.deriveRoomId(PayloadEncryptor.derivePubHash(pubToken), subHash)
        val key = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

        val upperUri =
            "nekobeacon://pair?v=2&r=HTTPS%3A%2F%2FRelay.Example.Workers.Dev%2F&id=$roomId&p=$pubToken&sh=$subHash&k=$key"
        val parsed = PairingUriParser.parse(upperUri)
        assertEquals("https://relay.example.workers.dev", parsed.relayUrl)
    }
}
