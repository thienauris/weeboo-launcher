# Weeboo Launcher, bản thử Go/MyGo

Trả lời một câu hỏi: launcher viết bằng Go + [MyGo](https://github.com/egoist/mygo) v0.10.0 có tải về, mở, đăng nhập và vào game được trên máy thuê không? Bản Electron ở thư mục gốc không đổi.

Có: đăng nhập (cả `autoLogin`), Game của tôi, Chơi. **Không có lưu save đám mây**; launcher cảnh báo trước mỗi lần chơi.

## Thử trên máy thuê

1. Chép `Weeboo Launcher Trial.exe` vào máy và mở. File chưa ký nên SmartScreen có thể hỏi.
2. Nếu `setup-launcher.ps1` đã chạy trên máy đó, launcher tự đăng nhập. Nếu không thì đăng nhập tay.
3. Bấm **Chơi**. Khi chơi thì thu nhỏ launcher, đừng đóng: đóng là trả tài khoản thuê.
4. Có lỗi thì lấy log ở `%APPDATA%\Weeboo Launcher Trial\logs\trial.log` (không chứa mật khẩu).

Bản thử chỉ đọc `%APPDATA%\Weeboo Launcher\settings.json`, không ghi vào đó. Dữ liệu riêng nằm ở `%APPDATA%` và `%LOCALAPPDATA%\Weeboo Launcher Trial`; token nằm trong Windows Credential Manager.

Khác bản Electron: game đã sở hữu cũng chạy qua tài khoản thuê (không dùng "Tài khoản Steam của tôi"), và không có ẩn/gim game.

## Build và test

Cần Go 1.27.3 trở lên và CLI `mygo` v0.10.0, không cần npm hay bun. Chạy trong thư mục này:

```powershell
go test ./...
mygo build -platform windows/amd64 -skip-installer
```

File exe nằm ở `build/windows-amd64/`.

Bản mock dùng máy chủ giả và Steam giả, cửa sổ nằm ngoài màn hình. Nó đi qua các màn hình, chụp vào `WEEBOO_SHOTS` rồi thoát:

```powershell
go build -tags mock -o build/mock.exe .
$env:WEEBOO_SHOTS = "$PWD/screenshots"; ./build/mock.exe
```
