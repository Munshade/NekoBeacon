package io.github.munshade.nekobeacon.ui

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.view.View
import android.view.WindowManager
import android.widget.Button
import android.widget.EditText
import android.widget.Switch
import android.widget.TextView
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AlertDialog
import androidx.appcompat.app.AppCompatActivity
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import io.github.munshade.nekobeacon.R
import io.github.munshade.nekobeacon.crypto.PairingUriParser
import io.github.munshade.nekobeacon.crypto.PayloadEncryptor
import io.github.munshade.nekobeacon.crypto.TrackState
import io.github.munshade.nekobeacon.network.RelayPublisher
import io.github.munshade.nekobeacon.storage.RelayConfig
import io.github.munshade.nekobeacon.storage.SecureConfigStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import java.util.UUID

class MainActivity : AppCompatActivity() {
    private val uiScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val publisher = RelayPublisher.shared
    private lateinit var store: SecureConfigStore

    private lateinit var tvPermissionStatus: TextView
    private lateinit var tvBatteryStatus: TextView
    private lateinit var tvSyncStatus: TextView
    private lateinit var tvPairingFeedback: TextView
    private lateinit var tvRestrictedToggle: TextView
    private lateinit var restrictedHelpBox: View
    private lateinit var switchPause: Switch
    private lateinit var etPairingInput: EditText
    private lateinit var btnUnpair: Button

    private var suppressSwitchEvent = false

    private val qrLauncher = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { res ->
        if (res.resultCode == RESULT_OK) {
            val uri = res.data?.getStringExtra(QrScannerActivity.EXTRA_PAIRING_URI).orEmpty()
            if (uri.isNotBlank()) {
                applyPairingUri(uri)
            }
        } else {
            val err = res.data?.getStringExtra(QrScannerActivity.EXTRA_ERROR).orEmpty()
            if (err.isNotBlank()) {
                tvPairingFeedback.text = err
            }
        }
    }

