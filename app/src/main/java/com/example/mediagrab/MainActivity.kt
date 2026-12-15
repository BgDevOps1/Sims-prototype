package com.example.mediagrab

import android.Manifest
import android.content.ClipboardManager
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.os.Environment
import android.os.Handler
import android.os.Looper
import android.provider.MediaStore
import android.view.WindowManager
import android.widget.Button
import android.widget.EditText
import android.widget.ProgressBar
import android.widget.RadioButton
import android.widget.TextView
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import androidx.core.app.ActivityCompat
import androidx.core.content.ContextCompat
import com.yausername.ffmpeg.FFmpeg
import com.yausername.youtubedl_android.YoutubeDL
import com.yausername.youtubedl_android.YoutubeDLRequest
import java.io.File
import java.util.UUID

class MainActivity : AppCompatActivity() {

    private val ui = Handler(Looper.getMainLooper())

    private lateinit var urlInput: EditText
    private lateinit var radioMp3: RadioButton
    private lateinit var downloadButton: Button
    private lateinit var updateButton: Button
    private lateinit var progressBar: ProgressBar
    private lateinit var statusText: TextView

    @Volatile private var engineReady = false
    @Volatile private var busy = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)

        urlInput = findViewById(R.id.urlInput)
        radioMp3 = findViewById(R.id.radioMp3)
        downloadButton = findViewById(R.id.downloadButton)
        updateButton = findViewById(R.id.updateButton)
        progressBar = findViewById(R.id.progressBar)
        statusText = findViewById(R.id.statusText)

        findViewById<Button>(R.id.pasteButton).setOnClickListener {
            val clip = (getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager).primaryClip
            val text = clip?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.coerceToText(this)?.toString()
            if (text.isNullOrBlank()) toast("Clipboard is empty") else urlInput.setText(text.trim())
        }
        downloadButton.setOnClickListener { startDownload() }
        updateButton.setOnClickListener { updateEngine() }

        handleShareIntent(intent)
        initEngine()
        if (Build.VERSION.SDK_INT <= Build.VERSION_CODES.P) {
            ActivityCompat.requestPermissions(this, arrayOf(Manifest.permission.WRITE_EXTERNAL_STORAGE), 1)
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleShareIntent(intent)
    }

    /** Accepts links shared from YouTube / browser via the Android share sheet. */
    private fun handleShareIntent(intent: Intent?) {
        if (intent?.action == Intent.ACTION_SEND) {
            intent.getStringExtra(Intent.EXTRA_TEXT)?.let { shared ->
                val url = Regex("https?://\\S+").find(shared)?.value ?: shared
                urlInput.setText(url)
            }
        }
    }

    private fun initEngine() {
        setBusy(true, "Starting download engine (first launch unpacks ~100 MB)…")
        Thread {
            try {
                YoutubeDL.getInstance().init(application)
                FFmpeg.getInstance().init(application)
                engineReady = true
                ui.post { setBusy(false, "Ready. Paste a link and tap Download.") }
            } catch (e: Exception) {
                ui.post { setBusy(false, "Engine failed to start: ${e.message}") }
            }
        }.start()
    }

    private fun updateEngine() {
        if (!engineReady) return toast("Engine not ready yet")
        setBusy(true, "Updating yt-dlp…")
        Thread {
            val msg = try {
                val status = YoutubeDL.getInstance()
                    .updateYoutubeDL(application, YoutubeDL.UpdateChannel.STABLE)
                "Update result: ${status ?: "unknown"}"
            } catch (e: Exception) {
                "Update failed: ${e.message}"
            }
            ui.post { setBusy(false, msg) }
        }.start()
    }

    private fun startDownload() {
        val url = urlInput.text.toString().trim()
        if (!engineReady) return toast("Engine is still starting")
        if (!url.startsWith("http://") && !url.startsWith("https://")) {
            return toast("Enter a valid http(s) link")
        }
        if (Build.VERSION.SDK_INT <= Build.VERSION_CODES.P &&
            ContextCompat.checkSelfPermission(this, Manifest.permission.WRITE_EXTERNAL_STORAGE)
            != PackageManager.PERMISSION_GRANTED
        ) {
            ActivityCompat.requestPermissions(this, arrayOf(Manifest.permission.WRITE_EXTERNAL_STORAGE), 1)
            return toast("Grant storage permission, then tap Download again")
        }

        val audioOnly = radioMp3.isChecked
        val workDir = File(cacheDir, "dl-" + UUID.randomUUID()).apply { mkdirs() }
        setBusy(true, "Fetching video info…")
        progressBar.progress = 0

        Thread {
            try {
                val request = YoutubeDLRequest(url).apply {
                    addOption("--no-playlist")
                    addOption("--no-mtime")
                    addOption("-o", File(workDir, "%(title).80s.%(ext)s").absolutePath)
                    if (audioOnly) {
                        addOption("-x")
                        addOption("--audio-format", "mp3")
                        addOption("--audio-quality", "0")
                    } else {
                        // Prefer H.264/AAC in MP4 so it plays everywhere; fall back to best + remux.
                        addOption("-f", "bv*[ext=mp4]+ba[ext=m4a]/b[ext=mp4]/bv*+ba/b")
                        addOption("--merge-output-format", "mp4")
                    }
                }
                YoutubeDL.getInstance().execute(request, null) { progress, _, line ->
                    ui.post {
                        if (progress >= 0) progressBar.progress = progress.toInt()
                        statusText.text = line.trim().ifEmpty { statusText.text }.toString()
                    }
                }

                val result = workDir.listFiles()
                    ?.filter { it.isFile && (it.extension == "mp3" || it.extension == "mp4") }
                    ?.maxByOrNull { it.lastModified() }
                    ?: throw IllegalStateException("No output file was produced")

                ui.post { statusText.text = "Saving to Downloads…" }
                saveToDownloads(result, audioOnly)
                ui.post {
                    progressBar.progress = 100
                    setBusy(false, "Done! Saved to Downloads/MediaGrab:\n${result.name}")
                }
            } catch (e: Exception) {
                ui.post { setBusy(false, "Download failed: ${e.message?.take(400)}") }
            } finally {
                workDir.deleteRecursively()
            }
        }.start()
    }

    private fun saveToDownloads(file: File, audio: Boolean) {
        val mime = if (audio) "audio/mpeg" else "video/mp4"
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            val values = ContentValues().apply {
                put(MediaStore.Downloads.DISPLAY_NAME, file.name)
                put(MediaStore.Downloads.MIME_TYPE, mime)
                put(MediaStore.Downloads.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS + "/MediaGrab")
                put(MediaStore.Downloads.IS_PENDING, 1)
            }
            val resolver = contentResolver
            val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
                ?: throw IllegalStateException("Could not create file in Downloads")
            resolver.openOutputStream(uri)!!.use { out -> file.inputStream().use { it.copyTo(out) } }
            values.clear()
            values.put(MediaStore.Downloads.IS_PENDING, 0)
            resolver.update(uri, values, null, null)
        } else {
            val dir = File(
                Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS),
                "MediaGrab"
            ).apply { mkdirs() }
            file.copyTo(File(dir, file.name), overwrite = true)
        }
    }

    private fun setBusy(isBusy: Boolean, message: String) {
        busy = isBusy
        downloadButton.isEnabled = !isBusy
        updateButton.isEnabled = !isBusy
        statusText.text = message
        if (isBusy) window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        else window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
    }

    private fun toast(msg: String) = Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
}
