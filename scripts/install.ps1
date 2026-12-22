# Installs the kooper8 CLI on Windows, without Go or administrator rights:
#
#   irm https://kooper8.dev/install.ps1 | iex
#
# It downloads the archive for this machine from the GitHub release, checks
# it against the release's SHA256SUMS, puts kooper8.exe in
# %LOCALAPPDATA%\Programs\kooper8 and adds that to your PATH. Run it again to
# upgrade. Optional environment variables:
#
#   KOOPER8_VERSION       a version, e.g. v0.1.0 (default: the latest release)
#   KOOPER8_INSTALL_DIR   where to put the binary
#   KOOPER8_DOWNLOAD_URL  a directory with the archives and SHA256SUMS, e.g.
#                         a mirror; needs KOOPER8_VERSION
#
# Works in Windows PowerShell 5.1 and PowerShell 7; keep it ASCII. It runs
# through iex in the caller's session, so it throws and never calls exit.
# kooper8.dev/install.ps1 redirects to this file on main, so a change here is
# live as soon as it is merged.
function Install-Kooper8 {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue' # the progress bar makes 5.1 downloads very slow
  $repo = 'https://github.com/kooper8/kooper8-cli'
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

  # PROCESSOR_ARCHITEW6432 is the machine's when this is a 32-bit process.
  $machine = $env:PROCESSOR_ARCHITECTURE
  if ($env:PROCESSOR_ARCHITEW6432) { $machine = $env:PROCESSOR_ARCHITEW6432 }
  switch ($machine) {
    'AMD64' { $arch = 'amd64' }
    'ARM64' { $arch = 'arm64' }
    default { throw "kooper8 install: no build for '$machine'; see $repo/releases" }
  }

  $version = $env:KOOPER8_VERSION
  if (-not $version) {
    if ($env:KOOPER8_DOWNLOAD_URL) { throw 'kooper8 install: set KOOPER8_VERSION with KOOPER8_DOWNLOAD_URL' }
    # /releases/latest redirects to /releases/tag/vX.Y.Z, never a pre-release.
    $response = (Invoke-WebRequest -UseBasicParsing -Uri "$repo/releases/latest").BaseResponse
    if ($response.PSObject.Properties['ResponseUri']) { $latest = $response.ResponseUri } # 5.1
    else { $latest = $response.RequestMessage.RequestUri } # 7
    $version = $latest.Segments[-1]
  }
  $version = 'v' + ($version -replace '^v', '')
  if ($version -notmatch '^v\d+\.\d+\.\d+') { throw "kooper8 install: could not find a release at $repo/releases (got $version)" }

  $dir = $env:KOOPER8_INSTALL_DIR
  if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\kooper8' }
  $base = "$repo/releases/download/$version"
  if ($env:KOOPER8_DOWNLOAD_URL) { $base = $env:KOOPER8_DOWNLOAD_URL.TrimEnd('/') }
  $name = "kooper8_$($version.Substring(1))_windows_$arch"

  $tmp = Join-Path ([IO.Path]::GetTempPath()) ('kooper8-' + [Guid]::NewGuid())
  New-Item -ItemType Directory -Path $tmp | Out-Null
  try {
    Write-Host "Downloading kooper8 $version for windows/$arch"
    $sums = Join-Path $tmp 'SHA256SUMS'
    $zip = Join-Path $tmp "$name.zip"
    Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sums
    Invoke-WebRequest -UseBasicParsing -Uri "$base/$name.zip" -OutFile $zip
    $want = $null
    foreach ($line in Get-Content $sums) {
      $hash, $file = $line -split '\s+\*?', 2
      if ($file -eq "$name.zip") { $want = $hash }
    }
    if (-not $want) { throw "kooper8 install: SHA256SUMS does not list $name.zip; nothing was installed" }
    $got = (Get-FileHash -Algorithm SHA256 -Path $zip).Hash
    if ($got -ne $want) { throw "kooper8 install: checksum mismatch for $name.zip (want $want, got $got); nothing was installed" }

    Expand-Archive -Path $zip -DestinationPath $tmp
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $dir = (Resolve-Path $dir).ProviderPath
    $exe = Join-Path $dir 'kooper8.exe'
    # A running kooper8.exe (an MCP server) can't be overwritten, but it can
    # be renamed. The next install removes what it leaves behind.
    Get-ChildItem -Path $dir -Filter 'kooper8.exe.old-*' | Remove-Item -Force -ErrorAction SilentlyContinue
    $old = $null
    if (Test-Path $exe) {
      $old = "$exe.old-$([Guid]::NewGuid())"
      Move-Item -Path $exe -Destination $old
    }
    try {
      Copy-Item -Path (Join-Path $tmp "$name\kooper8.exe") -Destination $exe
    } catch {
      if ($old) { Move-Item -Force -Path $old -Destination $exe }
      throw
    }
    if ($old) { Remove-Item -Force -Path $old -ErrorAction SilentlyContinue }
    Write-Host "Installed kooper8 $version to $exe"
  } finally {
    Remove-Item -Recurse -Force -Path $tmp -ErrorAction SilentlyContinue
  }

  # Edit the user PATH in the registry: [Environment]::GetEnvironmentVariable
  # would expand every %VAR% in it, and writing it back would lose them.
  $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
  try {
    $userPath = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $entries = @($userPath -split ';' | Where-Object { $_ })
    $expanded = @($entries | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') })
    if ($expanded -notcontains $dir.TrimEnd('\')) {
      $key.SetValue('Path', (($entries + $dir) -join ';'), [Microsoft.Win32.RegistryValueKind]::ExpandString)
      # Setting any variable this way tells running programs to reload theirs.
      [Environment]::SetEnvironmentVariable('KOOPER8_PATH_REFRESH', '1', 'User')
      [Environment]::SetEnvironmentVariable('KOOPER8_PATH_REFRESH', $null, 'User')
      Write-Host "Added $dir to your PATH. Terminals that are already open need a restart."
    }
  } finally {
    $key.Close()
  }
  if (($env:Path -split ';') -notcontains $dir) { $env:Path = "$env:Path;$dir" }
  Write-Host 'Next: kooper8 login --url https://console.kooper8.dev/api'
}

Install-Kooper8
