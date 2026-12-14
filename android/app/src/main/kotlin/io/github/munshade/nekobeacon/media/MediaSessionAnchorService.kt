package io.github.munshade.nekobeacon.media

import android.content.ComponentName
import android.content.Context
import android.media.MediaMetadata
import android.media.session.MediaController
import android.media.session.MediaSessionManager
import android.media.session.PlaybackState
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.service.notification.NotificationListenerService
import io.github.munshade.nekobeacon.crypto.PayloadEncryptor
import io.github.munshade.nekobeacon.crypto.TrackState
import io.github.munshade.nekobeacon.network.RelayPublisher
import io.github.munshade.nekobeacon.storage.RelayConfig
import io.github.munshade.nekobeacon.storage.SecureConfigStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.UUID
import kotlin.coroutines.coroutineContext
import kotlin.math.abs

/**
 * Hollow NotificationListenerService anchor required exclusively for MediaSessionManager access.
 * Deliberately does NOT override onNotificationPosted/onNotificationRemoved and never reads notifications.
 */
class MediaSessionAnchorService : NotificationListenerService() {
    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val publishMutex = Mutex()
    private val bootId = UUID.randomUUID().toString()
    private val publisher = RelayPublisher.shared
    private val mainHandler = Handler(Looper.getMainLooper())

    private lateinit var store: SecureConfigStore
    private var sessionManager: MediaSessionManager? = null

    @Volatile
    private var activeController: MediaController? = null

    @Volatile
    private var currentConfig = RelayConfig()

    private val jobLock = Any()
    private var seq = 0L

    @Volatile
    private var debounceJob: Job? = null

    @Volatile
    private var heartbeatJob: Job? = null

    // All four fields below are mutated strictly under publishMutex.
    private var lastPublishedFingerprint = ""
    private var lastStatusSent = "stopped"
    private var lastPublishedPosMs = 0L
    private var lastPublishedAtElapsedMs = 0L

    private val sessionsListener = MediaSessionManager.OnActiveSessionsChangedListener { controllers ->
        bindYtmController(controllers)
    }

    private val controllerCallback = object : MediaController.Callback() {
        override fun onMetadataChanged(metadata: MediaMetadata?) {
            scheduleEmit()
        }

        override fun onPlaybackStateChanged(state: PlaybackState?) {
            scheduleEmit()
        }

        override fun onSessionDestroyed() {
            activeController = null
            scheduleEmit()
        }
    }

    override fun onCreate() {
        super.onCreate()
        store = SecureConfigStore.getInstance(applicationContext)
        serviceScope.launch {
            store.configFlow.collect { cfg ->
                val prevCfg = currentConfig
                currentConfig = cfg
                if (prevCfg.isComplete() && !cfg.isComplete()) {
                    cancelDebounce()
                    stopHeartbeat()
                    publishMutex.withLock {
                        if (lastStatusSent != "stopped") {
                            publishStoppedLocked(prevCfg, updateStatus = false)
                        }
                        lastStatusSent = "stopped"
                        lastPublishedFingerprint = ""
                        lastPublishedPosMs = 0L
                        lastPublishedAtElapsedMs = 0L
                    }
                } else if (cfg.pausedSharing && !prevCfg.pausedSharing) {
                    cancelDebounce()
                    stopHeartbeat()
                    publishStopped(cfg)
                } else if (!cfg.pausedSharing && cfg.isComplete() &&
                    (prevCfg.pausedSharing || prevCfg.roomId != cfg.roomId)
                ) {
                    publishMutex.withLock {
                        lastPublishedFingerprint = ""
                        lastPublishedPosMs = 0L
                        lastPublishedAtElapsedMs = 0L
                    }
                    scheduleEmit()
                }
            }
        }
    }

    override fun onListenerConnected() {
        super.onListenerConnected()
        val mgr = getSystemService(Context.MEDIA_SESSION_SERVICE) as? MediaSessionManager ?: return
        sessionManager = mgr
        val component = ComponentName(this, MediaSessionAnchorService::class.java)
        try {
            mgr.addOnActiveSessionsChangedListener(sessionsListener, component, mainHandler)
            bindYtmController(mgr.getActiveSessions(component))
        } catch (_: SecurityException) {
            // Permission revoked mid-flight.
        }
    }

    override fun onListenerDisconnected() {
        try {
            sessionManager?.removeOnActiveSessionsChangedListener(sessionsListener)
        } catch (_: Exception) {
        }
        detachActiveController()
        cancelDebounce()
        stopHeartbeat()
        super.onListenerDisconnected()
    }

    override fun onDestroy() {
        try {
            sessionManager?.removeOnActiveSessionsChangedListener(sessionsListener)
        } catch (_: Exception) {
        }
        detachActiveController()
        cancelDebounce()
        stopHeartbeat()
        serviceScope.cancel()
        super.onDestroy()
    }

