# Rebuild and restart the server with minimal downtime: build while the old
# one keeps running, then stop it, swap the binary and start the new one.
# Usage: .\restart.ps1        (logs go to data\server.log)
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
if (-not (Get-Command go -ErrorAction SilentlyContinue)) { $env:Path = "C:\Program Files\Go\bin;$env:Path" }
go build -o dist/questions-trading.new.exe ./cmd/server
if ($LASTEXITCODE) { exit 1 }
Get-Process questions-trading -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Milliseconds 200
Move-Item -Force dist/questions-trading.new.exe dist/questions-trading.exe
New-Item -ItemType Directory -Force data | Out-Null
# Keep the previous run's logs (they hold any crash trace) instead of overwriting them.
New-Item -ItemType Directory -Force data/logs | Out-Null
$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
foreach ($f in 'server.log', 'server.out.log') {
  if ((Test-Path data/$f) -and (Get-Item data/$f).Length) { Move-Item -Force data/$f "data/logs/$stamp-$f" }
}
# Start through WMI so the server is not inside the caller's job object: a
# process started from a Claude Code (or any terminal) session is killed with
# no log line when that session closes. cmd records the exit code, whatever ends it.
# WMI passes no environment, so cmd sets it. The admin password lives in
# data\admin_password.txt (gitignored) and is read from there, not put on the command line.
# /v:on so !errorlevel! and !time! are read when the server exits, not at start.
$cmd = 'cmd /v:on /c "set HOST=0.0.0.0& set PORT=3000& set DATA_DIR=./data& ' +
  '(if exist data\admin_password.txt set /p ADMIN_PASSWORD=<data\admin_password.txt)& ' +
  'dist\questions-trading.exe >>data\server.out.log 2>>data\server.log & ' +
  'echo !date! !time! exited with code !errorlevel! >>data\server.log"'
$r = Invoke-CimMethod Win32_Process -MethodName Create -Arguments @{ CommandLine = $cmd; CurrentDirectory = $PSScriptRoot }
if ($r.ReturnValue) { "could not start server (WMI code $($r.ReturnValue))"; exit 1 }
for ($i = 0; $i -lt 50; $i++) {
  try { Invoke-WebRequest -UseBasicParsing -TimeoutSec 1 http://127.0.0.1:3000/ | Out-Null; 'restarted'; exit 0 } catch { Start-Sleep -Milliseconds 100 }
}
'server did not come up; see data\server.log'; exit 1
