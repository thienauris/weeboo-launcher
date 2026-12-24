# ShaderSync

A small Windows exe that saves and restores GPU driver and game shader caches on a rented cloud gaming PC. Those machines are wiped after every session, so without it the game compiles its shaders every time you play. It started with GTA V and now works with any game, including GTA VI through the Vodka compatibility layer.

It is pure Go and Win32. It never starts `powershell.exe`, `cmd.exe` or any script. It has no installer and runs without admin rights.

## Use it

1. Download `ShaderSync.exe` in the browser and double-click it **before** you start the game. It restores the newest matching cache from the cloud, showing progress. If there is none yet, it says so and carries on.
2. First time only: press **Game...** and pick the game exe (or choose it from the running programs), then press **Find caches...**. There, use **Add game folder...** to pick the Vodka or game folder, tick the folders that hold the game's shader cache, and press **Save ticked folders**. The choice is saved next to the exe and in the cloud, so the next rental already knows it.
3. Play. When the game exits, ShaderSync waits until every game process has been gone for 60 seconds and then uploads the cache, but only if it changed. The window and the log say why a backup started ("Game exited at 17:20 after 45m", "Back up now pressed"). It only shows tray notifications, never a window over the game. Closing the window (X) keeps it in the tray. Use **Quit** to stop it.

If the summary lists locked files you care about, close the programs holding them, or right-click `ShaderSync.exe` and choose **Run as administrator**.

Buttons: **Restore now**, **Back up now** (uploads even if this session did not restore first), **Find caches...**, **Game...**, **Open log**, **Quit**. Restore, Back up and Open log are also in the tray icon's right-click menu.

Log: `%LOCALAPPDATA%\ShaderSync\shadersync.log`. Settings: `ShaderSync.json` next to the exe (or in `%LOCALAPPDATA%\ShaderSync` if that folder is read-only) and `shadersync/config.json` in the bucket. The newer of the two wins.

## How it works

