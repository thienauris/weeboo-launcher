# ShaderSync

A small Windows exe that saves and restores the GPU driver and GTA V shader caches on a rented cloud gaming PC. Those machines are wiped after every session, so without it GTA V compiles its shaders every time you play.

It is pure Go and Win32. It never starts `powershell.exe`, `cmd.exe` or any script. It has no installer and runs without admin rights.

## Use it

1. Download `ShaderSync.exe` in the browser and double-click it **before** you start GTA V.
2. It reads the GPU and driver, then restores the newest matching cache from the cloud. The window shows progress. If the cloud has no cache for this GPU and driver yet, it says so and carries on.
3. Play. When GTA V exits, ShaderSync waits 20 seconds and then uploads the cache, but only if it changed. It only shows tray notifications, never a window over the game. Closing the window (X) keeps it running in the tray. Use **Quit** to stop it.

If the summary lists locked files you care about, close the programs holding them, or right-click `ShaderSync.exe` and choose **Run as administrator**.

Buttons: **Restore now**, **Back up now** (uploads even if this session did not restore first), **Open log**, **Quit**. The same actions are in the tray icon's right-click menu.

Log: `%LOCALAPPDATA%\ShaderSync\shadersync.log`.

## How it works

- **Cache key.** The key is `<gpu-name>/<driver-version>`, for example `NVIDIA-GeForce-RTX-5060/581.57`. Both come from the display adapter class in the registry (`HKLM\SYSTEM\CurrentControlSet\Control\Class\{4d36e968-...}`: `DriverDesc`, `DriverVersion`). The NVIDIA version is the last five digits of the Windows driver version (32.0.15.8157 becomes 581.57). A driver cache only works with the exact GPU and driver that wrote it, so each key has its own backups.
- **Storage.** Backups use the launcher's R2 bucket (`weeboo-cloud-saves`, same keys as `src/main/r2.js`) under `shadersync/<gpu>/<driver>/<UTC time>-<fingerprint>.zip`. The newest 3 are kept for each key.
- **Only changed caches are uploaded.** The fingerprint is a hash of every file's path, size and modified time. ShaderSync skips the upload when the fingerprint matches the last restore or backup, or the newest cloud copy.
- **A bad session cannot replace a good cache.** If the cloud has a cache for this key and this session did not restore it (for example because there was no network), the automatic backup after the game is skipped. **Back up now** overrides this.
- **Restore never deletes anything.** The archive is downloaded and every CRC is verified before any file is touched. Each file is written to a temporary name and then swapped in. Cache files that are not in the archive stay. If the newest archive is damaged, the next older one is tried.
- **Locked files.** Cache files are opened with `FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE`, so files the driver, a browser or Steam keep open are still copied. A sharing violation is retried 4 times. After that, ShaderSync tries once more with `FILE_FLAG_BACKUP_SEMANTICS` and `SeBackupPrivilege`, which also reads files held with no sharing at all, but only when ShaderSync runs as administrator. Only a file that fails all of that is skipped. On restore, a file another program has open is left as it is.
- **Backup summary.** After each backup, the window lists every cache folder with its file count and size, and names each skipped file, so you can screenshot it. The same summary goes into the log.
- **GTA V running.** **Restore now** refuses with "Close GTA V first, then Restore" while GTA V is running.
- **Network.** Uploads above 64 MB use multipart: each part is retried, and a failed upload is aborted, so the bucket never holds half an object. Downloads resume with HTTP Range. With no network, the error is shown and the app keeps running.
- **Game detection.** ShaderSync checks the process list every 3 seconds for `GTA5.exe`, `GTA5_BE.exe`, `GTA5_Enhanced.exe`, `GTA5_Enhanced_BE.exe` and `PlayGTAV.exe`. If GTA V is already running when ShaderSync starts, it does not restore (the driver has those files open) and starts in the tray only.

## Folders it covers

| Folder | What it is | Source |
| --- | --- | --- |
| `%LOCALAPPDATA%\NVIDIA\DXCache` | NVIDIA DirectX 11/12 shader cache. GTA V Legacy (DX11) and Enhanced (DX12) both compile into it. | Where current NVIDIA drivers write it; the launcher already backs it up (`SHADER_DIRS` in `src/main/wcs.js`) |
| `%LOCALAPPDATA%\NVIDIA\GLCache` | NVIDIA OpenGL/Vulkan shader cache | same as above |
| `%LOCALAPPDATA%Low\NVIDIA\PerDriverVersion\DXCache` | Where older NVIDIA drivers kept DXCache. Taken only if it exists. | older NVIDIA drivers |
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
