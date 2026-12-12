package io.github.munshade.nekobeacon.media

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class PackageFilterTest {
    @Test
    fun allowsOnlyYouTubeMusicPackage() {
        assertTrue(PackageFilter.isAllowedPackage("com.google.android.apps.youtube.music"))
        assertFalse(PackageFilter.isAllowedPackage("com.google.android.youtube"))
        assertFalse(PackageFilter.isAllowedPackage("com.brave.browser"))
        assertFalse(PackageFilter.isAllowedPackage("com.spotify.music"))
        assertFalse(PackageFilter.isAllowedPackage(""))
        assertFalse(PackageFilter.isAllowedPackage(null))
    }

    @Test
    fun artworkSanitizerAllowsOnlyAllowlistedHttpsUrls() {
        assertEquals(
            "https://lh3.googleusercontent.com/cover",
            PackageFilter.sanitizeAllowedArtworkUrl("https://lh3.googleusercontent.com/cover"),
        )
        assertEquals(
            "",
            PackageFilter.sanitizeAllowedArtworkUrl("http://lh3.googleusercontent.com/cover"),
        )
        assertEquals(
            "",
            PackageFilter.sanitizeAllowedArtworkUrl("https://evil.example.com/pixel.png"),
        )
        assertEquals(
            "",
            PackageFilter.sanitizeAllowedArtworkUrl("content://com.google.android.apps.youtube.music/art"),
        )

        val prefix = "https://lh3.googleusercontent.com/"
        val exact300 = prefix + "a".repeat(300 - prefix.length)
        val over300 = prefix + "a".repeat(301 - prefix.length)
        assertEquals(300, exact300.length)
        assertEquals(exact300, PackageFilter.sanitizeAllowedArtworkUrl(exact300))
        assertEquals("", PackageFilter.sanitizeAllowedArtworkUrl(over300))
    }

    @Test
    fun extractsOnlyValidElevenCharVideoIds() {
        assertEquals("dQw4w9WgXcQ", PackageFilter.extractValidVideoId("dQw4w9WgXcQ"))
        assertEquals("", PackageFilter.extractValidVideoId("tooShort"))
        assertEquals("", PackageFilter.extractValidVideoId("https://music.youtube.com/watch?v=dQw4w9WgXcQ"))
        assertEquals("", PackageFilter.extractValidVideoId("local:1234567890"))
        assertEquals("", PackageFilter.extractValidVideoId(null))
    }
}
