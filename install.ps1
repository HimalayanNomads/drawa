# Installs the latest drawa release on Windows. See INSTALL.md for manual steps and troubleshooting.
#   irm https://raw.githubusercontent.com/HimalayanNomads/drawa/main/install.ps1 | iex
# Works in Windows PowerShell 5.1 and PowerShell 7. A script block, so nothing here changes your session's settings,
# and throw instead of exit, which would close the terminal it's pasted into.
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue' # 5.1 downloads many times slower while it draws a progress bar
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $asset = 'drawa-windows-amd64.tar.gz'
    $base = 'https://github.com/HimalayanNomads/drawa/releases/latest/download'
    $dir = if ($env:DRAWA_INSTALL_DIR) { $env:DRAWA_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\drawa' }
    $exe = Join-Path $dir 'drawa.exe'

    Write-Host "`nInstalling drawa`n"
    if (-not [Environment]::Is64BitOperatingSystem) { throw 'drawa needs 64-bit Windows.' }

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ('drawa-' + [Guid]::NewGuid())
    New-Item -ItemType Directory $tmp | Out-Null
    try {
        Write-Host "  Downloading $asset"
        try {
            Invoke-WebRequest "$base/$asset" -OutFile "$tmp\$asset" -UseBasicParsing
            Invoke-WebRequest "$base/checksums.txt" -OutFile "$tmp\checksums.txt" -UseBasicParsing
        } catch {
            throw "Couldn't download $asset ($($_.Exception.Message)). Check your connection, and that the latest release has a Windows build: https://github.com/HimalayanNomads/drawa/releases/latest"
        }

        $want = Get-Content "$tmp\checksums.txt" | Where-Object { $_.EndsWith("  $asset") } | ForEach-Object { $_.Split(' ')[0] }
        $got = (Get-FileHash "$tmp\$asset" -Algorithm SHA256).Hash
        if (-not $want -or $want -ne $got) { throw "The checksum of $asset doesn't match. The download is corrupt or was tampered with. Nothing was installed." }
        Write-Host '  Checksum verified'

        # Windows' own tar: the one Git brings reads C: as the name of another machine
        & "$env:SystemRoot\System32\tar.exe" -xzf "$tmp\$asset" -C $tmp
        if ($LASTEXITCODE -ne 0) { throw "Couldn't unpack $asset." }

        New-Item -ItemType Directory $dir -Force | Out-Null
        if (Test-Path $exe) {
            # a running drawa.exe can't be overwritten, only renamed; drawa deletes the .old file when it next starts
            $old = "$exe.$([DateTime]::Now.Ticks).old"
            Move-Item $exe $old
            Remove-Item $old -ErrorAction SilentlyContinue
        }
        Move-Item "$tmp\drawa.exe" $exe
    } finally {
        Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
    Write-Host "  Installed $(& $exe --version) to $exe"

    # through the registry: [Environment]::GetEnvironmentVariable would save entries like %USERPROFILE%\bin back expanded
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    $path = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
    if (($path -split ';') -notcontains $dir) {
        $key.SetValue('Path', (($path.TrimEnd(';'), $dir) -ne '' -join ';'), 'ExpandString')
        [Environment]::SetEnvironmentVariable('DRAWA_INSTALL', $null, 'User') # tells open programs that the PATH changed
        Write-Host "  Added $dir to your PATH (other terminals need reopening)"
    }
    $key.Close()
    if (($env:Path -split ';') -notcontains $dir) { $env:Path += ";$dir" }

    Write-Host ''
    $agents = 'claude', 'opencode', 'codex', 'agy' | Where-Object { Get-Command $_ -ErrorAction SilentlyContinue }
    if (-not $agents) { Write-Host '  No agent found: drawa needs Claude Code, OpenCode, Codex or Antigravity. https://claude.com/claude-code' }
    if (-not (Get-Command git -ErrorAction SilentlyContinue)) { Write-Host '  git not found: the Git window and ! commands need it. https://git-scm.com/downloads/win' }
    if (-not (Get-Command gh -ErrorAction SilentlyContinue)) { Write-Host '  gh not found (optional): the GitHub window needs it. https://cli.github.com' }
    Write-Host "`nRun drawa in a project folder to start.`n"
}