    private fun bindYtmController(controllers: List<MediaController>?) {
        val ytm = controllers?.firstOrNull { PackageFilter.isAllowedPackage(it.packageName) }
        if (ytm?.sessionToken == activeController?.sessionToken) {
            return
        }
        detachActiveController()
        if (ytm != null) {
            activeController = ytm
            ytm.registerCallback(controllerCallback, mainHandler)
        }
        scheduleEmit()
    }

    private fun detachActiveController() {
        activeController?.let {
            try {
                it.unregisterCallback(controllerCallback)
            } catch (_: Exception) {
            }
        }
        activeController = null
    }

    private fun cancelDebounce() {
        synchronized(jobLock) {
            debounceJob?.cancel()
            debounceJob = null
        }
    }

    private fun stopHeartbeat(currentJob: Job? = null) {
        val toCancel = synchronized(jobLock) {
            val job = heartbeatJob
            heartbeatJob = null
            if (job != null && job !== currentJob) job else null
        }
        toCancel?.cancel()
    }

    private fun scheduleEmit() {
        synchronized(jobLock) {
            debounceJob?.cancel()
            debounceJob = serviceScope.launch {
                delay(300)
                emitCurrentState(force = false)
            }
        }
    }

    private fun ensureHeartbeatRunning() {
        synchronized(jobLock) {
            if (heartbeatJob?.isActive == true) {
                return
            }
            heartbeatJob = serviceScope.launch {
                while (isActive) {
                    delay(HEARTBEAT_INTERVAL_MS)
                    if (currentConfig.pausedSharing) {
                        break
                    }
                    val keepRunning = emitCurrentState(force = true)
                    if (!keepRunning) {
                        break
                    }
                }
            }
        }
    }

    private suspend fun emitCurrentState(force: Boolean): Boolean {
        val callerJob = coroutineContext[Job]
        return publishMutex.withLock {
            val cfg = currentConfig
            if (cfg.pausedSharing || !cfg.isComplete()) {
                return@withLock false
            }

            val controller = activeController
            val meta = controller?.metadata
            val pb = controller?.playbackState

            when (pb?.state) {
                PlaybackState.STATE_SKIPPING_TO_NEXT,
                PlaybackState.STATE_SKIPPING_TO_PREVIOUS,
                PlaybackState.STATE_CONNECTING,
                PlaybackState.STATE_REWINDING,
                PlaybackState.STATE_FAST_FORWARDING,
                -> {
                    // Transient playback state: hold current presence without flashing "stopped".
                    return@withLock lastStatusSent == "playing"
                }
            }

            val title = clampText(meta?.getString(MediaMetadata.METADATA_KEY_TITLE)?.trim().orEmpty())
            val artist = clampText(
                (meta?.getString(MediaMetadata.METADATA_KEY_ARTIST)
                    ?: meta?.getString(MediaMetadata.METADATA_KEY_ALBUM_ARTIST))?.trim().orEmpty(),
            )
            val album = clampText(meta?.getString(MediaMetadata.METADATA_KEY_ALBUM)?.trim().orEmpty())
            val durationMs = (meta?.getLong(MediaMetadata.METADATA_KEY_DURATION) ?: 0L).coerceAtLeast(0L)
            val rawArt = meta?.getString(MediaMetadata.METADATA_KEY_ALBUM_ART_URI)
                ?: meta?.getString(MediaMetadata.METADATA_KEY_DISPLAY_ICON_URI)
            val artworkUrl = PackageFilter.sanitizeAllowedArtworkUrl(rawArt)
            val videoId = PackageFilter.extractValidVideoId(
                meta?.getString(MediaMetadata.METADATA_KEY_MEDIA_ID),
            )

            val status = when (pb?.state) {
                PlaybackState.STATE_PLAYING, PlaybackState.STATE_BUFFERING -> "playing"
                PlaybackState.STATE_PAUSED -> "paused"
                else -> "stopped"
            }

            if (title.isEmpty() || status == "stopped") {
                if (lastStatusSent != "stopped") {
                    publishStoppedLocked(cfg)
                }
                stopHeartbeat(callerJob)
                return@withLock false
            }

            val nowElapsed = SystemClock.elapsedRealtime()
            var posMs = (pb?.position ?: 0L).coerceAtLeast(0L)
            if (pb != null && pb.state == PlaybackState.STATE_PLAYING && pb.lastPositionUpdateTime > 0L) {
                val elapsed = (nowElapsed - pb.lastPositionUpdateTime).coerceAtLeast(0L)
                val speed = if (pb.playbackSpeed > 0f) pb.playbackSpeed else 1f
                posMs = (posMs + (elapsed * speed).toLong()).coerceAtLeast(0L)
            }
            if (durationMs > 0L && posMs > durationMs) {
                posMs = durationMs
            }

            val fp = "$status|$title|$artist|$album|$durationMs|$videoId|$artworkUrl"
            if (!force && fp == lastPublishedFingerprint) {
                if (status == "playing") {
                    val elapsedSincePublish = (nowElapsed - lastPublishedAtElapsedMs).coerceAtLeast(0L)
                    val expectedPosMs = lastPublishedPosMs + elapsedSincePublish
                    if (abs(posMs - expectedPosMs) <= SEEK_DRIFT_THRESHOLD_MS) {
                        ensureHeartbeatRunning()
                        return@withLock true
                    }
                } else {
                    return@withLock false
                }
            }

            val keyBytes = try {
                PayloadEncryptor.decodeKeyBase64Url(cfg.e2eeKey)
            } catch (_: Exception) {
                return@withLock false
            }

            val envelope = try {
                seq += 1
                val track = TrackState(
                    v = 1,
                    source = "android",
                    bootId = bootId,
                    seq = seq,
                    sentAtMs = System.currentTimeMillis(),
                    status = status,
                    title = title,
                    artist = artist,
                    album = album,
                    durationMs = durationMs,
                    positionMs = posMs,
                    videoId = videoId,
                    artworkUrl = artworkUrl,
                )

                val plaintext = track.toCanonicalJson().toByteArray(Charsets.UTF_8)
                if (plaintext.size > PayloadEncryptor.MAX_PLAINTEXT_BYTES) {
                    store.setSyncStatus("Sync error: Payload too large")
                    return@withLock false
                }

                val ttl = if (status == "playing") 300 else 20
                PayloadEncryptor.encrypt(
                    keyBytes,
                    cfg.roomId,
                    plaintext,
                    ttl,
                )
            } catch (e: Exception) {
                store.setSyncStatus("Sync error: ${RelayPublisher.safeErrorLabel(e)}")
                return@withLock false
            } finally {
                keyBytes.fill(0)
            }

            val res = publisher.publish(cfg, envelope)
            if (res.isSuccess) {
                lastPublishedFingerprint = fp
                lastStatusSent = status
                lastPublishedPosMs = posMs
                lastPublishedAtElapsedMs = nowElapsed
                store.setSyncStatus("Synced (${formatTime()})")
            } else {
                store.setSyncStatus("Sync error: ${RelayPublisher.safeErrorLabel(res.exceptionOrNull())}")
            }

            if (status == "playing") {
                ensureHeartbeatRunning()
                true
            } else {
                stopHeartbeat(callerJob)
                false
            }
        }
    }

