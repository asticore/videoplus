# Install on macOS

macOS 13 or later.

1. Download `macos.dmg` from the Releases page and open it.
2. Drag Video Plus to Applications.
3. Open Video Plus from Applications.

The app is not notarised yet. The first time, macOS blocks it. Allow it in **System Settings**, **Privacy & Security**.

Video Plus lives in the menu bar.

## FFmpeg

The app does not include FFmpeg. Install it with Homebrew:

```
brew install ffmpeg
```

Without FFmpeg, files your device already plays still play. Files it cannot play are not converted. Video Plus finds FFmpeg without a restart.

## Next

[First run](../first-run.md).

Not tested yet on macOS.