- **Cache key.** The key is `<gpu-name>/<driver-version>`, for example `NVIDIA-GeForce-RTX-5060/581.57`. When a Vodka version can be read, it becomes `<gpu-name>/<driver-version>/vodka-<version>`, so a Vodka upgrade never restores a cache an older Vodka wrote. ShaderSync reads the version of any exe whose name contains "vodka", in the picked game exe's folder or the picked game folder (and one folder below). It uses the exe's file version, else a `vodka.version`, `VERSION`, `version.txt`, `version.json` or `vodka.json` file next to it, else the `vodka build version="..."` line Vodka logs at every start (newest `*.log` in `%LOCALAPPDATA%\app.skuza.vodka\logs`, `%APPDATA%\app.skuza.vodka\logs` or the data folder), else the version the last PC read for the same build. Real `vodka.exe` has no file version, but it carries a `VODKA-BUILD-ID:<commit>-<time>;` stamp; a log line for another build is ignored, and when no version is found at all the key uses `vodka-build-<commit>`. Without Vodka, the key is `<gpu>/<driver>`. A Vodka key with no backup yet restores the newest backup of the same GPU and driver under any other key (`<gpu>/<driver>` or another `vodka-*`), logged as a key migration; the first backup under the new key then replaces that one (expected once). Both come from the display adapter class in the registry (`HKLM\SYSTEM\CurrentControlSet\Control\Class\{4d36e968-...}`: `DriverDesc`, `DriverVersion`). The NVIDIA version is the last five digits of the Windows driver version (32.0.15.8157 becomes 581.57). A driver cache only works with the exact GPU and driver that wrote it, so each key has its own backups.
- **Vodka profile.** It is on by default as soon as `vodka.exe` is found: named in the Vodka launcher's settings, picked with **Game...**, in the picked game folder (or one folder below), beside a picked `vodka-launcher.exe`, among the running programs, in `%LOCALAPPDATA%\Programs\*`, or where the last PC had it. ShaderSync then backs up Vodka's cache together with NVIDIA DXCache and the other driver caches, under the same `<gpu>/<driver>/vodka-<version>` key (see Cache key for how the version is read). The cache folder is resolved in this order: (a) **Shader cache** in the launcher's Settings > Launcher > Folders, read from `paths.cacheDir` in `launcher-config.json` (beside a portable launcher, else `%APPDATA%\app.skuza.vodka`); (b) `LARP_CACHE_DIR`; (c) `%APPDATA%\app.skuza.vodka\cache`; (d) `cache` beside `vodka.exe`; (e) `%LOCALAPPDATA%\larp\cache`. (c) to (e) count only if the folder exists. When none does (a fresh rental), the folder the last PC used is taken, stored as `%APPDATA%\...` or `%VODKA%\cache` so it works under another user name or install path, else the launcher default. The window shows the path, its size, why it was chosen, and each subfolder's size. `shaders`, `pipelines` and the loose files are always backed up. `images` (patched copies of the game exe and DLLs, made again at every launch) is left out and listed unticked in **Find caches...**. `dstorage` (decoded DirectStorage textures, up to 16 GB) is backed up only while under 2 GB; otherwise it is listed unticked there too, with its size. The launcher's data folder (`app.skuza.vodka\data`: saves and settings) is never backed up unless you tick it. **Game...** has "Turn the Vodka profile off/on". ShaderSync never downloads or runs Vodka.
- **Storage.** Backups use the launcher's R2 bucket (`weeboo-cloud-saves`, same keys as `src/main/r2.js`) under `shadersync/<key>/<UTC time>-<fingerprint>.zip`. Only the newest backup is kept for each key. The new archive is uploaded and then checked in the bucket listing at its full size before the older one is deleted, so a failed upload never leaves the key without a backup. Multipart uploads under `shadersync/` left unfinished for more than 24 hours (a PC shut down mid-upload) are aborted after each backup.
- **Only changed caches are uploaded.** After each restore and backup, ShaderSync writes a manifest of every cache file (name, size, modified time); restored files get the archive's modified and creation times back. A backup compares the cache with it: nothing changed means "Cache unchanged since restore, nothing to upload". Otherwise the whole archive is uploaded and the log lists what was added, changed or removed. The archive also carries each file's NTFS creation time (`shadersync-meta/created.txt`), because Vodka lists the DXCache files it used by creation time (`pipelines\driver-cache-files.txt`, the launcher's "NVIDIA shader cache for VODKA" line).
- **A bad session cannot replace a good cache.** If the cloud has a cache for this key and this session did not restore it (for example because there was no network), the automatic backup after the game is skipped. **Back up now** overrides this.
- **Restore never deletes anything.** The archive is downloaded and every CRC is verified before any file is touched. Each file is written to a temporary name and then swapped in. Cache files that are not in the archive stay. If the newest archive is damaged, the next older one is tried.
- **Locked files.** Cache files are opened with `FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE`, so files the driver, a browser or Steam keep open are still copied. A sharing violation is retried 4 times. After that, ShaderSync tries once more with `FILE_FLAG_BACKUP_SEMANTICS` and `SeBackupPrivilege`, which also reads files held with no sharing at all, but only when ShaderSync runs as administrator. Only a file that fails all of that is skipped. On restore, a file another program has open is left as it is.
- **Backup summary.** After each backup, the window lists every cache folder with its file count and size, and names each skipped file, so you can screenshot it. The same summary goes into the log.
- **One job at a time.** Pressing **Back up now** or **Restore now** while a backup or restore runs shows "Backup already in progress" (or "Restore already in progress") and leaves the running job alone.
- **Game running.** **Restore now** refuses with "Close the game first, then Restore" while the watched game runs.
- **Network.** Uploads above 64 MB use multipart: each part is retried, and a failed upload is aborted, so the bucket never holds half an object. Downloads resume with HTTP Range. With no network, the error is shown and the app keeps running.
- **Game detection.** ShaderSync checks the process list every 3 seconds. The game counts as running while a watched exe runs (the exe picked with **Game...**, `vodka.exe` with the Vodka profile, and the GTA V defaults `GTA5.exe`, `GTA5_BE.exe`, `GTA5_Enhanced.exe`, `GTA5_Enhanced_BE.exe` and `PlayGTAV.exe`), any process one of them started (also after it exited), or any process whose exe is in the game folder from the Vodka launcher's settings. A session ends once all of them have been gone for 60 seconds; one that ran less than 2 minutes (the launcher starts `vodka.exe` for short jobs and restarts itself) is not backed up. No backup starts while the game runs, and an upload in progress stops when the game starts (it runs again after the game exits). If the game is already running when ShaderSync starts, it does not restore (the driver has those files open) and starts in the tray only.
- **Find caches.** Scans `%LOCALAPPDATA%`, `%APPDATA%`, `%LOCALAPPDATA%Low`, Documents, Saved Games, `%PROGRAMDATA%` and the picked game folder, 8 levels deep. A folder whose name contains cache, shader, pipeline, pso, vkcache or dxvk is listed as one entry. So is a folder holding `.cache`, `.pipeline`, `.vkpc`, `.dxvk-cache`, `.nvph`, `.toc`, `.foz` or `.pso` files (`.bin` only counts inside the game folder). Results are sorted newest first, with size and file count. Left out: the built-in folders below, empty folders, Temp, and browser, webview, Chromium-app, Windows and developer-tool caches. Ticked folders are stored relative to `%LOCALAPPDATA%` and the other known folders, so they point to the right place on a rental with another user name. Everything inside a ticked folder is backed up.

## Folders it covers

| Folder | What it is | Source |
| --- | --- | --- |
| `%LOCALAPPDATA%\NVIDIA\DXCache` | NVIDIA DirectX 11/12 shader cache. GTA V Legacy (DX11) and Enhanced (DX12) both compile into it. | Where current NVIDIA drivers write it; the launcher already backs it up (`SHADER_DIRS` in `src/main/wcs.js`) |
| `%LOCALAPPDATA%\NVIDIA\GLCache` | NVIDIA OpenGL/Vulkan shader cache | same as above |
| `%LOCALAPPDATA%Low\NVIDIA\PerDriverVersion\DXCache` | Where older NVIDIA drivers kept DXCache. Taken only if it exists. | older NVIDIA drivers |
| Vodka cache: the launcher's **Shader cache** setting, `LARP_CACHE_DIR`, `%APPDATA%\app.skuza.vodka\cache`, `<vodka.exe folder>\cache` or `%LOCALAPPDATA%\larp\cache` | Vodka's `shaders`, `pipelines` and `warm-manifest-v1.bin`; `dstorage` and `images` while under 2 GB together. Only with the Vodka profile on. | Vodka source: `launcher/src-tauri/src/config.rs`, `platform/windows/paths.rs`, `apps/larp/src/run.rs`; docs `shader-cache.md` |
| `%LOCALAPPDATA%\D3DSCache` | Windows Direct3D shader cache | Microsoft Direct3D; `src/main/wcs.js` |
| `<Steam library>\steamapps\shadercache\271590` and `\3240220` | Steam's shader pre-cache for GTA V Legacy (271590) and Enhanced (3240220). The library comes from the `SteamPath` and `InstallPath` registry values plus `steamapps\libraryfolders.vdf`. | Steam client layout |
| `%LOCALAPPDATA%\Rockstar Games\GTA V`, `...\GTAV Enhanced`, `...\GTA V Enhanced`, `Documents\Rockstar Games\GTA V`, `...\GTAV Enhanced` | Only files whose own name or parent folder says shader, pipeline or PSO, or that end in `.pso`, `.psocache`, `.pipelinecache`, `.shadercache` or `.dxcache` | See the note below |

Never backed up: `Profiles` (save games), `settings.xml`, `.ini`, `.cfg`, `.json`, logs and crash dumps.

**GTA V's own cache is not confirmed.** Rockstar does not document a game-side shader or PSO cache for Legacy or Enhanced. Save and settings guides put saves at `Documents\Rockstar Games\GTAV Enhanced\Profiles` and settings at `Documents\Rockstar Games\GTAV Enhanced\settings.xml`. One third-party guide says `%LOCALAPPDATA%\Rockstar Games\GTA V` holds a cache folder. So these folders are scanned for cache-named files only. In practice the driver caches above (DXCache, D3DSCache) are where the compiled shaders live. Exe names come from install listings of the Enhanced build (GTA5_Enhanced.exe, GTA5_Enhanced_BE.exe, PlayGTAV.exe). GTA5_BE.exe is Legacy's BattlEye launcher, added in September 2024.

## Build and test

Requires Go 1.27 or newer. Run in this folder:

```powershell
go test ./...
go build -trimpath -ldflags "-H windowsgui -s -w" -o build/ShaderSync.exe .
```

`rsrc_windows_amd64.syso` holds the icon, manifest and version info. To regenerate it, edit `winres/` and run `go run github.com/tc-hib/go-winres@latest make --arch amd64`. The icon is `mdi:cloud-sync` from Iconify (Material Design Icons, Apache-2.0). `tools/genicon` renders `winres/icon.svg` into the PNG sizes.

Tests that use the real bucket only run when you ask for them:

```powershell
$env:SHADERSYNC_R2 = "1"; go test -count=1 -run R2RoundTrip -v     # back up a fake cache under a _test key, restore it, delete it
$env:SHADERSYNC_R2 = "1"; go test -count=1 -run CleanTestKeys -v  # delete leftover shadersync/_test-* keys
```

To try the real exe without touching your own caches, set `SHADERSYNC_TEST_ROOT` to an empty folder. It then uses fake `Local`, `Docs` and `Steam` folders inside it and a `_test-` key. Clean up with `CleanTestKeys` afterwards.
