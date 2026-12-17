<img src="assets/icon.svg" width="64" height="64" alt="">

# GooDLNA

English | [中文](README.zh-CN.md)

A small DLNA/UPnP tool for Windows with two features:

- **Cast receiver**: tap "Cast" in a video app on your phone, choose this PC, and the video plays here in mpv.
- **Media server**: pick a few folders, and TVs, phones, VLC, Kodi and other players on your LAN can browse and play them. No library to build, no transcoding.

The interface is available in Chinese and English. By default it follows the Windows display language; change it under "Other → Language" on the settings page, or with `language = "en"` in the config file.

Two programs:

| Program | Use |
|---|---|
| `goodlna.exe` | Tray app. Lives in the notification area; settings open in your browser. For everyday use |
| `goodlna-cli.exe` | Command-line build. Runs from a config file, plus debugging tools such as `discover` and `cast`. Portable zip only; the Store version has just the tray app |

## Tray app

Double-click `goodlna.exe`.

- The GooDLNA icon appears in the notification area. **Left click** opens the settings page; **right click** shows the menu: open settings, media library, cast receiver, start with Windows, quit.
- The first run opens the settings page and turns on the cast receiver. Add shared folders, change names, the volume and the port, and read the log there.
- Launching `goodlna.exe` again does not start a second copy; it opens the settings page of the running one.

The settings page listens on a random port on `127.0.0.1` only and needs the token generated at each start; other devices on the LAN and other web pages cannot open it.

| File | Location |
|---|---|
| Config | `%APPDATA%\goodlna\goodlna.toml` |
| Device UUID / BOOTID | `%APPDATA%\goodlna\state.json` |
| Log | `%LOCALAPPDATA%\goodlna\goodlna.log` (rotated at 5 MB) |

If mpv cannot be found, the tray app only turns the cast receiver off and says so on the settings page; the media library keeps running.

## Casting from a phone

"Casting" on an Android phone can mean different technologies:

| What you do on the phone | Technology | Handled by |
|---|---|---|
| The "Cast / TV" button in a video app | DLNA push | GooDLNA cast receiver |
| "Cast" on a video in the gallery or file manager | usually DLNA push | GooDLNA cast receiver |
| "Wireless Projection" on a Huawei/Honor phone (mirrors the whole screen) | Huawei Cast+ | GooDLNA screen mirroring (experimental, see below) |
| "Screen cast / mirroring" on other phones | Miracast | Windows "Projecting to this PC", or scrcpy (mirrors the whole screen) |

### Using the cast receiver

