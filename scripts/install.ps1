& {
    $ErrorActionPreference = 'Stop'
    $arch = switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()) {
        'X64' { 'amd64' }
        'Arm64' { 'arm64' }
        default { throw 'This installer supports x64 and ARM64.' }
    }

    $binDir = Join-Path $env:LOCALAPPDATA 'hclconfig'
    $workDir = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
    New-Item -ItemType Directory -Path $workDir | Out-Null
    try {
        $archive = Join-Path $workDir 'hclconfig.zip'
        $url = "https://github.com/bntso/hclconfig/releases/latest/download/hclconfig-windows-$arch.zip"
        Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $archive
        Expand-Archive -LiteralPath $archive -DestinationPath $workDir
        New-Item -ItemType Directory -Path $binDir -Force | Out-Null
        Copy-Item -LiteralPath (Join-Path $workDir 'hclconfig.exe') -Destination $binDir -Force
    } finally {
        Remove-Item -LiteralPath $workDir -Recurse -Force
    }

    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (($userPath -split ';') -notcontains $binDir) {
        $userPath = (@($userPath, $binDir) | Where-Object { $_ }) -join ';'
        [Environment]::SetEnvironmentVariable('Path', $userPath, 'User')
    }
    if (($env:Path -split ';') -notcontains $binDir) {
        $env:Path += ";$binDir"
    }
    Write-Output "Installed $(Join-Path $binDir 'hclconfig.exe')"
}
