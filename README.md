Weeboo Launcher - bản dựng lại (Electron) v0.2
===============================================

Bản rebuild của Weeboo Launcher gốc (Flutter) dựa trên blueprint
phân tích bằng AOTopsy (xem ../weeboo_re/blueprint/BLUEPRINT.md).

Chạy app
--------
    npm start
(hoặc double-click start.bat)

Build portable .exe (kết quả ở dist\WeebooLauncher-Portable.exe)
---------------------------------------------------------------
    npx electron-builder --win portable

Game đã sở hữu dùng tài khoản Steam của bạn (từ 30/10)
------------------------------------------------------
Cài đặt → "Tài khoản Steam của tôi": nhập username/password Steam (password mã hoá DPAPI qua
safeStorage, giống authToken). Game có badge "Sở hữu" (my-games access_status=owned) bấm Chơi sẽ
BỎ QUA play-request/lock_online → không dính giới hạn "10 người chơi/24h" của tài khoản thuê:
đóng Steam, ghi AutoLoginUser/RememberPassword, chạy steam.exe -login <user> <pass> -applaunch
<app_id>. Steam chỉ cho một phiên mỗi tài khoản nên máy khác đang đăng nhập sẽ bị đá ra. Trước khi
mở vẫn sync save (WCS) như luồng thuê và bật watcher backup khi thoát game. Game chưa cấu hình
hoặc không sở hữu thì vẫn chạy luồng thuê cũ. Để trống username rồi Lưu = xoá tài khoản.

Quy tắc save (v0.4.2)
---------------------
Mục tiêu: không mất tiến trình thật, không để save mới/trống thay save thật.
- Mỗi máy + account + game ghi lại save trên máy dựa trên bản cloud nào
  (%LOCALAPPDATA%\WeebooLauncher\save-<appid>.json). Không so ngày sửa file nữa. Khi bấm Chơi:
  máy chưa có save → tự tải về; dựa trên bản mới nhất → giữ; bản cũ chưa chơi thêm → tự cập nhật; còn lại → HỎI
  (có ngày và dung lượng), bản bị thay được giữ lại trên cloud (old-*).
- Sync lỗi → hỏi Thử lại / Vẫn chơi / Huỷ, không tự mở game.
- Lần chơi không dựa trên bản mới nhất (vẫn chơi khi sync lỗi, mở game từ Steam khi cloud có save khác) được sao lưu
  thành bản riêng side-*: máy khác không tự tải về, lần bấm Chơi sau launcher hỏi dùng bản nào.
- Watcher chạy suốt khi đã đăng nhập (không cần bấm Chơi) và không bao giờ ghi save khi Steam đang chạy.
- Nút X ẩn xuống khay. Thoát hẳn ở menu khay; đang chơi hoặc chưa sao lưu xong thì có cảnh báo.
- Mở game khác: chờ sao lưu xong game trước (tối đa 3 phút rồi hỏi) mới tắt Steam.
- Tên file tiếng Việt, Trung... được giữ nguyên: tar.exe nén với tên UTF-8, launcher tự giải nén (tar.exe đổi dấu khi
  giải nén, hai save có thể đè nhau).
Test: node test_saves.js (Steam, registry, R2, Electron đều giả lập; chạy được khi đang chơi game).

Tính năng mới v0.2
------------------
1. LUỒNG CHƠI THẬT: nút Chơi gọi play-request (post_id + hwid),
   thanh phiên chơi hiện dưới cùng, heartbeat mỗi 60s (ping_minutes),
   phiên chạy ngầm (không có thanh trạng thái/nút Dừng); nhấn Esc hoặc bấm
   Chơi game khác → update-playtime (played_minutes) + unlock_online.
   HWID: UUID ổn định theo máy, sinh tự động lần đầu chạy.
