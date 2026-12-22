# Tests install.ps1 on Windows, against archives built by release.sh in dist\
# and served on localhost. CI runs it in PowerShell 7 and 5.1. It changes the
# user PATH, so run it on a throwaway machine.
$ErrorActionPreference = 'Stop'
Set-Location (Split-Path $PSScriptRoot)
if (-not $env:VERSION) { throw 'set VERSION to the version in dist' }

# RUNNER_TEMP, because TEMP on GitHub's runners is an 8.3 short path.
$temp = if ($env:RUNNER_TEMP) { $env:RUNNER_TEMP } else { [IO.Path]::GetTempPath() }
$work = Join-Path $temp ('kooper8-test-' + [Guid]::NewGuid())
New-Item -ItemType Directory -Path "$work\srv" | Out-Null
Copy-Item -Recurse dist "$work\srv\good"
Copy-Item -Recurse dist "$work\srv\bad"
Get-ChildItem "$work\srv\bad\*.zip" | ForEach-Object { Add-Content -Path $_.FullName -Value 'tampered' }

$port = 8765
$server = Start-Process python -ArgumentList '-m', 'http.server', $port, '--bind', '127.0.0.1', '--directory', "$work\srv" -PassThru -WindowStyle Hidden
try {
  $up = $false
  foreach ($i in 1..40) {
    try { Invoke-WebRequest -UseBasicParsing "http://127.0.0.1:$port/good/SHA256SUMS" | Out-Null; $up = $true; break } catch { Start-Sleep -Milliseconds 250 }
  }
  if (-not $up) { throw 'the test server did not start' }

  $script = Get-Content -Raw scripts\install.ps1
  $dir = "$work\a dir\bin"
  $exe = "$dir\kooper8.exe"
  $env:KOOPER8_VERSION = $env:VERSION
  $env:KOOPER8_INSTALL_DIR = $dir
  $env:KOOPER8_DOWNLOAD_URL = "http://127.0.0.1:$port/good"

  function Get-RawUserPath {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment')
    try { [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames') } finally { $key.Close() }
  }
  $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
  $key.SetValue('Path', "%USERPROFILE%\keep-me;$(Get-RawUserPath)", 'ExpandString')
  $key.Close()

  Invoke-Expression $script
  if ("$(& $exe version)" -notlike "*$env:VERSION*") { throw 'fresh install: wrong version' }
  if ((Get-Command kooper8).Source -ne $exe) { throw 'kooper8 is not on this session''s PATH' }
  if ((Get-RawUserPath) -notlike '%USERPROFILE%\keep-me;*') { throw 'the user PATH lost its %VARIABLES%' }
  Write-Host 'ok: fresh install'

  # Upgrade while the old one runs: `mcp` waits on stdin.
  $info = New-Object Diagnostics.ProcessStartInfo $exe, 'mcp'
  $info.UseShellExecute = $false
  $info.RedirectStandardInput = $true
  $info.EnvironmentVariables['KOOPER8_URL'] = 'http://127.0.0.1:1'
  $info.EnvironmentVariables['KOOPER8_TOKEN'] = 'ko8p_test'
  $running = [Diagnostics.Process]::Start($info)
  try {
    Start-Sleep -Seconds 1
    if ($running.HasExited) { throw 'kooper8 mcp exited, so this tests nothing' }
    Invoke-Expression $script
  } finally {
    if (-not $running.HasExited) { $running.Kill() }
    $running.WaitForExit()
  }
  if ("$(& $exe version)" -notlike "*$env:VERSION*") { throw 'upgrade: wrong version' }
  $count = @((Get-RawUserPath) -split ';' | Where-Object { $_ -eq $dir }).Count
  if ($count -ne 1) { throw "the install directory is on the user PATH $count times" }
  Write-Host 'ok: upgrade while kooper8 runs'

  Invoke-Expression $script
  if (Get-ChildItem $dir -Filter '*.old-*') { throw 'old binaries were left behind' }
  Write-Host 'ok: the next install removes the old binary'

  Set-Content -Path $exe -Value 'keep'
  $env:KOOPER8_DOWNLOAD_URL = "http://127.0.0.1:$port/bad"
  $message = ''
  try { Invoke-Expression $script } catch { $message = "$_" }
  if ($message -notlike '*checksum mismatch*') { throw "a corrupted archive was not refused: $message" }
  if ((Get-Content $exe) -ne 'keep') { throw 'a refused install changed the old binary' }
  Write-Host 'ok: corrupted archive refused, old binary kept'
} finally {
  if (-not $server.HasExited) { Stop-Process -Id $server.Id -Force }
}