    private val cameraPermLauncher = registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) {
            qrLauncher.launch(Intent(this, QrScannerActivity::class.java))
        } else {
            tvPairingFeedback.text = "Camera permission denied. You can still paste the pairing link below."
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.setFlags(
            WindowManager.LayoutParams.FLAG_SECURE,
            WindowManager.LayoutParams.FLAG_SECURE,
        )
        setContentView(R.layout.activity_main)

        val rootView = findViewById<View>(R.id.main_root)
        val baseLeft = rootView.paddingLeft
        val baseTop = rootView.paddingTop
        val baseRight = rootView.paddingRight
        val baseBottom = rootView.paddingBottom
        ViewCompat.setOnApplyWindowInsetsListener(rootView) { view, windowInsets ->
            val bars = windowInsets.getInsets(WindowInsetsCompat.Type.systemBars())
            view.setPadding(
                baseLeft + bars.left,
                baseTop + bars.top,
                baseRight + bars.right,
                baseBottom + bars.bottom,
            )
            windowInsets
        }

        store = SecureConfigStore.getInstance(applicationContext)
        tvPermissionStatus = findViewById(R.id.tv_permission_status)
        tvBatteryStatus = findViewById(R.id.tv_battery_status)
        tvSyncStatus = findViewById(R.id.tv_sync_status)
        tvPairingFeedback = findViewById(R.id.tv_pairing_feedback)
        tvRestrictedToggle = findViewById(R.id.tv_restricted_toggle)
        restrictedHelpBox = findViewById(R.id.restricted_help_box)
        switchPause = findViewById(R.id.switch_pause)
        etPairingInput = findViewById(R.id.et_pairing_input)
        btnUnpair = findViewById(R.id.btn_unpair)

        findViewById<Button>(R.id.btn_notification_settings).setOnClickListener {
            openSettingsOrAppInfo(Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS))
        }

        tvRestrictedToggle.setOnClickListener {
            val expanding = restrictedHelpBox.visibility != View.VISIBLE
            restrictedHelpBox.visibility = if (expanding) View.VISIBLE else View.GONE
            tvRestrictedToggle.setText(
                if (expanding) R.string.restricted_toggle_open else R.string.restricted_toggle_closed,
            )
        }

        findViewById<Button>(R.id.btn_app_info).setOnClickListener {
            openAppInfo()
        }

        findViewById<Button>(R.id.btn_battery_settings).setOnClickListener {
            openSettingsOrAppInfo(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS))
        }

        findViewById<Button>(R.id.btn_scan_qr).setOnClickListener {
            if (ContextCompat.checkSelfPermission(this, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) {
                qrLauncher.launch(Intent(this, QrScannerActivity::class.java))
            } else {
                cameraPermLauncher.launch(Manifest.permission.CAMERA)
            }
        }

        btnUnpair.setOnClickListener {
            AlertDialog.Builder(this)
                .setTitle("Unpair Device?")
                .setMessage("This removes your saved pairing keys and stops syncing with your PC.")
                .setPositiveButton("Unpair") { _, _ ->
                    uiScope.launch {
                        try {
                            store.clearPairing()
                            tvPairingFeedback.text = "Device unpaired."
                        } catch (e: Exception) {
                            tvPairingFeedback.text = "Failed to unpair: ${e.message ?: "storage error"}"
                        }
                    }
                }
                .setNegativeButton("Cancel", null)
                .show()
        }

        switchPause.setOnCheckedChangeListener { _, isChecked ->
            if (!suppressSwitchEvent) {
                uiScope.launch {
                    try {
                        store.setPausedSharing(isChecked)
                    } catch (e: Exception) {
                        tvPairingFeedback.text = "Failed to update pause setting: ${e.message ?: "storage error"}"
                    }
                }
            }
        }

        findViewById<Button>(R.id.btn_save_pairing).setOnClickListener {
            val raw = etPairingInput.text?.toString().orEmpty()
            applyPairingUri(raw)
        }

        uiScope.launch {
            store.configFlow.collect { cfg ->
                suppressSwitchEvent = true
                switchPause.isChecked = cfg.pausedSharing
                suppressSwitchEvent = false
                btnUnpair.visibility = if (cfg.isComplete()) View.VISIBLE else View.GONE
                if (cfg.isComplete() && tvPairingFeedback.text.isNullOrBlank()) {
                    tvPairingFeedback.text = "Paired to ${cfg.relayUrl}"
                }
            }
        }

        uiScope.launch {
            store.syncStatusFlow.collect { status ->
                tvSyncStatus.text = "Status: $status"
            }
        }
    }

    override fun onResume() {
        super.onResume()
        val enabled = packageName in NotificationManagerCompat.getEnabledListenerPackages(this)
        tvPermissionStatus.text = if (enabled) {
            "Granted (YouTube Music media session only)"
        } else {
            "Not granted yet"
        }
        if (enabled) {
            tvRestrictedToggle.visibility = View.GONE
            restrictedHelpBox.visibility = View.GONE
        } else {
            tvRestrictedToggle.visibility = View.VISIBLE
        }

        val pm = getSystemService(Context.POWER_SERVICE) as? PowerManager
        val unrestricted = pm?.isIgnoringBatteryOptimizations(packageName) == true
        tvBatteryStatus.text = if (unrestricted) {
            "Unrestricted (recommended)"
        } else {
            "Restricted (tap below to exempt NekoBeacon)"
        }
    }

    override fun onDestroy() {
        uiScope.cancel()
        super.onDestroy()
    }

    private fun openSettingsOrAppInfo(intent: Intent) {
        try {
            startActivity(intent)
        } catch (_: ActivityNotFoundException) {
            openAppInfo()
        }
    }

    private fun openAppInfo() {
        val intent = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS).apply {
            data = Uri.fromParts("package", packageName, null)
        }
        try {
            startActivity(intent)
        } catch (_: ActivityNotFoundException) {
            tvPairingFeedback.text = "Unable to open system Settings on this device."
        }
    }

    private fun applyPairingUri(raw: String) {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) {
            tvPairingFeedback.text = "Scan a QR code or paste a nekobeacon://pair link first."
            return
        }
        val parsed = try {
            PairingUriParser.parse(trimmed)
        } catch (e: Exception) {
            tvPairingFeedback.text = "Invalid pairing link: ${e.message}"
            return
        }

        uiScope.launch {
            try {
                etPairingInput.text.clear()
                tvPairingFeedback.text = "Sending verification handshake..."

                // Send the encrypted verification frame BEFORE persisting to DataStore so it
                // cannot race with MediaSessionAnchorService's live playback emit and clear a playing track.
                val cfg = RelayConfig(
                    relayUrl = parsed.relayUrl,
                    roomId = parsed.roomId,
                    publisherToken = parsed.publisherToken,
                    subHash = parsed.subHash,
                    e2eeKey = parsed.e2eeKey,
                    relayAccessKey = parsed.relayAccessKey,
                )
                val ping = TrackState(
                    v = 1,
                    source = "android",
                    bootId = "pair-" + UUID.randomUUID().toString(),
                    seq = 1L,
                    sentAtMs = System.currentTimeMillis(),
                    status = "stopped",
                    title = "",
                    artist = "",
                    album = "",
                    durationMs = 0L,
                    positionMs = 0L,
                )
                val keyBytes = PayloadEncryptor.decodeKeyBase64Url(parsed.e2eeKey)
                val env = try {
                    PayloadEncryptor.encrypt(
                        keyBytes,
                        parsed.roomId,
                        ping.toCanonicalJson().toByteArray(Charsets.UTF_8),
                        20,
                    )
                } finally {
                    keyBytes.fill(0)
                }
                val res = publisher.publish(cfg, env)
                store.savePairing(parsed)
                if (res.isSuccess) {
                    store.setSyncStatus("Paired with relay")
                    tvPairingFeedback.text = "Paired with relay! Play a track to sync."
                } else {
                    val err = RelayPublisher.safeErrorLabel(res.exceptionOrNull())
                    store.setSyncStatus("Paired (handshake retry pending: $err)")
                    tvPairingFeedback.text = "Pairing saved (handshake note: $err)."
                }
            } catch (e: Exception) {
                tvPairingFeedback.text = "Pairing failed: ${e.message ?: "unexpected error"}"
            }
        }
    }
}