2. CLOUD SAVE = WCS (port src/main/wcs.js từ D:\Ospace\Esta\Estalium\wcs\wcs.ps1):
   save = <SteamRoot>\userdata\<account>\<appid>\remote + đường dẫn ngoài theo
   src/main/savepaths.json (sinh từ Ludusavi manifest: `node gen_savepaths.js`,
   placeholder <winLocalAppData>/<winDocuments>/<storeUserId>/*; gói zip có wcs.json
   ánh xạ ext/<i> → placeholder nên khôi phục được trên máy/user khác), API riêng
   https://weeboo-cloud-save.onrender.com (Bearer = JWT WeePlay), kho
   steam-<appid>, không bao giờ xoá version.
   - Trước khi Chơi: sync (Steam đang đóng), xem mục "Quy tắc save" bên dưới. Khi ghi: kiểm size+sha256, sao lưu
     remote → *.wcsbak-*, ghi đè, gỡ remotecache.vdf. Steam hỏi Cloud Conflict → chọn LOCAL.
   - Sau khi game thoát (reg Apps\<appid>\Running 1→0): chờ 20s, nén remote
     (Compress-Archive), upload multipart baseVersion=latest, retry 10/30/60s.
   - Tab Lưu trữ đám mây: mọi game Steam trong thư viện, account/thư mục/số file trên máy, danh sách version
     (createdAtUtc, size), nút Sao lưu / Khôi phục từng bản.
   - Account: có username thì CHỈ dùng account mà chính Steam ghi cho username đó (config\loginusers.vdf hoặc
     config.vdf); chưa có thì đăng nhập Steam 1 lần để biết. Không có username: account đang đăng nhập → account
     thấy gần nhất → thư mục userdata duy nhất có <appid>. settings.steamAccounts cũ có thể sai, không dùng nữa.
   Test: npx electron test_wcs.js (appId giả 999999, Steam phải đóng).
3. THÔNG BÁO: chuông trên titlebar, badge số chưa đọc, panel danh sách,
   click từng mục = mark-read, nút Đọc tất cả (mark-all-read).
4. BẢO MẬT: authToken được mã hóa DPAPI qua safeStorage của Electron
   (giống secure storage của app gốc). HWID lưu trong settings.json.
5. ĐÓNG GÓI: electron-builder cấu hình sẵn, target portable (1 file exe).
6. ẨN GAME: nút ✕ trên card trong "Game của tôi" xoá game khỏi danh sách
   (lưu cục bộ settings.hiddenGames — API không có endpoint xoá). Khôi phục
   tất cả trong Cài đặt → "Game đã ẩn". Test: chạy app với
   --remote-debugging-port=9333 rồi `node test_hide.js`.
7. KHO GAME: tải toàn bộ store (100 game/trang, chạy nền tới hết, ~1260 game)
   + ô tìm kiếm lọc theo tên, hiện đếm "x/tổng".
   Test: `node test_store.js` (cùng cách chạy như trên).

Tính năng từ v0.1
-----------------
- Frameless window + titlebar, tray icon, single instance
- Store thật: store-games (đã bỏ banner + chip thể loại), modal chi tiết
- Đăng nhập JWT thật (username/email + password), lưu session, auto-login
- "Game của tôi": profile-stats (ví, Xu, rank, level, XP), my-games
  (badge Sở hữu/Đang thuê, giờ chơi, nút Chơi)
- i18n 4 ngôn ngữ vi/en/ru/zh (đã bỏ tab Co-op), autostart, hotkey Ctrl+Alt+W, notify, toast

API gốc đã map: 79 endpoint (blueprint). Các endpoint đang nối:
auth/token, my-games, profile-stats, store-games,
play-request, heartbeat, update-playtime,
notifications/list|mark-read|mark-all-read,
cloud-save/presign|confirm-upload|commit|download|files

Cấu trúc
--------
    main.js            main process: window, tray, IPC, hwid, safeStorage,
                       ludusavi runner, dir walker, raw HTTP/PUT upload
    preload.js         contextBridge API cho renderer
    src/main/api.js    HTTP client (bypass CORS)
    src/main/settings.js  settings.json trong userData (Weeboo Launcher)
    renderer/          UI: index.html, styles.css, app.js, i18n.js
    assets/icon.png    icon sinh tự động (gen_icon.js)

Tự đăng nhập + cài một dòng trên máy thuê
----------------------------------------
settings.json có khoá `autoLogin: {username, password}` → lúc khởi động, nếu chưa
có token thì app tự gọi jwt-auth/token và vào thẳng "Game của tôi".
`setup-launcher.ps1` (gist thienauris/9b71879c…, exe ở GitHub Release
thienauris/weeboo-launcher v0.2 VÀ Vercel Blob store `weeboo-launcher-cdn` (team PinguIQ, sin1, nguồn ưu tiên);
cập nhật: `gh release upload v0.2 dist/WeebooLauncher-Portable.exe --clobber`, upload lại Blob bằng
@vercel/blob put (token = env BLOB_READ_WRITE_TOKEN của project pinguiq-admin), đổi `$ExeSha` trong script
và `gh gist edit 9b71879c9d7c5fae20e2da3163f1f197 -f setup-launcher.ps1 setup-launcher.ps1`): tải exe
về C:\wcs (đổi `$ExeUrl` thành nơi bạn host file exe ~100MB), ghi autoLogin vào
%APPDATA%\Weeboo Launcher\settings.json (bỏ authToken cũ vì DPAPI theo máy),
rồi mở app. Test: `node test_autologin.js`.

Xoá bản lưu trên đám mây (từ 29/10)
-----------------------------------
Launcher vẫn KHÔNG tự xoá bản save nào; chỉ xoá khi người dùng bấm (có hộp xác nhận). Tab Lưu trữ đám mây:
nút "Xoá" từng bản (versions/<v>.zip + metadata/<v>.* cũ của Render) và "Xoá khỏi đám mây" (mọi thứ dưới
steam-<appid>/ và shader-<appid>/, nên game "· Cloud" biến khỏi danh sách). appId/versionId được kiểm định dạng
trong wcs.js để prefix không thể bị nới thành mọi game. Bản manual-* trên GitHub Release không xoá được từ app.
Test: node test_delete.js.

Cache shader (từ 29/10, sau khi bản cũ bên dưới bị gỡ 21/10)
------------------------------------------------------------
Mục đích: máy thuê bị reset nên game phải "Compiling Shaders" lại từ đầu (Phantom Blade Zero ~30 phút,
cache 6.6 GB thô / 3.8 GB nén, gần hết nằm ở NVIDIA\DXCache\*e20dbc89.nvph). Code: wcs.js (shaderBackup/Restore).
- Gom file ghi từ lúc game chạy (bấm tay: từ lúc bật máy) trong %LOCALAPPDATA%\{NVIDIA\DXCache|GLCache,
  AMD\DxCache|DxcCache|VkCache, Intel\ShaderCache, D3DSCache} và %LOCALAPPDATA%\*\Saved (trừ SaveGames, Logs,
  *Crash*), bỏ file bị app khác khoá. Nén thẳng bằng tar -T, đếm lại số file trong zip trước khi upload.
- R2: users/639/games/shader-<appid>/<GPU>_<driver>/<versionId>.zip, 1 bản mỗi GPU+driver (bản cũ bị xoá sau khi
  upload xong), vì cache chỉ dùng được trên đúng GPU + driver. Giới hạn 5 GB/gói (một lần PUT).
- Tab Lưu trữ đám mây: "Sao lưu shader" (bấm lần đầu = bật tự động cho game đó) và "Tải shader về" (thoát game
  trước). Sau đó watcher tự upload khi thoát game, CHỈ khi máy này đã tải bản mới nhất về (marker
  %LOCALAPPDATA%\WeebooLauncher\shader-<appid>.json), để cache thiếu không đè bản đầy đủ. Không đổi thì không upload.
- Test: node test_shader.js (máy dev thiếu bsdtar: đặt WCS_TAR=Git tar.exe, TAR_OPTIONS=--force-local).

Lịch sử: cache shader bản 13-21/10 (đã gỡ)
------------------------------------------
Kho cloud riêng `shader-<appid>`. Khi game thoát (sau khi sao lưu save) gom:
steamapps\shadercache\<appid>, thư mục `Saved` của game (suy từ savepaths.json,
chứa PSO cache của Unreal) và cache driver (Intel\ShaderCache, NVIDIA\DXCache|GLCache,
AMD\DxCache|GLCache, D3DSCache) nhưng CHỈ file thay đổi từ lúc game chạy. Trước khi
Chơi: tải bản mới nhất và GỘP vào (không ghi đè file mới hơn), đánh dấu
%LOCALAPPDATA%\WeebooLauncher\shader-<appid>.txt để không tải lại trên cùng máy.
Chỉ có tác dụng khi máy thuê sau cùng GPU + driver. Test nằm trong test_wcs.js.
Nén/giải nén bằng C:\Windows\System32\tar.exe (bsdtar, không giới hạn 2 GB như Compress-Archive; test_bigzip.js),
upload stream từng phần; gói shader timeout 30 phút (request thường 2 phút); bỏ Savedogs|crashes|screenshots|demos v� file >1 gb. Tab Lưu trữ đám mây có
nhật ký 20 sự kiện WCS gần nhất (#cs-log) vì toast 12s vẫn dễ lỡ.
Gói shader là DELTA: mỗi bản chỉ chứa file mới/đổi + `index` toàn bộ (key "<placeholder>|<rel>"
→ {size, mtime, v=versionId chứa file}); index mới nhất cache ở
%LOCALAPPDATA%\WeebooLauncher\shader-<appid>.json nên lần sau chỉ upload vài file (giây).
Không có file mới → không upload. Nén store (không deflate). Restore tải bản mới nhất rồi
các bản mà index tham chiếu; bản bị API prune thì bỏ qua và bản backup sau tự upload lại.
API giới hạn request 30 MB (Kestrel → HTTP 413) và tự xoá bớt còn 13 bản/kho, nên gói shader
được chia thành PHẦN ≤25 MB, mỗi phần một kho riêng `shader-<appid>-p<N>` (1 bản, không bị xoá);
kho đầu `shader-<appid>` chỉ chứa wcs.json với index {size, mtime, r=kho, v=version}.
Có tiến độ "phần x/y" trong tab Lưu trữ đám mây. File đơn >25 MB bị bỏ qua (đếm `skipped`).
File >25 MB (NVIDIA .nvph 2 GB cấp phát sẵn, đo 13/10) được cắt thành mảnh `<rel>.wcspartN`
(index: entry cả file {size,mtime,pieces} + entry `key#N` cho từng mảnh), nén deflate vì phần
lớn là số 0 (4 GB → ~1,7 GB); khôi phục ghép lại. Cache driver quét cả thư mục NVIDIA/AMD/Intel.
Tối ưu 13/10: mảnh toàn số 0 của file cấp phát sẵn không upload (index {zero:true,size},
khôi phục ghi lại số 0); upload/download 4 phần song song (cfg.parallel).
Từ 13/10 chiều: gói shader nằm trên Vercel Blob (store weeboo-launcher-cdn, cùng nơi host exe)
thay vì API Render: wcs/shader/<appid>/<versionId>-<i>.zip (phần ≤100 MB) + head-<versionId>.json
(index). Head bất biến, tìm bản mới nhất qua list API (CDN cache object ghi đè tới 60s).
Token read-write của store nằm trong wcs.js (BLOB). Nút "Sao lưu lại toàn bộ cache shader" tạo
gói gốc mới từ máy hiện tại (full=true, bỏ index cũ). Save vẫn ở API Render.

Save trên Vercel Blob (từ 15/10)
-------------------------------
weeboo-cloud-save.onrender.com là dịch vụ của Weeboo và họ đã tạm dừng (503,
x-render-routing: suspend-by-user), các bản save cũ ở đó không lấy lại được. Save giờ ở
Blob: wcs/save/<appid>/<versionId>.zip, versionId = <utc>Z-<8 ký tự sha256>, list qua list
API (có phân trang cursor), không bao giờ xoá. Restore kiểm size + sha256 prefix.
Nhiều game trên một tài khoản thuê (15/10): watcher theo dõi MỌI app Steam đang chạy
(reg Apps\<id>\Running=1 qua runningApps), không chỉ game bấm Chơi. Game mở từ Steam →
sync save + restore shader lúc khởi động, backup khi thoát. Ô chọn tab Lưu trữ đám mây
có thêm game đã cài trên máy (appmanifest_*.acf, tên "· Steam"). Test: node test_saves.js.
Kho Blob bị khoá 17/10 (hết hạn mức 1 GB free: store_suspended, cả đọc lẫn ghi 403).
Nguồn dự phòng: GitHub Release "saves" chứa gói save đóng tay bằng pack_manual_save.js,
tên steam-<appid>-manual-<YYYYMMDD>Z-<sha8>.zip; listVersions/downloadVersion đọc thêm
từ đó (công khai, không token). Cài đặt: GitHub Release trước, Blob sau. Test: node test_manual.js.
Từ 19/10: kho = Cloudflare R2 bucket `weeboo-cloud-saves` (account 36bf2606…, chính bucket mà
API Render của Weeboo từng ghi, nên 10 bản Gears, 11 Resonance… còn nguyên). Client SigV4 thuần
ở src/main/r2.js (key/secret nằm trong exe). Bố cục giữ nguyên của Render:
users/639/games/steam-<appid>/versions/<versionId>.zip; shader: users/639/games/shader-<appid>/
(<versionId>-<i>.zip + head-<versionId>.json). Đã xoá 464 object shader cũ kiểu Render (3 GB).
Vercel Blob không dùng nữa (store suspended); GitHub Release "saves" vẫn là nguồn dự phòng manual.
19/10: lúc boot gọi profile-stats; 401/403 (JWT Weeboo sống 7 ngày, "Expired token") → xoá token,
chạy autoLogin nếu có. updateUserCard tìm #btn-login hoặc #btn-logout (id bị hoán đổi theo trạng thái).
19/10: ẩn game (✕) giờ áp dụng cả tab Lưu trữ đám mây và watcher: settings.hiddenApps (app_id)
được ghi song song với hiddenGames (post_id); wcsOpts().hidden() cho watcher bỏ qua app đã ẩn
(không sync/backup). Khôi phục trong Cài đặt → "Game đã ẩn" xoá cả hai danh sách.
