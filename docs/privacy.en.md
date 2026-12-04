# GooDLNA Privacy Policy

[中文](privacy.md) | English

Effective date: December 4, 2026

GooDLNA ("the software") is developed by whyun. It is a cast receiver and media sharing tool for local networks that runs on Windows.

## What we collect

**Nothing.** The software has no accounts and contains no analytics, advertising or crash reporting components. It does not send any information to us or to third parties.

## What the software does on your PC

- **Local network communication**: the software announces itself on your local network (SSDP) so that phones and TVs on the same network can find it, receives cast commands over HTTP, and serves the files you choose to share. This communication stays within your local network.
- **Playing casts**: when a phone casts a video, the software passes the video address to the mpv player on this PC. The player fetches the content directly from that address (which may be a video service on the internet); this is determined by the casting app and the video service. The software does not record or relay this content.
- **Data stored locally**: the configuration (shared folders, device names and so on), device identifiers and the log are stored in `%APPDATA%\goodlna` and `%LOCALAPPDATA%\goodlna` on your PC and used only on this PC. Uninstalling the software or deleting these folders removes them.
- **Settings page**: the settings page is only served on `127.0.0.1` on this PC; other devices on the local network cannot open it.

## Files you share

Folders you add in the settings are available for browsing and playback by devices on the same local network. Only share files you are comfortable with others on your network seeing, and turn off media library sharing on public networks (cafés, hotel Wi-Fi).

## Contact

If you have questions, please open an issue at https://github.com/whyun-studio/goodlna/issues.

If this policy changes, we will update this page and its effective date.