    private suspend fun publishStopped(cfg: RelayConfig) {
        publishMutex.withLock {
            if (lastStatusSent != "stopped") {
                publishStoppedLocked(cfg)
            }
        }
    }

    private suspend fun publishStoppedLocked(cfg: RelayConfig, updateStatus: Boolean = true) {
        if (!cfg.isComplete()) return
        val keyBytes = try {
            PayloadEncryptor.decodeKeyBase64Url(cfg.e2eeKey)
        } catch (_: Exception) {
            return
        }
        seq += 1
        val stopped = TrackState(
            v = 1,
            source = "android",
            bootId = bootId,
            seq = seq,
            sentAtMs = System.currentTimeMillis(),
            status = "stopped",
            title = "",
            artist = "",
            album = "",
            durationMs = 0L,
            positionMs = 0L,
        )
        val envelope = try {
            PayloadEncryptor.encrypt(
                keyBytes,
                cfg.roomId,
                stopped.toCanonicalJson().toByteArray(Charsets.UTF_8),
                20,
            )
        } catch (_: Exception) {
            return
        } finally {
            keyBytes.fill(0)
        }
        val res = publisher.publish(cfg, envelope)
        if (res.isSuccess) {
            lastStatusSent = "stopped"
            lastPublishedFingerprint = ""
            lastPublishedPosMs = 0L
            lastPublishedAtElapsedMs = 0L
            if (updateStatus) {
                store.setSyncStatus("Cleared (${formatTime()})")
            }
        }
    }

    private fun clampText(value: String, maxChars: Int = MAX_TEXT_CHARS): String {
        if (value.length <= maxChars) return value
        var end = maxChars
        if (end > 0 && Character.isHighSurrogate(value[end - 1])) {
            end -= 1
        }
        return value.substring(0, end)
    }

    private fun formatTime(): String {
        return SimpleDateFormat("HH:mm:ss", Locale.US).format(Date())
    }

    companion object {
        private const val HEARTBEAT_INTERVAL_MS = 90_000L
        private const val SEEK_DRIFT_THRESHOLD_MS = 3_000L
        private const val MAX_TEXT_CHARS = 128
    }
}
