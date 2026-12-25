# Runs the real drawa.exe on Windows with a stand-in agent: it installs through install.ps1, answers, runs a ! command
# in Git's bash, restarts itself after a source change on the same port, and leaves nothing running once stopped.
$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path "$PSScriptRoot\..\..").Path
$tmp = Join-Path $env:RUNNER_TEMP 'smoke'
New-Item -ItemType Directory "$tmp\release", "$tmp\bin", "$tmp\my project" | Out-Null
function Check($what, $ok) { if (-not $ok) { throw "FAILED: $what" }; Write-Host "ok: $what" }

# a release archive of this checkout, with a page standing in for the built UI
Set-Content "$repo\internal\webassets\dist\index.html" '<title>smoke</title>'
Push-Location $repo
go build -ldflags '-X drawa/internal/config.Version=v0.0.1' -o "$tmp\release\drawa.exe" .
Pop-Location
Check 'builds' ($LASTEXITCODE -eq 0)
& "$env:SystemRoot\System32\tar.exe" -czf "$tmp\release\drawa-windows-amd64.tar.gz" -C "$tmp\release" drawa.exe
$hash = (Get-FileHash "$tmp\release\drawa-windows-amd64.tar.gz").Hash.ToLower()
Set-Content "$tmp\release\checksums.txt" "$hash  drawa-windows-amd64.tar.gz"

# install.ps1 as it is, with only its downloads coming from that folder
function Invoke-WebRequest($Uri, $OutFile, [switch]$UseBasicParsing) { Copy-Item "$tmp\release\$(Split-Path $Uri -Leaf)" $OutFile }
$env:DRAWA_INSTALL_DIR = "$tmp\installed"
foreach ($run in 1, 2) { Get-Content "$repo\install.ps1" -Raw | Invoke-Expression }
$exe = "$tmp\installed\drawa.exe"
Check 'installs, and again over itself' ((& $exe --version) -eq 'drawa v0.0.1')
Check 'is on the PATH' ((Get-ItemProperty HKCU:\Environment).Path -like "*$tmp\installed*")
Set-Content "$tmp\release\checksums.txt" "$('0' * 64)  drawa-windows-amd64.tar.gz"
$refused = $false
try { Get-Content "$repo\install.ps1" -Raw | Invoke-Expression } catch { $refused = $_.Exception.Message -like '*checksum*' }
Check 'refuses a wrong checksum' $refused
Remove-Item function:Invoke-WebRequest

Set-Content "$tmp\bin\claude.cmd" '@echo 1.0.0'
$env:Path = "$tmp\bin;$env:Path"
$env:DRAWA_PORT = '8799'
$url = 'http://127.0.0.1:8799'
$server = Start-Process $exe -ArgumentList '--headless', "`"$tmp\my project`"" -PassThru -NoNewWindow -RedirectStandardOutput "$tmp\out.txt" -RedirectStandardError "$tmp\err.txt"
function Listener { (Get-NetTCPConnection -LocalPort 8799 -State Listen -ErrorAction SilentlyContinue).OwningProcess }
function WaitFor($what, $test) {
    foreach ($i in 1..240) { if (& $test) { Write-Host "ok: $what"; return }; Start-Sleep -Milliseconds 250 }
    Get-Content "$tmp\out.txt", "$tmp\err.txt" | Write-Host
    throw "FAILED: $what"
}
try {
    WaitFor 'listens' { Listener }
    $info = Invoke-RestMethod "$url/api/info"
    Check "says where it works, with slashes ($($info.root))" ($info.root -like '*:/*/my project')
    Check 'serves the page' ((Invoke-WebRequest $url -UseBasicParsing).Content -like '*smoke*')

    function Shell($cmd) { (Invoke-WebRequest "$url/api/shell" -Method Post -ContentType 'application/json' -Headers @{ Origin = $url } -Body (@{ cmd = $cmd } | ConvertTo-Json) -UseBasicParsing).Content }
    $out = Shell 'uname -o; pwd; exit 3'
    Check "runs ! commands in Git's bash" ($out -like '*Msys*my project*"exit":3*')

    $first = Listener
    Add-Content "$repo\internal\webassets\webassets.go" "`n// changed"
    WaitFor 'restarts on the same port' { $now = Listener; $now -and $now -ne $first }
    Check 'answers after the restart' ((Invoke-RestMethod "$url/api/info").root -eq $info.root)
    $second = Listener
    Add-Content "$repo\internal\webassets\webassets.go" "`n// changed again"
    WaitFor 'restarts again, over its own running file' { $now = Listener; $now -and $now -ne $second }

    # a command still running when drawa is killed outright: the job must take it along
    $job = Start-Job { param($url) Invoke-WebRequest "$url/api/shell" -Method Post -ContentType 'application/json' -Headers @{ Origin = $url } -Body '{"cmd":"sleep 97 & sleep 97"}' -UseBasicParsing } -ArgumentList $url
    function Sleepers { @(Get-CimInstance Win32_Process | Where-Object { $_.CommandLine -like '*sleep* 97*' -and $_.Name -like '*sleep*' }).Count }
    WaitFor 'a command is running' { (Sleepers) -ge 2 }
    Stop-Process -Id (Listener) -Force
    WaitFor 'nothing is left once drawa is killed' { (Sleepers) -eq 0 }
    Remove-Job $job -Force
} finally {
    Get-Content "$tmp\out.txt", "$tmp\err.txt" | Write-Host
    if (-not $server.HasExited) { Stop-Process -Id $server.Id -Force }
}
