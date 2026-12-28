# MediaGrab

Android app: paste (or share) a video link, choose **MP4** or **MP3**, and download it to `Downloads/MediaGrab`.
Uses [yt-dlp + ffmpeg via youtubedl-android](https://github.com/yausername/youtubedl-android), so it works with YouTube and many other sites.

## Build the APK
Requires JDK 17+, Gradle 8.x and the Android SDK (platform 34, build-tools 34.0.0).

    echo "sdk.dir=/path/to/android-sdk" > local.properties
    gradle assembleRelease
    # -> app/build/outputs/apk/release/app-release.apk

## Install
Copy the APK to your phone, open it, and allow "Install unknown apps". Needs Android 7.0+.

## Notes
- First launch unpacks the engine (~100 MB, takes a moment).
- If downloads start failing, tap **Update download engine** (sites change often).
- Only download content you own or have permission to save.

## PC version (offline, Windows)
`desktop/` is a Go app: double-click `MediaGrab.exe`, it opens its UI in your browser (served from 127.0.0.1 only).
Tabs: **Download** (paste link, MP4/MP3) and **Library** (play, save, delete what you've downloaded).
Needs `tools/yt-dlp.exe`, `tools/ffmpeg.exe`, `tools/ffprobe.exe` next to the exe.

    cd desktop && GOOS=windows GOARCH=amd64 go build -ldflags "-s -w -H=windowsgui" -o MediaGrab.exe .
