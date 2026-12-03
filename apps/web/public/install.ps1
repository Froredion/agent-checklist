# Agent Checklist installer for Windows (docs/PLAN.md §5). Read it first if you like:
#
#   irm https://agent-checklist.com/install.ps1 -OutFile install.ps1; notepad install.ps1
#   powershell -ExecutionPolicy Bypass -File .\install.ps1
#   irm https://agent-checklist.com/install.ps1 | iex
#   $env:AGENTPING_PAIR='ABCD-2345'; irm https://agent-checklist.com/install.ps1 | iex    (a code from agent-checklist.com/add: no approval)
#
# Downloads agentping.exe for this computer, checks its SHA-256 against the published list, puts it in
# %LOCALAPPDATA%\agentping (or $env:AGENTPING_INSTALL_DIR), adds that to your user PATH, then runs `agentping login` and
# `agentping install`, then offers the desktop app (yes by default; $env:AGENTPING_DESKTOP_APP = 1 or 0 answers that
# for you). Set $env:AGENTPING_NO_SETUP = 1 to only install the binary.
#
# It runs in its own scope, so `irm | iex` leaves no variables or preferences behind in your session.
& {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue' # Windows PowerShell's progress bar slows downloads down

  # Read once and cleared, so it doesn't stay in this PowerShell's environment. iex can't pass arguments.
  $pair = $env:AGENTPING_PAIR
  Remove-Item Env:AGENTPING_PAIR -ErrorAction SilentlyContinue

  $base = if ($env:AGENTPING_DOWNLOAD_URL) { $env:AGENTPING_DOWNLOAD_URL } else { 'https://agent-ping.com/dl' }
  $dir = if ($env:AGENTPING_INSTALL_DIR) { $env:AGENTPING_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'agentping' }
  if ($dir.Length -gt 3) { $dir = $dir.TrimEnd('\') } # or C:\tools\ and C:\tools would be two PATH entries

  $arch = switch ($env:PROCESSOR_ARCHITECTURE) {
    'ARM64' { 'arm64' }
    'AMD64' { 'amd64' }
    default { throw "agentping install: unsupported CPU: $env:PROCESSOR_ARCHITECTURE" }
  }
  $name = "agentping-windows-$arch.exe"
  $tmp = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
  New-Item -ItemType Directory -Path $tmp | Out-Null

  try {
    Write-Host "Downloading agentping for windows/$arch..."
    $exe = Join-Path $tmp 'agentping.exe'
    Invoke-WebRequest -UseBasicParsing "$base/$name" -OutFile $exe
    $sums = (Invoke-WebRequest -UseBasicParsing "$base/SHA256SUMS").Content
    if ($sums -is [byte[]]) { $sums = [Text.Encoding]::UTF8.GetString($sums) }
    $line = ($sums -split "`n") | Where-Object { $_.Trim().EndsWith(" $name") } | Select-Object -First 1
    if (-not $line) { throw "agentping install: $name isn't in SHA256SUMS" }
    $want = ($line.Trim() -split '\s+')[0].ToLower()
    $got = (Get-FileHash -Algorithm SHA256 $exe).Hash.ToLower()
    if ($got -ne $want) { throw "agentping install: checksum mismatch for $name (got $got, want $want); not installing" }

    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $target = Join-Path $dir 'agentping.exe'
    # Windows won't overwrite a running program, and agentping watch runs from this file on any upgrade, but it does let it
    # be renamed. A copy that's still running can't be deleted yet; the next update or watcher start removes it.
    $aside = $null
    if (Test-Path -LiteralPath $target) {
      Get-ChildItem -LiteralPath $dir -Filter 'agentping.exe.old-*' -Force | Remove-Item -Force -ErrorAction SilentlyContinue
      $aside = "$target.old-$([DateTime]::UtcNow.Ticks)"
      Move-Item -LiteralPath $target $aside
    }
    try { Move-Item -LiteralPath $exe $target } catch { if ($aside) { Move-Item -LiteralPath $aside $target }; throw }
    if ($aside) { Remove-Item -LiteralPath $aside -Force -ErrorAction SilentlyContinue }
    Write-Host "Installed $(& $target version) to $target"
  } finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
  }

  # User PATH, so new terminals find it; this one too. Read and written raw, so entries like %USERPROFILE%\... stay
  # unexpanded ([Environment]::SetEnvironmentVariable would expand them for good).
  $envKey = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
  $userPath = ([string]$envKey.GetValue('Path', '', 'DoNotExpandEnvironmentNames')).TrimEnd(';')
  if (-not (($userPath -split ';') -contains $dir)) {
    $envKey.SetValue('Path', ($(if ($userPath) { "$userPath;" } else { '' }) + $dir), 'ExpandString')
    # Clearing a variable through .NET broadcasts WM_SETTINGCHANGE, so Explorer and new terminals see the new PATH.
    [Environment]::SetEnvironmentVariable('AGENTPING_INSTALL', $null, 'User')
    Write-Host "Added $dir to your PATH (new terminals pick it up)"
  }
  $envKey.Close()
  if (-not (($env:Path -split ';') -contains $dir)) { $env:Path = "$env:Path;$dir" }
  $first = (Get-Command agentping -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1).Source
  if ($first -and $first -ne $target) { Write-Host "Note: $first comes first on your PATH, so terminals will run that one. Delete it, or take its folder off PATH." }

  if ($env:AGENTPING_NO_SETUP) {
    Write-Host "Next: agentping login$(if ($pair) { " --pair $pair" }), then agentping install"
    return
  }
  if ($pair) {
    & $target login --pair $pair
    if ($LASTEXITCODE) { return } # login printed why
  } elseif ((& $target status) -match 'not signed in') {
    & $target login
    if ($LASTEXITCODE) { return } # login printed why
  }
  & $target install
  if ($LASTEXITCODE) { return }
  # The CLI was called pingback until November 2026. install just moved its hooks and watcher to agentping, so the
  # old copy goes; its folder stays on PATH, which does no harm.
  $old = Join-Path (Join-Path $env:LOCALAPPDATA 'pingback') 'pingback.exe'
  if (Test-Path $old) {
    Remove-Item -Force $old -ErrorAction SilentlyContinue
    if (-not (Test-Path $old)) { Write-Host 'Removed the old pingback.exe' }
  }

  # The desktop app: your alerts in a window and the tray. Already installed means update it; otherwise ask, yes by
  # default. It's an x64 build, which Windows on ARM runs too.
  $answer = $env:AGENTPING_DESKTOP_APP
  if (-not $answer) {
    & $target desktop-app status *> $null
    if ($LASTEXITCODE -eq 0) { $answer = 'y' }
    else {
      # A PowerShell started with -NonInteractive can't ask, and throws.
      try { $answer = Read-Host 'Also install the Agent Checklist desktop app (your alerts in a window and the tray)? [Y/n]' } catch { $answer = 'n' }
    }
  }
  if ($answer -match '^(n|0)') {
    Write-Host 'Skipped the desktop app. Later: agentping desktop-app install'
  } else {
    & $target desktop-app install
    if ($LASTEXITCODE) { Write-Host "The desktop app didn't install. Try again: agentping desktop-app install" }
  }
}
