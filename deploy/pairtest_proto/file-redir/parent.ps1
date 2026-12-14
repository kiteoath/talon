Write-Host "parent says hi"
$d = Join-Path $PSScriptRoot "child"
New-Item -ItemType Directory -Path $d -Force | Out-Null
$c = Start-Process -FilePath (Join-Path (Split-Path -Parent $PSScriptRoot) "sleeper.exe") -ArgumentList @("node","--data-dir",('"{0}"' -f $d)) -PassThru -WindowStyle Hidden -RedirectStandardOutput (Join-Path $d "c.out") -RedirectStandardError (Join-Path $d "c.err")
Write-Host "parent started child"
Start-Sleep -Milliseconds 500
Write-Host "parent done"
