package io.github.munshade.nekobeacon.ui

import android.content.Intent
import android.os.Bundle
import android.util.Size
import android.view.View
import android.view.WindowManager
import androidx.appcompat.app.AppCompatActivity
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.core.resolutionselector.ResolutionSelector
import androidx.camera.core.resolutionselector.ResolutionStrategy
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.core.content.ContextCompat
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.HybridBinarizer
import io.github.munshade.nekobeacon.R
import io.github.munshade.nekobeacon.crypto.PairingUriParser
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

class QrScannerActivity : AppCompatActivity() {
    private lateinit var previewView: PreviewView
    private lateinit var cameraExecutor: ExecutorService
    private var cameraProvider: ProcessCameraProvider? = null
    private val handled = AtomicBoolean(false)
    private var reusableYBuffer = ByteArray(0)

    private val qrReader = MultiFormatReader().apply {
        setHints(
            mapOf(
                DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE),
                DecodeHintType.TRY_HARDER to true,
                DecodeHintType.ALSO_INVERTED to true,
            ),
        )
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.setFlags(
            WindowManager.LayoutParams.FLAG_SECURE,
            WindowManager.LayoutParams.FLAG_SECURE,
        )
        setContentView(R.layout.activity_qr_scanner)

        val rootView = findViewById<View>(R.id.qr_root)
        ViewCompat.setOnApplyWindowInsetsListener(rootView) { view, windowInsets ->
            val bars = windowInsets.getInsets(WindowInsetsCompat.Type.systemBars())
            view.setPadding(bars.left, bars.top, bars.right, bars.bottom)
            windowInsets
        }

        previewView = findViewById(R.id.preview_view)
        cameraExecutor = Executors.newSingleThreadExecutor()
        startCamera()
    }

    override fun onDestroy() {
        try {
            cameraProvider?.unbindAll()
        } catch (_: Exception) {
        }
        cameraProvider = null
        cameraExecutor.shutdown()
        super.onDestroy()
    }

    private fun finishWithError(message: String) {
        setResult(RESULT_CANCELED, Intent().putExtra(EXTRA_ERROR, message))
        finish()
    }

    private fun startCamera() {
        val future = ProcessCameraProvider.getInstance(this)
        future.addListener(
            {
                if (isDestroyed || isFinishing) {
                    return@addListener
                }
                val provider = try {
                    future.get()
                } catch (_: Exception) {
                    finishWithError("Camera initialization failed. Paste the pairing link below.")
                    return@addListener
                }
                cameraProvider = provider

                val cameraSelector = try {
                    if (provider.hasCamera(CameraSelector.DEFAULT_BACK_CAMERA)) {
                        CameraSelector.DEFAULT_BACK_CAMERA
                    } else {
                        finishWithError("No rear camera available. Paste the pairing link below.")
                        return@addListener
                    }
                } catch (_: Exception) {
                    finishWithError("Unable to query device cameras. Paste the pairing link below.")
                    return@addListener
                }

                val preview = Preview.Builder().build().also {
                    it.setSurfaceProvider(previewView.surfaceProvider)
                }
                val resolutionSelector = ResolutionSelector.Builder()
                    .setResolutionStrategy(
                        ResolutionStrategy(
                            Size(1280, 720),
                            ResolutionStrategy.FALLBACK_RULE_CLOSEST_HIGHER_THEN_LOWER,
                        ),
                    )
                    .build()
                val analysis = ImageAnalysis.Builder()
                    .setResolutionSelector(resolutionSelector)
                    .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
                    .build()
                    .also {
                        it.setAnalyzer(cameraExecutor) { image ->
                            analyzeFrame(image)
                        }
                    }

                try {
                    provider.unbindAll()
                    provider.bindToLifecycle(
                        this,
                        cameraSelector,
                        preview,
                        analysis,
                    )
                } catch (_: Exception) {
                    finishWithError("Could not start camera preview. Paste the pairing link below.")
                }
            },
            ContextCompat.getMainExecutor(this),
        )
    }

    private fun analyzeFrame(image: ImageProxy) {
        try {
            if (handled.get()) return
            val width = image.width
            val height = image.height
            val needed = width * height
            if (width <= 0 || height <= 0) return

            val plane = image.planes.firstOrNull() ?: return
            val buffer = plane.buffer
            buffer.rewind()
            val limit = buffer.limit()
            val rowStride = plane.rowStride
            val pixelStride = plane.pixelStride

            if (reusableYBuffer.size != needed) {
                reusableYBuffer = ByteArray(needed)
            }

            if (pixelStride == 1 && rowStride == width) {
                if (limit < needed) return
                buffer.get(reusableYBuffer, 0, needed)
            } else if (pixelStride == 1) {
                for (row in 0 until height) {
                    val srcOffset = row * rowStride
                    if (srcOffset + width > limit) return
                    buffer.position(srcOffset)
                    buffer.get(reusableYBuffer, row * width, width)
                }
            } else {
                for (row in 0 until height) {
                    val rowBase = row * rowStride
                    val dstBase = row * width
                    for (col in 0 until width) {
                        val srcIdx = rowBase + col * pixelStride
                        if (srcIdx >= limit) return
                        reusableYBuffer[dstBase + col] = buffer.get(srcIdx)
                    }
                }
            }

            val source = PlanarYUVLuminanceSource(
                reusableYBuffer,
                width,
                height,
                0,
                0,
                width,
                height,
                false,
            )
            val bitmap = BinaryBitmap(HybridBinarizer(source))
            val text = qrReader.decodeWithState(bitmap).text
            if (!text.isNullOrBlank()) {
                // Validate NekoBeacon v2 URI before accepting so stray QR codes are ignored.
                PairingUriParser.parse(text)
                if (handled.compareAndSet(false, true)) {
                    runOnUiThread {
                        setResult(RESULT_OK, Intent().putExtra(EXTRA_PAIRING_URI, text))
                        finish()
                    }
                }
            }
        } catch (_: Exception) {
            // Frame did not contain a valid NekoBeacon QR code.
        } finally {
            qrReader.reset()
            image.close()
        }
    }

    companion object {
        const val EXTRA_PAIRING_URI = "pairing_uri"
        const val EXTRA_ERROR = "scanner_error"
    }
}