1. Get mpv for Windows (e.g. the shinchiro builds; 0.38 or newer). Put `mpv.exe` next to `goodlna.exe` (or in an `mpv\` subfolder), add it to PATH, or set its path on the settings page. The Microsoft Store version includes mpv.
2. Turn on "Cast receiver" on the settings page or in the tray menu (command line: `-renderer`, or `[renderer] enabled = true` in the config file).
3. **Run GooDLNA on the desktop**: double-click it, use "Start with Windows", or a scheduled task set to "Run only when user is logged on".
   Do not start it over SSH, as a Windows service, or as a task that runs "whether user is logged on or not": those run in session 0, where the mpv window does not appear on the desktop. GooDLNA detects this and shows a warning.
4. With the phone and PC on the same LAN, pick the name you set in the phone's cast list.

While playing you can control mpv directly (space to pause, arrow keys to seek, scroll to change the volume); the phone's state follows. Closing the mpv window stops the cast.

Known limits:
- Whether a video app can cast to a generic DLNA receiver depends on the app: some only cast to their own TV apps or use private protocols, and some paid content blocks casting.
- iPhones use AirPlay, which GooDLNA does not support.

### Screen mirroring

**Huawei/Honor phones (experimental)**: GooDLNA can receive Huawei Cast+ screen mirroring directly; picture and sound play in mpv.

1. With the cast receiver on, turn on "Receive screen mirroring from Huawei/Honor phones (experimental)" in the cast receiver section of the settings page (config file: `[renderer] mirror = true`).
2. On the phone, open the control center, tap "Wireless Projection" and pick the name you set.
3. The PC shows a PIN; enter it on the phone.
4. When the phone turns landscape or switches to computer mode, the picture follows. Closing the mpv window or disconnecting on the phone ends the mirroring.

"Screen mirroring buffer" (400 ms by default, 0–2000) absorbs occasional Wi-Fi hiccups: more is smoother but adds delay; lower it on a good network. Mirroring uses UDP 5684, TCP 62110 and a few UDP media ports, so allow GooDLNA when the firewall asks.

For other phones:

- **Windows "Projecting to this PC"**: Settings → System → Optional features, add "Wireless Display", then enable it under Settings → System → Projecting to this PC. Needs a Wi-Fi adapter that supports Miracast.
- **scrcpy**: open source; mirrors an Android screen over USB or wireless debugging with very low latency (and audio on Android 11+). Needs USB or wireless debugging enabled on the phone.

## Command line

```powershell
goodlna-cli.exe -dir D:\Videos -dir E:\Music   # share folders
goodlna-cli.exe -renderer                      # cast receiver only
goodlna-cli.exe                                # use the config file (goodlna.toml next to the exe; see goodlna.example.toml)
goodlna-cli.exe -v                             # debug: log every SSDP / HTTP / SOAP request
```

| Flag | Meaning |
|---|---|
| `-config` | config file, default `goodlna.toml` next to the exe |
| `-dir` | folder to share, repeatable; overrides `[[share]]` in the config file |
| `-renderer` | turn on the cast receiver |
| `-mpv` | mpv path |
| `-name` | media server name shown on TVs |
| `-port` | HTTP port, default 8200 |
| `-state` | state file, default `%APPDATA%\goodlna\state.json` |
| `-v` | debug log |

The command line is stricter than the tray app: a missing shared folder or a missing mpv is an error.

### Testing without a phone: `cast`

A minimal cast controller that can stand in for a phone, and can also control any DLNA receiver (TVs, Kodi):

```powershell
goodlna-cli.exe cast list                                    # list cast receivers on the LAN
goodlna-cli.exe cast play -to Study http://.../video.mp4     # push a URL and play it
goodlna-cli.exe cast play -to Study D:\Videos\a.mkv          # push a local file (served over a temporary HTTP server until Ctrl+C)
goodlna-cli.exe cast pause -to Study                         # pause / resume / stop
goodlna-cli.exe cast seek -to Study 0:01:30
goodlna-cli.exe cast volume -to Study 40
goodlna-cli.exe cast status -to Study
```

`-to` matches a substring of the name and can be left out when there is only one receiver. Options go before the arguments.

## Troubleshooting

```powershell
goodlna-cli.exe discover                     # list the UPnP devices on the LAN
goodlna-cli.exe discover -st urn:schemas-upnp-org:device:MediaRenderer:1
goodlna-cli.exe discover -all-ifaces         # include interfaces treated as virtual
```

If the TV or phone cannot find this PC:

1. Make sure they are on the same LAN, and that the network is set to "Private" in Windows.
2. On first run, Windows Firewall asks whether to allow network access; choose "Allow". If you missed it, run as administrator:

   ```powershell
   netsh advfirewall firewall add rule name="goodlna HTTP" dir=in action=allow protocol=TCP localport=8200
   netsh advfirewall firewall add rule name="goodlna SSDP" dir=in action=allow protocol=UDP localport=1900
   ```

3. Proxies with a TUN mode (FlClash and others) can capture LAN multicast. Turn TUN off to test, or let `239.255.255.250` and the LAN bypass the proxy.

For the list of implemented and missing UPnP features, see the Chinese [README](README.zh-CN.md).

## Development

Needs Go 1.26+.

```powershell
go test ./...
$env:GOODLNA_MPV = 'C:\path\to\mpv.exe'; go test ./internal/player   # also run against a real mpv

pwsh scripts/build.ps1                          # build both exes into dist\ (with icon and version info)
pwsh scripts/package-msix.ps1 -Version X.Y.Z    # build the Microsoft Store MSIX (includes mpv)

go run ./cmd/genicons   # regenerate assets/icon.ico and the Store icons
```

User-facing text is written in pairs, `i18n.T("中文", "English")` in Go and `t(key)` with `internal/settings/web/assets/i18n.js` on the settings page. See [AGENTS.md](AGENTS.md) (Chinese) for conventions and the release process.

## License

GooDLNA is licensed under the [Apache License 2.0](LICENSE).

GooDLNA runs [mpv](https://mpv.io/) as a separate process and does not include mpv code. mpv is GPL-2.0+ (parts LGPL-2.1+); if you distribute mpv together with GooDLNA, you must include mpv's license and offer its source code.

"DLNA" is a trademark of the Digital Living Network Alliance. GooDLNA is not DLNA certified and is not affiliated with it.
