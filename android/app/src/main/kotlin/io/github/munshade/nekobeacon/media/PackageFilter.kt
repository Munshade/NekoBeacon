package io.github.munshade.nekobeacon.media

import java.net.URI

object PackageFilter {
    const val YTM_PACKAGE = "com.google.android.apps.youtube.music"
    const val MAX_ARTWORK_URL_LENGTH = 300

    private val ALLOWED_ARTWORK_HOSTS = setOf(
        "lh3.googleusercontent.com",
        "i.ytimg.com",
    )

    private val VIDEO_ID_REGEX = Regex("^[A-Za-z0-9_-]{11}$")

    fun isAllowedPackage(packageName: String?): Boolean {
        return packageName == YTM_PACKAGE
    }

    fun extractValidVideoId(raw: String?): String {
        val candidate = raw?.trim() ?: return ""
        return if (VIDEO_ID_REGEX.matches(candidate)) candidate else ""
    }

    fun sanitizeAllowedArtworkUrl(raw: String?): String {
        if (raw.isNullOrBlank() || raw.length > MAX_ARTWORK_URL_LENGTH) {
            return ""
        }
        for (ch in raw) {
            if (ch.code < 0x20 || ch.code == 0x7f) {
                return ""
            }
        }
        return try {
            val uri = URI(raw)
            if (!"https".equals(uri.scheme, ignoreCase = true)) {
                return ""
            }
            if (uri.rawUserInfo != null || uri.port != -1 || uri.isOpaque) {
                return ""
            }
            val host = uri.host?.lowercase() ?: return ""
            if (host !in ALLOWED_ARTWORK_HOSTS) {
                return ""
            }
            val normalized = uri.toString()
            if (normalized.length > MAX_ARTWORK_URL_LENGTH) "" else normalized
        } catch (_: Exception) {
            ""
        }
    }
}
