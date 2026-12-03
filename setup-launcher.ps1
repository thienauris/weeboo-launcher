# Weeboo Launcher (ban MyGo) - cai + tu dang nhap tren may thue. Chay MOT dong:
#   irm https://gist.githubusercontent.com/thienauris/9b71879c9d7c5fae20e2da3163f1f197/raw/setup-launcher.ps1 | iex
# Tai exe MyGo (~15 MB) tu GitHub Release. Ban Electron cu (100 MB): tag v0.4.1. May can Microsoft Edge WebView2.
$ErrorActionPreference = 'Continue'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$ExeUrls  = @(
  'https://github.com/thienauris/weeboo-launcher/releases/download/mygo-0.1/WeebooLauncher-MyGo.exe'
)
$ExeSha   = 'be5e4b5acaf25ebed0309797fa9d96a50b441cfdbf2e2a04b34dd1f5a600d509'   # doi khi upload exe moi (Get-FileHash)
$Username = 'Unithien'
$Password = 'Finalpass123@'

$Root = 'C:\wcs'
$Exe  = Join-Path $Root 'WeebooLauncher-Portable.exe'
$Cfg  = Join-Path $env:APPDATA 'Weeboo Launcher'
$Set  = Join-Path $Cfg 'settings.json'

function Say($m) { Write-Host ("[{0}] {1}" -f (Get-Date -f 'HH:mm:ss'), $m) }

New-Item -ItemType Directory $Root -Force | Out-Null
# Tai song song N phan (HTTP Range) roi ghep: GitHub gioi han toc do TUNG ket noi, may thue o xa rat cham.
function Get-Parallel($url, $dest, $parts = 8) {
  $len = 0
  $h = & curl.exe -sIL $url
  foreach ($l in $h) { if ($l -match '^Content-Length:\s*(\d+)') { $len = [long]$matches[1] } }
  if ($len -lt 1MB) { Say "khong doc duoc Content-Length -> tai 1 luong"; & curl.exe -L -# --retry 3 -o $dest $url; return }
  $chunk = [math]::Ceiling($len / $parts)
  $procs = @(); $files = @()
  for ($i = 0; $i -lt $parts; $i++) {
    $a = $i * $chunk; $b = [math]::Min($a + $chunk - 1, $len - 1)
    $f = "$dest.part$i"; $files += $f
    $procs += Start-Process curl.exe -ArgumentList @('-sL','--retry','5','--retry-delay','2','-r',"$a-$b",'-o',$f,$url) -NoNewWindow -PassThru
  }
  $t0 = Get-Date
  while (@($procs | Where-Object { -not $_.HasExited }).Count -gt 0) {
    Start-Sleep -Seconds 1
    $got = 0; foreach ($f in $files) { if (Test-Path $f) { $got += (Get-Item $f).Length } }
    $s = [int]((Get-Date) - $t0).TotalSeconds; if ($s -lt 1) { $s = 1 }
    Write-Host ("`r  {0,5:N1}% {1,6:N1} MB/s   " -f ($got * 100 / $len), ($got / 1MB / $s)) -NoNewline
  }
  Write-Host ''
  $out = [IO.File]::Create($dest)
  try { foreach ($f in $files) { $in = [IO.File]::OpenRead($f); $in.CopyTo($out); $in.Close() } } finally { $out.Close() }
  foreach ($f in $files) { Remove-Item $f -Force -ErrorAction SilentlyContinue }
  if ((Get-Item $dest).Length -ne $len) { Say "LOI: ghep file sai kich thuoc ($((Get-Item $dest).Length)/$len)"; Remove-Item $dest -Force }
}

# File do dang tu lan chay bi ngat (12:52 MAY#338: "NSIS integrity check failed") = KHONG co file. Chi tin SHA256.
function Exe-Ok { return (Test-Path $Exe) -and ((Get-FileHash $Exe -Algorithm SHA256).Hash -eq $ExeSha.ToUpper()) }
if (-not (Exe-Ok)) {
  # launcher cu dang chay giu khoa file exe -> tat truoc khi ghi de
  Get-Process -Name 'Weeboo Launcher','WeebooLauncher-Portable','Weeboo Launcher Trial' -ErrorAction SilentlyContinue | Stop-Process -Force
  Start-Sleep -Seconds 2
  Remove-Item $Exe -Force -ErrorAction SilentlyContinue
  Remove-Item "$Exe.part*" -Force -ErrorAction SilentlyContinue
  foreach ($u in $ExeUrls) {
    Say "tai launcher (8 luong) tu $($u.Split('/')[2])..."
    Get-Parallel $u $Exe
    if (Exe-Ok) { break }
    Say "nguon nay hong/thieu (SHA256 khong khop) -> thu nguon khac"
    Remove-Item $Exe -Force -ErrorAction SilentlyContinue
  }
  if (-not (Exe-Ok)) { Say "LOI: khong tai duoc launcher tu nguon nao. Chay lai lenh."; return }
  Say "da tai xong, SHA256 khop."
}

# ghi autoLogin vao settings.json (giu cac khoa khac neu da co). Khong BOM: app doc bang JSON.parse.
$j = @{}
if (Test-Path $Set) { try { $j = Get-Content $Set -Raw | ConvertFrom-Json } catch { $j = @{} } }
$o = [ordered]@{}
if ($j -is [pscustomobject]) { foreach ($p in $j.PSObject.Properties) { $o[$p.Name] = $p.Value } }
$o['autoLogin'] = @{ username = $Username; password = $Password }
$o.Remove('authToken'); $o.Remove('user')   # token cu (DPAPI cua may khac) khong doc duoc o day
New-Item -ItemType Directory $Cfg -Force | Out-Null
[IO.File]::WriteAllText($Set, ($o | ConvertTo-Json -Depth 5), (New-Object Text.UTF8Encoding($false)))
Say "da ghi autoLogin cho $Username"

Get-Process -Name 'Weeboo Launcher','WeebooLauncher-Portable','Weeboo Launcher Trial' -ErrorAction SilentlyContinue | Stop-Process -Force
# Dang nhap cu cua ban MyGo nam trong Windows Credential Manager: xoa de autoLogin luon thang.
& cmdkey.exe /delete:vn.weeboo.launcher.mygotrial/login 2>$null | Out-Null
Start-Process $Exe
Say "da mo launcher - se tu dang nhap."
