# Weeboo Launcher, bản thử Go/MyGo

Trả lời một câu hỏi: launcher viết bằng Go + [MyGo](https://github.com/egoist/mygo) v0.10.0 có tải về, mở, đăng nhập và vào game được trên máy thuê không? Bản Electron ở thư mục gốc không đổi.

Có: đăng nhập bằng mật khẩu, bằng Google hoặc `autoLogin`, Game của tôi, Chơi, lưu save đám mây theo đúng quy tắc của bản Electron 0.4.2. Chưa có: cửa hàng, nạp tiền, shader cache.

## Thử trên máy thuê

1. Chép `Weeboo Launcher Trial.exe` vào máy. **Thoát hẳn bản Electron ở khay hệ thống** rồi mở bản thử. File chưa ký nên SmartScreen có thể hỏi.
2. Nếu `setup-launcher.ps1` đã chạy trên máy đó, launcher tự đăng nhập. Nếu không thì đăng nhập tay.
3. Bấm **Chơi**. Nút X chỉ ẩn launcher xuống khay để còn sao lưu save khi thoát game. Chơi xong bấm **Dừng chơi**, hoặc **Thoát** ở khay, để trả tài khoản thuê.
4. Có lỗi thì lấy log ở `%APPDATA%\Weeboo Launcher Trial\logs\trial.log` (không chứa mật khẩu).

Bản thử chỉ đọc `%APPDATA%\Weeboo Launcher\settings.json`, không ghi vào đó. Dữ liệu riêng nằm ở `%APPDATA%` và `%LOCALAPPDATA%\Weeboo Launcher Trial`; token nằm trong Windows Credential Manager.

## Save

`wcs/` là `src/main/wcs.js` 0.4.2 viết lại bằng Go. Hai launcher dùng chung kho R2, định dạng gói save và file `%LOCALAPPDATA%\WeebooLauncher\save-<appid>.json`, nên sửa định dạng hay quy tắc thì phải sửa cả hai bên. `wcs/savepaths.json` là bản chép của `src/main/savepaths.json`.

Khi bản Electron cũng đang mở, bản thử không tắt Steam (không Chơi, không khôi phục) và nhường việc sao lưu. Nếu 5 phút sau khi thoát game vẫn chưa có bản mới trên đám mây thì bản thử tự sao lưu.

Khác bản Electron:

- Game đã sở hữu cũng chạy qua tài khoản thuê (không dùng "Tài khoản Steam của tôi"). Game đã ẩn ở bản Electron thì ẩn luôn ở đây, nhưng không ẩn/gim được từ đây.
- "Xoá khỏi đám mây" chỉ xoá save, không xoá shader.
- Tên file save có dấu hay chữ Trung được giữ nguyên. Bản Electron nén bằng `tar.exe` nên đổi các chữ đó thành `_`.

## Đăng nhập bằng Google

Trình duyệt mặc định mở trang đăng nhập của Google rồi trả kết quả về `127.0.0.1`; launcher gửi `id_token`, `access_token` và `email` tới `auth/google-login` để lấy token của Weeboo. Tên các trường này **chưa được xác nhận**: Weeboo không công bố. Nếu đăng nhập lỗi, dòng `google-login:` trong `trial.log` cho biết mã lỗi và tên các trường máy chủ trả về (không có token hay email).

## Build và test

Cần Go 1.27.3 trở lên và CLI `mygo` v0.10.0, không cần npm hay bun. Chạy trong thư mục này:

```powershell
go test ./...
mygo build -platform windows/amd64 -skip-installer
```

File exe nằm ở `build/windows-amd64/`.

So với `wcs.js` thật (cần node; `WCS_JS` là một bản checkout launcher từ 0.4.2):

```powershell
$env:WCS_JS = "D:\...\weeboo-launcher"; go test ./wcs
$env:WCS_R2 = "1"; go test ./wcs -run OldPacks -v   # đọc mọi gói cũ trên R2 (268 MB), không ghi
```

Bản mock dùng máy chủ, kho save và Steam giả, cửa sổ nằm ngoài màn hình. Nó đi qua các màn hình, chụp vào `WEEBOO_SHOTS` rồi thoát:

```powershell
go build -tags mock -o build/mock.exe .
$env:WEEBOO_SHOTS = "$PWD/screenshots"; ./build/mock.exe
```
